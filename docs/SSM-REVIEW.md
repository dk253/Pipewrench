# Brutal review: docs/SSM-PLAN.md

Reviewed 2026-12-24 against the code on `main` and the official plugin source (aws/session-manager-plugin 1.3.0.0).
Severity: **B** = blocks shipping / wrong design, **M** = will bite in real use, **m** = minor.

## The big one

### R1 (B). Requiring `session-manager-plugin` breaks "dead simple", and it's avoidable
The plan makes every user (including the Windows colleagues) install an AWS binary from outside the app, and PipeWrench
then has to find it on a GUI app's minimal PATH. It also forces §9.1's session-token-on-argv exception to the
"no credentials on command lines" rule.

The plugin is ~4.5k lines of Apache-2.0 Go (`datachannel`, `communicator`, `message`, `encryption`,
`sessionmanagerplugin/session/portsession`). Its external dependencies are the AWS SDK v2, gorilla/websocket, xtaci/smux
and a UUID library. Vendoring the protocol code in-process (with its LICENSE and NOTICE, under
`internal/third_party/ssmplugin`) gives:
- **zero extra installs** on macOS and Windows;
- **no token on argv**, so §9.1 goes away entirely and the CLAUDE.md rule holds;
- **no inner port and no second hop** (§4.2 step 4). PipeWrench's own listener hands each accepted connection straight to
  a smux stream, which removes the bind-:0-close-reuse race and the "Waiting for connections" stdout scraping (step 6);
- **no orphaned plugin processes** after a crash (see R6), and no job-object or process-group code;
- **real errors instead of log scraping** for degraded detection (R4): a stream that fails to open is a typed error.

Cost: we own a vendored copy of AWS's protocol code. Mitigation: vendor it verbatim (only import paths and the logger
adapted), record the upstream commit, and keep a `task ssm:vendor-diff` that diffs against upstream. **Recommendation:
do this instead of §4.2's plugin binary.** The rest of the plan (data model, classification, UX, phases) mostly stands.

## Engine and behaviour

- **R2 (B). `Test` for SSM reports success for a firewalled remote.** §4.5 accepts "connection stays open 2 s" as a
  pass. Through SSM, a blackholed remote looks exactly like that, because the agent's dial on the target just hangs. That
  contradicts acceptance #8. Fix: pass only if the remote sends bytes (speak-first services: MySQL, SSH, SMTP,
  AMQP-after-header…). Otherwise return a distinct **"connected through AWS; couldn't confirm anything is answering on
  host:port"** result (`ok: true, confirmed: false`) instead of a false green. With the embedded mux we also get the
  agent's stream-open error when the dial is refused.
