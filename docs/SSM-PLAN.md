# PipeWrench: AWS Systems Manager (SSM) tunnels: build plan

> Status: **approved with changes** (2026-12-24). See `docs/SSM-REVIEW.md`: the review's "Decisions applied" section overrides this plan where they differ (notably: the SSM protocol is built in, no plugin install). The reviewer should challenge it and the builder should build it.
> Read `CLAUDE.md`, `docs/UX.md` (UX wins on anything UX), `docs/PLAN.md` §6 (architecture) and `docs/REVIEW.md` first.
> Real targets for acceptance testing are in gitignored `docs/private/SSM-ACCEPTANCE.md`. **Never copy them into tracked files.**

## 1. Why

Today PipeWrench only forwards ports through an SSH server. More and more private networks (AWS especially) have **no SSH
bastion**. You reach them with AWS Systems Manager Session Manager port forwarding instead:

```
aws ssm start-session --target i-… --document-name AWS-StartPortForwardingSessionToRemoteHost \
  --parameters host=<private-host>,portNumber=<port>,localPortNumber=<local>
```

That command works, but it's a terminal babysitting job. It dies when idle, when AWS credentials expire, on sleep/wake and on
network changes, and nothing brings it back. That's exactly the problem PipeWrench exists to solve for SSH. Goal: an SSM
tunnel is a first-class tunnel, with the same promise (**on means on**), the same states, the same tray/window/MCP surfaces,
and the same local-port safety checks.

Why SSM rather than a bastion: no inbound port open to the internet, each person signs in with their own AWS identity (IAM
policy controls who can open sessions to which instance), and every session is logged by AWS (CloudTrail). Several people
can tunnel at once, each from their own machine.

## 2. Scope

### In
1. A new **transport** per tunnel: `ssh` (today, default) or `ssm`.
2. SSM fields: AWS profile, region, target (instance ID, or an EC2 `Name` tag looked up on each connect so a replaced
   instance just works), plus the existing remote host/port, which now means "as seen from the target instance".
3. Engine support for SSM with the same state vocabulary (connecting / connected / reconnecting / needsYou / problem /
   degraded), backoff, wake and network-change handling, port-in-use probing, connection hold during reconnect, and
   byte/connection counters.
4. Clear needs-you states for AWS sign-in problems: expired SSO token, missing profile, no credentials, missing plugin,
   access denied.
5. UI: transport picker and SSM fields in the tunnel form; grouping and labels in the list and tray.
6. MCP + `ctl`: the new fields, validation, `test_tunnel` for SSM.
7. macOS (arm64 + amd64) and Windows x64 at the same bar (PLAN.md owner decision).
8. A pre-existing bug fix found while scoping this work (§7, phase 0).

### Out (backlog)
- An embedded SSM protocol implementation (no plugin dependency). See §4.2 and the owner decision in §9.
- MFA prompts for profiles that need `mfa_serial` (v1 reports needs-you and tells the user to sign in on the command line).
- Importing `aws ssm start-session …` commands by paste (nice follow-up to the `ssh -L` paste; §7 phase 5 if time allows).
- ECS Exec / EKS targets, SSM-over-SSH (`AWS-StartSSHSession` as an SSH ProxyCommand), RDS IAM auth.

## 3. Data model (`internal/config`)

Add to `Connection` (all `omitempty`; **no existing fields removed or renamed**):

| Field | JSON | Notes |
|---|---|---|
| Transport | `transport` | `""`/`"ssh"` = SSH (back-compat: existing configs load unchanged), `"ssm"` |
| AWSProfile | `awsProfile` | optional; empty = default credential chain |
| AWSRegion | `awsRegion` | optional if the profile has a region; validation fails at connect time with needs-you if none can be resolved |
| SSMTarget | `ssmTarget` | `i-…` / `mi-…` instance ID, **or** `tag:Name=<value>` (resolved via `ec2:DescribeInstances`, running instances only; more than one match is a Problem, not "pick one") |

- Constants `TransportSSH`, `TransportSSM`; helper `(c *Connection) IsSSM() bool`.
- `Validate`: when SSM, `sshHost`/`sshUser`/`authMethod` are **not** required (and are ignored); `ssmTarget` is required
  and must match `^(i|mi)-[0-9a-f]{8,17}$` or `^tag:Name=.+$`; region, if set, must look like `^[a-z]{2}(-[a-z]+)+-\d$`;
  profile must not contain whitespace. `remoteHost` is required (no `localhost` default: localhost on the target is rarely
  what's meant for SSM, so the form should make the user type it). `remotePort`/`localPort` checks unchanged.
- `ServerKey()`: SSM tunnels get `ssm|<profile>|<region>|<target>|<remoteHost>:<remotePort>`. One SSM session carries one
  remote host:port, so **each SSM tunnel is its own "server"**. There's no pooling across tunnels (see §4.3).
- `ServerLabel()`: for SSM, the target as typed (`i-0abc…` or the tag value), used for list grouping ("via <label> (AWS)").
- `ApplyDefaults` must not force `RemoteHost = "localhost"` for SSM.
- `sameRuntimeConfig` / `NeedsRestart` must include the new fields.
- Schema version stays 1 (additive fields). Add a round-trip test: old config → load → save → identical apart from field order.

## 4. Engine (`internal/tunnel`)

### 4.1 Refactor: a transport-neutral upstream

`tunnelRunner` currently holds `*server` and calls `srv.waitClient()` then `client.Dial`. Introduce:

```go
// upstream is what a tunnel forwards through: a pooled SSH connection or an SSM session.
type upstream interface {
    start(); stop()
    addRef(id string); release() (last bool)
    kick(); forceReconnect(reason string); networkChanged()
    snapshot() serverSnapshot
    // dial opens one connection to the tunnel's remote service, waiting up to hold for a (re)connect.
    dial(ctx context.Context, hold time.Duration) (net.Conn, error)
    trustPending() error        // SSM: returns "nothing to trust"
    key() string
}
```

- `server` (SSH) implements it unchanged in behaviour. `dial` = `waitClient` + `client.DialContext(ctx, …)` with a bounded
  timeout (see phase 0).
- New `ssmSession` implements it (§4.2).
- `Engine.acquireServerLocked` chooses by `c.Transport`. `tunnelRunner.handle` calls `t.up.dial(...)`. The listener, port
  probing, counters, half-close handling and degraded logic stay shared. **This is the main point:** SSM gets all the
  existing local-side hardening for free.
- Keep the diff reviewable: rename `srv` → `up`, no behaviour change for SSH, existing `engine_test.go` passes untouched
  before any SSM code lands.

### 4.2 `ssmSession`: how it connects

Recommended v1 (the owner confirms in §9): **AWS SDK for Go v2 + the official `session-manager-plugin` binary**, the same split
the AWS CLI uses, but without needing the AWS CLI.

1. **Credentials**: `config.LoadDefaultConfig(ctx, WithSharedConfigProfile(p), WithRegion(r))`. This supports static keys,
   `credential_process`, SSO and assume-role without MFA. Retrieve credentials eagerly so failures are classified before
   anything else happens.
2. **Resolve target**: if `tag:Name=…`, `ec2.DescribeInstances` (filters: tag, `instance-state-name=running`). 0 matches →
   reconnecting ("No running instance named X"); >1 → Problem ("N instances are named X; use an instance ID").
3. **Start session**: `ssm.StartSession{Target, DocumentName: "AWS-StartPortForwardingSessionToRemoteHost",
   Parameters: {host: [remoteHost], portNumber: [remotePort], localPortNumber: [<inner port>]}}`.
4. **Inner port**: PipeWrench picks a free **127.0.0.1-only** ephemeral port (bind :0, read the port, close, pass it to the
   plugin; retry on collision). The plugin listens there. PipeWrench's own listener on the user's `localBind:localPort`
   forwards into it. Users never see the inner port. This keeps port-in-use detection, LAN-exposure rules, hold-during-
   reconnect and counters identical to SSH.
5. **Spawn plugin**: `session-manager-plugin <StartSession response JSON> <region> StartSession <profile> <request JSON>
   <ssm endpoint URL>` (the plugin's documented calling convention; verify against the pinned plugin version and record
   which version was tested). Process group / job object so it dies with PipeWrench. Capture stdout/stderr into the
   activity log after **redacting** `TokenValue`, `StreamUrl` and anything that looks like a credential.
6. **Ready**: wait until the plugin prints its "Waiting for connections" line *and* `127.0.0.1:<inner>` accepts a TCP
   connect (≤10 s). Then connected.
7. **Stop**: `ssm.TerminateSession(SessionId)` (best effort, 3 s), then kill the plugin.

Finding the plugin (GUI apps don't inherit the shell's `PATH`): check, in order, an optional Settings override, `PATH`,
`/opt/homebrew/bin`, `/usr/local/bin`, `/usr/local/sessionmanagerplugin/bin`, and on Windows
`%ProgramFiles%\Amazon\SessionManagerPlugin\bin`. Not found → needs-you: "Install the AWS Session Manager plugin" with a
link to AWS's install page. Recheck every 30 s, like the empty-agent case.

### 4.3 Pooling

One SSM session can only forward to one host:port (it's a document parameter), so v1 runs **one session per SSM tunnel**.
That's fine for the expected handful of tunnels. Recent plugin versions multiplex many TCP connections over one session, so
many client connections per tunnel are fine. Note in the backlog: an embedded implementation could use
`AWS-StartPortForwardingSession` + one socat-style hop, but that's not worth it now.

### 4.4 Failure classification (extend the PLAN.md §6.2 table)

| Cause | State | Retry |
|---|---|---|
| Plugin not installed | needsYou: "Install the AWS Session Manager plugin" | recheck 30 s |
| No credentials / profile not found | needsYou: "No AWS sign-in for profile X" | recheck 30 s |
| SSO token expired / missing | needsYou: "Sign in to AWS: run `aws sso login --profile X`" | recheck 30 s (the user signs in on the command line and it recovers on its own) |
| Profile needs MFA | needsYou: "Profile X needs an MFA code; sign in on the command line first" | recheck 30 s |
| `AccessDeniedException` on StartSession / DescribeInstances | problem: "AWS won't let you start a session on X" (include the IAM action in Detail) | recheck 60 s (policies get fixed) |
| `TargetNotConnected`, instance stopped, 0 tag matches | reconnecting: "X isn't reachable through AWS right now" | backoff |
| >1 tag matches | problem | recheck 60 s |
| Network / DNS / throttling / 5xx | reconnecting | backoff |
| Plugin exits after being connected (idle timeout, max session duration, network) | reconnecting | **immediately** if the session lasted >60 s, else backoff (same rule as the SSH server loop) |
| Plugin up, but the remote service closes every connection right away | degraded: "Connected, but nothing is answering on host:port from X" | as today |

"On means on": none of these turn the tunnel off.

**Detecting degraded:** with SSM, a refused remote port shows up as the plugin accepting the local connection and then closing it
with zero bytes, and the plugin logs a connection error. Treat "plugin logged a dial error for this connection" or
"closed with 0 bytes in both directions within 2 s, three times in a row" as degraded. Clear it on the first connection that
carries data.

**Idle timeouts:** Session Manager ends idle sessions (20 min by default, account-wide setting). Don't try to defeat it. Just
reconnect immediately when it happens, and keep holding new client connections (15 s hold) while that happens, so users
don't notice. Log one line ("AWS session ended (idle); reconnected") instead of an error.

**Wake / network change:** `forceReconnect` = terminate + restart the session. `networkChanged` = if the plugin is alive,
do nothing (it has its own reconnect); if it has died, restart now.

### 4.5 Test (`Engine.Test`)

For SSM: credentials → resolve target → StartSession → plugin ready → dial the inner port → for a successful result require
either data from the server within 2 s (MySQL, Redis `PING` isn't needed: MySQL and SSH-like services speak first) **or**
the connection staying open 2 s without being closed. Then terminate. Whole test bounded by the caller's timeout (15 s from
`control`), with the result returned **before** the control socket's 60 s deadline. Friendly errors from the §4.4 table.

## 5. Secrets and security

- **No AWS credentials are ever stored by PipeWrench**, written to config, logged, or returned over MCP. They stay in
  `~/.aws` / SSO cache / `credential_process`, where the SDK reads them.
- The StartSession response contains a **short-lived, single-session token**, and the plugin's calling convention takes it
  as a command-line argument. The AWS CLI does exactly the same, but it's still visible to same-user processes via `ps`. See
  owner decision §9.1. Whatever is decided: never log it, never include it in MCP output or activity entries, and terminate the
  session on stop.
- Inner plugin port is always `127.0.0.1`. LAN exposure still applies only to the user-facing listener and still needs
  `allowLanExposure` via MCP.
- MCP/`ctl` can set profile/region/target (non-secret) but can never trigger an SSO login or supply MFA codes.
- Audit log (`UpdatedBy`) unchanged.

## 6. UX (follow `docs/UX.md`; update it in the same PR)

- **Form (§2.4):** a segmented control at the top, "Connect through: **SSH server** | **AWS Session Manager**". SSH keeps
  today's fields. AWS shows: Target (placeholder `i-0123… or tag:Name=my-runner`), AWS profile (autocomplete from
  `~/.aws/config` profile names; read-only parse, no secrets), Region (autocomplete from that profile's region if set), then the
  shared Remote host / Remote port / Local port. Copy: "Remote host: as seen from the target instance".
- **List/tray (§2.2–2.3):** group header "via <target label> · AWS". Row subtitle `localPort → remoteHost:remotePort`.
- **States (§2.5):** same vocabulary. The new needs-you copy is in §4.4. Needs-you rows offer **Copy command** for
  `aws sso login --profile X` (no terminal launching).
- **Settings (§2.7):** one optional field, "Session Manager plugin location" (blank = find automatically), with the detected
  path shown underneath.
- Run the `/impeccable` pass on the form change. No new windows.

## 7. Phases (each phase leaves `main` green: `task lint`, `task test`, and builds on macOS + Windows CI)

**Phase 0: bug fix, independent, ship first.** `Engine.Test` and `tunnelRunner.handle` call `client.Dial` on the SSH client
with no deadline. When the SSH server is fine but the remote host silently drops packets (a firewall), the dial hangs for the
OS TCP timeout (often >60 s). Then the MCP `test_tunnel` call fails with `control.sock: i/o timeout` instead of "nothing is
answering on host:port". Seen in real use. Fix: `client.DialContext` with the test's ctx in `Test`, and a dial timeout
(`DialTimeout`, 10 s) in `handle`. Add an engine test with a remote that blackholes (a listener that never accepts, or a
non-routable address behind the test sshd).

**Phase 1: upstream refactor (no behaviour change).** §4.1. All existing tests pass; add a fake `upstream` to unit-test
`tunnelRunner` in isolation.

**Phase 2: config + validation.** §3, with tests: back-compat load, SSM validation table, `ServerKey`/`NeedsRestart`.

**Phase 3: `ssmSession`.** §4.2–4.5 behind interfaces so it's testable without AWS:
- `ssmAPI` interface (StartSession, TerminateSession, DescribeInstances) + `credsLoader` interface. Fakes in tests.
- `pluginRunner` interface. In tests, a **fake plugin**: a tiny Go test binary (built in `TestMain`) that accepts the same
  argv, prints the ready line, listens on the inner port and forwards to a local echo/"speaks-first" server, with flags to
  simulate exit-after-N-seconds, refuse, and crash-on-start.
- Tests: happy path, each row of the §4.4 table, idle-exit fast reconnect, held connections during reconnect, wake,
  token redaction in logs (assert the token string never appears in activity or MCP output), `goleak` clean, plugin
  process reaped on stop (no orphans; check on Windows too).

**Phase 4: UI + MCP + ctl.** §6. MCP: add `transport`, `awsProfile`, `awsRegion`, `ssmTarget` to `specArgs`. Make
`sshHost`/`sshUser` optional in the JSON schema (server-side validation enforces them for SSH). Update `fieldDocs` and the
server `Instructions` ("PipeWrench manages SSH and AWS Session Manager tunnels…"). `ctl add` flags to match.

**Phase 5 (optional): paste import** of `aws ssm start-session … --parameters host=…,portNumber=…,localPortNumber=…`.

**Phase 6: docs + acceptance.** README section (prerequisites: plugin install, AWS sign-in, the IAM permissions a user
needs, listed below), UX.md update, and the private acceptance run (§8).

Minimum IAM for a user (put this in the README as an example policy, with placeholders):
`ssm:StartSession` on the target instance ARN **and** on
`arn:aws:ssm:*::document/AWS-StartPortForwardingSessionToRemoteHost`; `ssm:TerminateSession` on
`arn:aws:ssm:*:*:session/${aws:username}-*`; `ec2:DescribeInstances` (only for `tag:Name=` targets).

## 8. Acceptance

Automated (CI, both OSes): everything in phase 3 with the fake plugin. No AWS access in CI.

Manual, on the owner's machine, using the targets in `docs/private/SSM-ACCEPTANCE.md` (read-only connects only; never
write data):
1. Add the private tunnels via MCP (`add_tunnel` with `transport: "ssm"`, `startOnLaunch: true`, `start: true`). Each goes green.
2. A client connects through each one (e.g. `mysql --defaults-file=<a tunnel defaults file> -e "SELECT 1"`).
3. Leave them idle 25 min: each AWS session ends (idle) and reconnects on its own, and a client connect afterwards works first time.
4. Sleep the laptop 10 min, wake: green within 30 s.
5. Wi-Fi off 2 min → reconnecting; on → green.
6. Expire/clear the SSO cache (or use a profile with no creds) → needs-you with the right copy; sign in → recovers with no click.
7. Quit PipeWrench → no `session-manager-plugin` processes left. Relaunch → the startOnLaunch tunnels come back.
8. Point a target at a remote port that's firewalled → `test_tunnel` returns a clear message in <20 s (not a socket timeout).
9. Same run on Windows.

## 9. Owner decisions needed

1. **Session token on the plugin's command line.** (a) Accept for v1: it's what the AWS CLI does, the token is short-lived
   and single-session, and long-lived keys never go there. **Recommended.** (b) Build an embedded Go implementation of the
   Session Manager data channel (a websocket protocol; the plugin is Apache-2.0 open source) so nothing goes on argv and the
   plugin dependency disappears. That's several more days of work and a protocol PipeWrench must then maintain. If (a), record
   it in `docs/PLAN.md` §14 as a documented exception to "never put credentials on command lines" and put (b) in the backlog.
2. **`tag:Name=` targets.** Recommended yes (instances get replaced). It needs `ec2:DescribeInstances`, which some users won't
   have; instance IDs keep working without it.
3. **Name in the UI**: "AWS Session Manager" (recommended, matches AWS docs) vs "AWS SSM".

## 10. Non-goals reminder for the builder

- Don't change SSH behaviour beyond the phase 0 fix.
- Don't add reconnect/keepalive knobs to the UI.
- Don't shell out to the `aws` CLI for anything (the SDK covers credentials, StartSession, TerminateSession, DescribeInstances).
- Don't read `~/.aws/credentials` yourself. Only the SDK does, and the profile-name autocomplete parses `~/.aws/config`
  section headers only.
- No real hostnames, instance IDs, account IDs or profile names in tracked files, fixtures, tests or commits.