- **R3 (M). Multiplexing depends on the agent version on the target.** Many connections per session needs SSM Agent
  ≥ 3.0.196.0 (`TCPMultiplexingSupportedAfterThisAgentVersion` in the plugin's config). Older agents fall back to basic forwarding: **one TCP connection at a time**, which silently breaks
  connection pools (MySQL, Redis clients). Detect it from the handshake and show a degraded hint ("This server's SSM
  Agent is old; only one connection at a time works. Update the agent.").
- **R4 (M). The degraded heuristic counts the wrong bytes.** "0 bytes in both directions" never fires for
  client-speaks-first protocols (Redis, HTTP), because the client sends bytes. Use "0 bytes **from the remote**, closed
  within 2 s, three times in a row", or better (with R1), the stream-open error itself.
- **R5 (M). Idle timeout vs pooled client connections.** Reconnecting fast after the 20-minute idle end helps *new*
  connections only. Pooled connections the app is holding die with the session. That's unavoidable, but the plan should
  say so, and the activity line should say "AWS ended the idle session; reconnected. Apps holding old connections will
  reconnect." Don't try to keep it alive by sending traffic.
- **R6 (M). Crash → orphaned plugin processes holding live AWS sessions** (only relevant if the plugin binary is kept).
  Process groups don't die with a crashed parent on macOS. That would need a PID file and reaping on startup. R1 removes
  the problem.
- **R7 (M). `credential_process` breaks under a GUI app's PATH.** Finder-launched apps get
  `/usr/bin:/bin:/usr/sbin:/sbin`. `aws-vault`, `granted`, 1Password's `op` and similar live in `/opt/homebrew/bin` or
  `/usr/local/bin`, so the SDK's credential_process exec fails with "no AWS sign-in" even though the terminal works.
  Fix: on macOS, prepend the common Homebrew paths (and the login shell's PATH, read once) to the process env before
  loading AWS config.
- **R8 (M). Throttling at wake.** Seven tunnels each calling GetCredentials, DescribeInstances and StartSession at the same
  moment after wake invites `ThrottlingException`. Share one credentials cache per profile+region, cache tag→instance
  resolution for 60 s, and stagger session starts with jitter.
- **R9 (m). Group-level status in the UI assumes pooling.** The frontend shows a server-level reason when all tunnels in
  a group share a message, and groups by `ServerLabel`. SSM tunnels sharing a target label have independent sessions, so
  suppress server-level reasons for SSM groups.
- **R10 (m). Session encryption (KMS).** If the account's Session Manager preferences turn on KMS encryption, the
  handshake requests key exchange and the client needs `kms:GenerateDataKey`. The vendored code supports it. Add the IAM
  action to the README policy and an "AWS won't let you decrypt the session" classification for KMS AccessDenied.
- **R11 (m). Max session duration** (account preference, up to 24 h) ends sessions too. It's the same "reconnect
  immediately if the session lasted > 60 s" path. Fine, but log it as "AWS session reached its time limit".

## Data model, validation, MCP

- **R12 (m).** `tag:Name=` should also accept the instance-ID forms `i-…` (EC2) and `mi-…` (hybrid). The plan does that.
  Also allow `tag:<Key>=<Value>`, generally, for free. Same API call.
- **R13 (m).** `ServerKey` includes remote host:port, which is right for sessions. But `SharesPortWith` and `TakeOverPort`
  are keyed by local port, so they're unaffected. Good. No change needed; noted so nobody "fixes" it.
- **R14 (m).** MCP: `list_tunnels`/`get_tunnel` output (`control.TunnelInfo`) also needs the AWS fields, not just `specArgs`.
- **R15 (m).** Region resolution order should be explicit: tunnel field → profile's `region` → `AWS_REGION` env → needs-you.
  GUI apps don't inherit `AWS_REGION` from the shell, so don't rely on the env.

## UX

- **R16 (M). "Run `aws sso login`" assumes the AWS CLI is installed**, and the plan's whole point is not needing it.
  Colleagues on SSO without the CLI are stuck. v1: show the copy-command fix **and** a **Sign in to AWS** button that
  runs the SDK's SSO OIDC device flow (opens the browser, writes the standard `~/.aws/sso/cache` token the CLI uses).
  It's ~150 lines with `ssooidc` and keeps the "no extra software" promise. Static-key and credential_process profiles
  are unaffected.
- **R17 (m).** The segmented control label "Connect through" is good. Keep "AWS Session Manager" (§9.3, matches AWS docs).
- **R18 (m).** Profile autocomplete: also list `sso-session` sections? No. Users pick profiles, not sessions. List
  `[default]` and `[profile x]` only.

## Phasing and acceptance

- **R19 (m).** Phase 0 is correct and real (`internal/tunnel/test.go:38` and `tunnel.go:276` use `client.Dial` with no
  deadline). `ssh.Client.DialContext` exists, so use it in both places.
- **R20 (M). Acceptance touches production databases.** Read-only `SELECT 1`, `PING` and an AMQP handshake are fine, but
  the plan should say explicitly that the builder adds the prod tunnels **switched off** with `startOnLaunch: false`, and
  only the owner decides which stay on.
- **R21 (m).** CI can't test against AWS. With R1, the fake is an in-process fake SSM data-channel websocket server
  (handshake, acks, smux), not a fake plugin binary. That's cheaper to write and runs on both OSes without building helper
  binaries.

## Decisions applied (owner, 2026-12-24)

1. **Build it in** (R1): vendor the official plugin's protocol code; no plugin binary, no token on argv. §4.2 steps 4-6
   and §9.1 are superseded.
2. **Sign in to AWS button** (R16): SSO OIDC device flow in-app, plus a copy-command fix.
3. **Downloads on GitHub Releases**, linked from a a public download page download page via `releases/latest/download/…`.
4. **Acceptance: dev and prod, read-only.** Prod tunnels are added switched off and only turned on briefly for the check.
5. Builder defaults (not asked): "AWS Session Manager" naming, `tag:Key=Value` targets, unsigned builds for now.
