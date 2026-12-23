# PipeWrench — MVP Build Plan

> Name: **PipeWrench** (repo: `Pipewrench`). Menu bar label may be shortened to "Wrench".
> A modern, cross-platform (macOS Apple Silicon + Intel, Windows) replacement for **Secure Pipes** (v0.99.10, Intel-only, abandoned). It is a menu bar / system tray app that manages persistent SSH local port forwards ("tunnels") to databases and servers.

This document is the full brief for the agent building the MVP. Read all of it, plus **`docs/UX.md` (the UX spec; it wins over anything here on UX)** and **`/PRODUCT.md`**, before writing code. Screenshots are in `./private/screenshots/` (gitignored: they show real hostnames) and a sanitized config fixture is in `./fixtures/`. They live in `docs/private/screenshots/` and `docs/fixtures/` in this repo; copy the fixture into `internal/importer/securepipes/testdata/` when building the importer.

---

## 1. Why this exists

- Secure Pipes is Intel-only and runs under Rosetta, which is being phased out. It is unmaintained.
- Under the hood it writes a per-connection `ssh_config` file and spawns `/usr/bin/ssh` with `-L` forwards. It also adds keepalive and auto-reconnect, plus a menu bar UI.
- The owner uses it every day for about 14 tunnels: MySQL, Postgres, MongoDB, Redis, RabbitMQ (AMQP and the admin UI) and Grafana.
- The owner also needs Windows support.

## 2. MVP goals and non-goals

### Goals (MVP)
1. A tray/menu bar app listing all tunnels, with a status indicator for each and click to toggle on/off.
2. **Local port forwarding only** (`-L` equivalent): local bind addr:port → remote host:port via an SSH server.
3. Auth: **ssh-agent first**, then an identity file. If the key has a passphrase, prompt for it and offer to save it to the OS keychain. Password auth is supported as well, also stored in the OS keychain.
4. Host key verification against known_hosts, with a trust-on-first-use prompt.
5. **On means on:** a tunnel the user turned on stays on and keeps reconnecting (keepalive, backoff, wake/network triggers) until the user turns it off. There are no reconnect or keepalive knobs in the UI (docs/UX.md §2.1).
6. Reconnect after sleep/wake and network changes.
7. A "start on app launch" setting per connection, and "launch at login" for the app.
8. One main window (list grouped by server + inline detail/editor) to add, edit, delete and duplicate tunnels, plus a one-pane Settings window (docs/UX.md §2.3–2.7). It replaces Secure Pipes' Preferences and three-tab editor.
9. **One-click import from Secure Pipes** (Section 7). This must reproduce the owner's 14 tunnels exactly.
9a. **Fast first run for new users:** `~/.ssh/config` host autocomplete + `LocalForward` import, and **paste an `ssh -L …` command** to fill the form (§7.1, docs/UX.md §2.4, §2.6).
10. Builds for macOS arm64 and amd64 **and Windows x64 at the same bar**: two of the owner's colleagues use Windows daily. That means the same UX, resilience and acceptance tests (§8, §10).
11. **The owner's local Claude (Claude Code / Claude Desktop) can fully manage tunnels**: list, inspect, add, edit, remove, start, stop and test them, through a bundled MCP server (§6.7). Changes made by Claude take effect live in the running app, with no restart and no hand-editing of `config.json`.

### Non-goals (MVP), tracked in §13
Remote forwards (`-R`), dynamic SOCKS (`-D`), HTTP proxy, "script for SSH server hostname", Bonjour advertising, managed/remote config server, ProxyJump, and auto-update.

**Release gate (not needed for the MVP dev build; required before any public download):** code signing + notarization on macOS, and code signing on Windows (§13 #1). Without them, Gatekeeper and SmartScreen warnings are the first thing a new user hits.

---

## 3. Reference screenshots (the existing app)

### 3.1 Menu bar menu
![Menu bar](private/screenshots/01-menu-bar.png)
- Section header "Local Forwards", then one item per connection: `Connect <Name>`. Each has a status dot. The label changes to `Disconnect <Name>` when the tunnel is up.
- Separator, then `Preferences… ⌘,` and `Quit ⌘Q`.
- **Replaced by** docs/UX.md §2.2: name-first rows, status glyphs and captions. No submenus.

### 3.2 Connections list (Preferences → Connections)
![Connections list](private/screenshots/02-connections-list.png)
- A grouped list ("Local Forwards"). Each row shows the name and a subtitle, e.g. `Local bind *:5672 forwards to localhost:5672 via mq.example.com:22`.
- `+` / `−` buttons and a gear menu (duplicate, import, export).
- The window has toolbar tabs **Connections | General | Info**.

### 3.3 Edit connection: "Connection" tab
![Connection tab](private/screenshots/03-edit-connection-tab.png)
Fields: Connection Name; SSH Server Address and Port (default 22); SSH Username and Password; Local Bind Address and Port; Remote Host Address and Port.

### 3.4 Edit connection: "Options" tab
![Options tab](private/screenshots/04-edit-options-tab.png)
- Use ssh identity file [path] [Select…]
- Compress data
- Strict host key checking
- Add these options to SSH config (free text). **Our version:** drop this. If we need an escape hatch later, add "Advanced: raw OpenSSH options".
- Start this connection when the app launches
- Include this connection in the menu bar menu
- Automatically retry connection on disconnect after [30] seconds

### 3.5 Edit connection: "Advanced" tab
![Advanced tab](private/screenshots/05-edit-advanced-tab.png)
- Send server alive messages every [30] seconds
- Disconnect after [5] unanswered server alive messages
- Use script for SSH server *(post-MVP)*
- Connect using web proxy host:port, with optional username/password *(post-MVP)*
- Advertise via Bonjour using service name *(post-MVP)*

**UI guidance:** Secure Pipes is a **functional reference only**, showing which data exists. Do **not** keep its information architecture (verb-first menu, Preferences tabs, three-tab modal editor). The UX is specified in **`docs/UX.md`**: native look, system font and accent, light/dark, compact. Do not copy Secure Pipes' icons or artwork.

---

## 4. Acceptance data (the owner's real tunnels)

> **The real table lives in `docs/private/ACCEPTANCE.md` (gitignored).** Read it from the owner's machine. Never copy real hostnames, IPs or usernames into tracked files, commits, test fixtures or issues.

Shape of that data, which the app must handle:
- **14 local forwards** across about 9 SSH servers. Several servers carry multiple tunnels: one has 4 (MySQL, MongoDB, RabbitMQ and its admin UI), and two others have 2 each. Services: MySQL, Postgres, MongoDB, Redis, RabbitMQ (AMQP + admin UI) and Grafana.
- None have `startOnLaunch` enabled. All have keepalive 30s / max 5, reconnect 30s, strict host keys on, compression off, and include-in-menu on. Most have auto-reconnect on.
- **Local port clashes are intentional.** One AMQP port (5672) is used by 3 tunnels and one admin port (35672) by 2. The owner runs one at a time. The app must allow saving clashing configs. When a tunnel is started while another active tunnel (ours or a foreign process) holds the port, show a clear error ("Port 5672 is in use by 'Staging RabbitMQ'" or "…by Docker"). Offer to stop the conflicting tunnel and start this one.
- **Both private keys are passphrase-protected** (RSA 4096, OpenSSH format). `id_rsa` and `id_rsa_pem` share the same fingerprint, so ssh-agent support is required for the MVP.
- **Most binds are `*`** (all interfaces), which exposes the DB ports to the LAN. See §9.
- One server is a private `10.x` IP reachable only on VPN. A connect failure there must produce a clean error, not a crash or a tight retry loop.
- The safest first live test is the one tunnel already bound to `localhost` (a MySQL, see the private file).

## 5. Tech stack

| Concern | Choice | Notes |
|---|---|---|
| Language | **Go** (latest stable) | Single static binary; good cross-compilation |
| SSH | `golang.org/x/crypto/ssh` | Client, `Dial` through the SSH conn for `-L` |
| ssh-agent | `golang.org/x/crypto/ssh/agent` | macOS/Linux: `$SSH_AUTH_SOCK`. Windows: named pipe `\\.\pipe\openssh-ssh-agent` (via `github.com/Microsoft/go-winio`) |
| known_hosts | `golang.org/x/crypto/ssh/knownhosts` | Read `~/.ssh/known_hosts` plus the app's own known_hosts file |
| Keychain | macOS: `github.com/keybase/go-keychain` (native Security.framework, item ACL = our app). Windows: `github.com/danieljoos/wincred` | **Not `zalando/go-keyring` on macOS:** it shells out to `/usr/bin/security`, so the item's ACL trusts `security`, and any process running as the user can read the secret back with `security find-generic-password -w` without a prompt. |
| MCP | `github.com/modelcontextprotocol/go-sdk` | stdio server for §6.7 |
| Desktop shell | **Wails v3** (system tray + webview windows) | Spike it in M0 with explicit go/no-go checks: tray menu updates live, a window opens from a tray click, `LSUIElement` works, and it runs on macOS 27 and Windows 11. **If it fails, don't mix `fyne.io/systray` with Wails v2.** Both want to own the macOS main thread/NSApplication, so that isn't a real fallback. Instead, keep the Go engine as a headless process (it already exists for §6.7) and put a different shell in front of the control API (e.g. Tauri v2). Stop and report to the owner before switching. |
| UI | Svelte or vanilla TS + Vite, inside Wails | Small: main window (list + detail), Settings, import sheet, fix dialogs (docs/UX.md) |
| SSH config | `github.com/kevinburke/ssh_config` | Read-only parse of `~/.ssh/config` for host autocomplete + `LocalForward` import (§7.1) |
| Plist import | `howett.net/plist` | Handles binary and XML plists |
| Launch at login | macOS: `SMAppService` via Wails or a LaunchAgent plist in `~/Library/LaunchAgents`. Windows: `HKCU\...\Run` registry key | |
| Sleep/wake | Primary (no cgo, all OSes): a 5s ticker that compares the wall-clock delta with the monotonic delta. Go's monotonic clock on darwin stops during sleep, so a gap of more than 10s means we woke. Also hook `NSWorkspaceDidWakeNotification` / `WM_POWERBROADCAST` if the shell exposes them | Verify the monotonic behaviour on Windows in M5. If the clock keeps ticking through sleep there, rely on `WM_POWERBROADCAST` |
| Network change | Poll `net.Interfaces()` + addresses every 3s and diff (no cgo, catches VPN up/down, Wi-Fi switch). Optional upgrade: `NWPathMonitor` / `NotifyIpInterfaceChange` | A change triggers an **immediate** retry of every tunnel that's waiting to reconnect, which resets its backoff |
| Logging | `log/slog` to a rotating file in the app data dir | Plus an in-app per-tunnel log viewer (last 200 lines) |

**Why embed SSH instead of spawning `/usr/bin/ssh`?** It gives precise status (connected, auth failed, host key mismatch, port in use), password and passphrase handling without askpass hacks, and identical behavior on Windows. Trade-off: `~/.ssh/config` is not honored at connect time. For the MVP we only *read* it to pre-fill tunnels (§7.1); `ProxyJump` is post-MVP (§13).

### Install prerequisites (the owner's machine doesn't have Go yet)
```bash
brew install go node
go install github.com/wailsapp/wails/v3/cmd/wails3@latest   # verify current install command in Wails docs
```

---

## 6. Architecture

```
pipewrench/
├── cmd/pipewrench/main.go          # app entry: tray app by default; subcommands `mcp` and `ctl` (§6.7)
├── internal/
│   ├── config/                  # Connection model, load/save JSON, validation, migrations
│   ├── manager/                 # single owner of config + tunnels; every mutation (UI, tray, Claude) goes through here
│   ├── control/                 # local JSON-RPC control API over unix socket / named pipe (§6.7)
│   ├── mcp/                     # MCP stdio server: thin client of control/ (§6.7)
│   ├── tunnel/                  # engine: one Tunnel per connection, state machine, keepalive, reconnect
│   ├── auth/                    # agent, key file (+ passphrase), password; keyring access
│   ├── hostkeys/                # known_hosts verify + TOFU prompt callback
│   ├── importer/securepipes/    # plist → []config.Connection (+ known_hosts migration)
│   ├── importer/sshconfig/      # ~/.ssh/config hosts + LocalForward → suggestions/tunnels; `ssh -L` command parser
│   ├── platform/                # launch-at-login, sleep/wake, app data dirs (build tags per OS)
│   └── ui/                      # Wails bindings/services exposed to frontend; tray menu builder
├── frontend/                    # Vite app: main window (list + detail), Settings, import sheet, fix dialogs (docs/UX.md)
├── docs/                        # PLAN.md, UX.md, REVIEW.md, fixtures/, private/ (gitignored)
└── Taskfile.yml                 # setup, dev, check, test, build:mac, build:windows (§11.1)
```

### 6.1 Data model (`internal/config`)
```go
type Connection struct {
    ID           string   `json:"id"`            // UUID; reuse Secure Pipes UUID on import
    Name         string   `json:"name"`
    SSHHost      string   `json:"sshHost"`
    SSHPort      int      `json:"sshPort"`        // default 22
    SSHUser      string   `json:"sshUser"`
    AuthMethod   string   `json:"authMethod"`     // "agent" | "key" | "password" | "auto" (default: auto = agent → key → password)
    IdentityFile string   `json:"identityFile"`   // supports ~ expansion
    LocalBind    string   `json:"localBind"`      // "127.0.0.1" default; "*" → 0.0.0.0 (and [::])
    LocalPort    int      `json:"localPort"`
    RemoteHost   string   `json:"remoteHost"`     // resolved on the SSH server side
    RemotePort   int      `json:"remotePort"`
    StartOnLaunch  bool   `json:"startOnLaunch"`
    ShowInMenu     bool   `json:"showInMenu"`      // default true
    // Engine tuning: NOT shown in the UI (docs/UX.md §2.1). Settable via config/MCP only.
    KeepAliveSec       int `json:"keepAliveSec"`       // default 15
    KeepAliveMaxMissed int `json:"keepAliveMaxMissed"` // default 3
    // Kept only for Secure Pipes round-trip fidelity; the engine ignores them:
    // always reconnects, always TOFU-checks host keys, never compresses.
    Legacy *LegacyOptions `json:"legacy,omitempty"` // {compress, strictHostKeys, autoReconnect, reconnectDelaySec}
    Group        string   `json:"group,omitempty"` // MVP: always "Local Forwards"; future grouping
    Revision     int      `json:"revision"`        // bumped on every save; used for optimistic concurrency (§6.7)
    UpdatedAt    time.Time `json:"updatedAt"`
    UpdatedBy    string   `json:"updatedBy"`       // "ui" | "import" | "claude" | "cli"
}
type Settings struct {
    AssistantAccess     string `json:"assistantAccess"` // "full" (default) | "readOnly" | "off" — gates §6.7 write tools
    LaunchAtLogin       bool `json:"launchAtLogin"`       // offered in context after the first tunnel goes green
    // No reconnect-on-wake, notifications or tunnel-count settings: always on / OS-controlled (docs/UX.md §2.1, §2.7)
}
type File struct { Version int; Settings Settings; Connections []Connection; Desired map[string]bool } // Desired: which tunnels the user has turned on, so on-means-on survives restarts when startOnLaunch is set
```
- Stored at `~/Library/Application Support/PipeWrench/config.json` (macOS) and `%APPDATA%\PipeWrench\config.json` (Windows). Write atomically (temp file + rename). Back up the previous version as `config.json.bak`.
- **Secrets are never written to config.json.** Store them in the OS keyring as service `PipeWrench` with account `<connection-id>:password` or `<connection-id>:passphrase`.
- Validation: ports 1–65535, required fields, name unique, `LocalBind` is a valid IP, `*`, or `localhost`. Ports below 1024 on macOS/Linux need root, so warn about them.

### 6.2 Tunnel engine (`internal/tunnel`)
One `Tunnel` goroutine per active connection. States:

```
Off ──(user turns on)──▶ Connecting → Connected ⇄ Reconnecting(backoff) → Connecting …
                           ↘ NeedsYou(passphrase / unknown host key / agent empty / key rejected) ──(user acts or condition clears)──▶ Connecting
                           ↘ Problem(port in use / host key changed / invalid config) ──(cause fixed)──▶ Connecting
Any state ──(user turns off)──▶ Off        ← the ONLY way to reach Off
```
**The core promise is "once I turn a pipe on, it stays on until I turn it off."** Every failure gets classified. **None of them turn the tunnel off.** The user's toggle stays on, and the state says what's wrong:

| Failure | Class | Behaviour |
|---|---|---|
| DNS failure, connect timeout/refused, network unreachable, keepalive lost, connection reset | **transient** | Reconnecting with backoff; immediate retry on wake or network change |
| Agent unreachable or empty, passphrase needed, password needed, unknown host key | **needs you** | Stay "on" (amber, "Needs you"). Prompt once and notify once. Re-check the agent every 30s and on wake, and resume automatically when keys appear. **Never silently turn the tunnel off.** |
| Auth rejected *after* offering a key the server refused | **needs you** | Same, with message "Server rejected key ~/.ssh/id_rsa for root@host" |
| Host key mismatch, local bind failed (port in use), validation error | **problem** | Don't touch SSH, and show the exact cause with fix buttons (docs/UX.md §2.5). Port in use: re-probe the bind every 10s and come up by itself when the port frees. Host key changed: wait for the user. Invalid config: wait for an edit |
| SSH up, but `Dial remoteHost:remotePort` fails on the server | **degraded** | Tunnel stays connected (the SSH side is fine). Show "Connected, but localhost:3306 refused on staging" in amber. Clear it on the next successful dial |

- **Start:** (1) `net.Listen` on bind:port **first**. If that fails, report "port in use" plus the owner immediately and don't touch SSH. Find the owner from our own tunnels first; for a foreign process, use `lsof -nP -iTCP:<port> -sTCP:LISTEN` on macOS or `GetExtendedTcpTable` on Windows to show its name ("…in use by `com.docker.backend`"). (2) Dial SSH with a 10s timeout (`ConnectTimeout 10`, like Secure Pipes). (3) For each accepted local conn: `client.Dial("tcp", remoteHost:remotePort)`, then `io.Copy` both ways and close both on EOF.
- **Wildcard shadowing (must handle):** Go sets `SO_REUSEADDR` on Unix listeners, and on macOS/BSD that lets `0.0.0.0:5672` bind successfully even when another process already holds `127.0.0.1:5672`, such as a local Docker RabbitMQ. Clients connecting to `localhost` then silently reach **the other process**, and the owner ends up talking to the wrong broker or DB. Before binding a wildcard, also check `127.0.0.1:port` and `[::1]:port` (bind-probe or `lsof`). Treat any holder as "port in use". Likewise, `localhost` must bind **both** 127.0.0.1 and ::1. If one fails, the start fails; never bind halfway.
- **Hold, don't drop, during reconnect.** Keep the listener open. While the tunnel isn't Connected, accepted conns **wait up to 15s** for the SSH client to come back (a channel/cond on "connected") and are only closed if it doesn't. Most DB drivers and GUIs then ride through a short blip without the user seeing an error.
- **Shared SSH sessions per server.** Pool `ssh.Client`s keyed by `(sshHost, sshPort, sshUser, auth identity)`. The owner has 4 tunnels to one server and 2 each to two others. With pooling they do one auth, one TOFU, one keepalive and one reconnect, and recover together. Tunnels still start and stop individually; the client closes when its last tunnel stops. The data model stays flat; the window groups rows by server and shows the shared connection status on the group header (docs/UX.md §2.3). Emit a per-server event too, so notifications can be grouped per server.
- **Keepalive:** every `KeepAliveSec`, send `client.SendRequest("keepalive@openssh.com", true, nil)` in a goroutine, wait for the reply with a timer of `KeepAliveSec`, and count a timeout as a miss. A dead TCP connection can block the write itself, so also set TCP keepalive on the underlying `net.Conn`. After `KeepAliveMaxMissed` consecutive misses, close the client and go to Reconnecting. **Defaults: 15s × 3** (dead-link detection in about 45s), applied to new **and imported** tunnels. Secure Pipes' 30 × 5 is replaced on import and stated in the import preview, since there's no UI to change it afterwards.
- **Reconnect:** first retry after 2s, then 5s, 10s, 20s, 40s, then jittered backoff capped at **60s** (not 5 min). The cap is low because the wake and network-change triggers handle the "VPN just came up" case, and a 5-minute wait looks like the app is broken. Reset backoff after 60s of healthy connection.
- **Wake/network change:** on wake, force-close all Connected clients and reconnect immediately, without waiting for the keepalive timeout. On a network change, probe each Connected client with a keepalive straight away and immediately retry every Reconnecting tunnel.
- **Compression:** `x/crypto/ssh` has no built-in zlib support. Not offered: no UI and no fake. The imported flag is kept in `legacy` only.
- **Stop:** close the listener, all piped conns and the client. This must be idempotent.
- Events go to the UI via a channel or pub-sub: `{id, state, message, since, bytesIn, bytesOut, activeConns}`.
- **Concurrency:** use `context.Context` per tunnel; no goroutine leaks. Write a test that starts and stops 100× and asserts no leaks with `go.uber.org/goleak`.

### 6.3 Auth (`internal/auth`)
Order for `auto`:
1. **ssh-agent**, if reachable. On macOS, `SSH_AUTH_SOCK` is set for GUI apps by launchd. Verify this when the app is launched from Finder, not just from a terminal. **Gotcha:** Apple's agent starts **empty** after every reboot. Keychain-stored passphrases are only loaded when `/usr/bin/ssh` runs with `UseKeychain yes` or someone runs `ssh-add --apple-load-keychain`. So at launch-at-login the agent usually has no keys, and that is exactly when PipeWrench needs them. Handle it three ways:
   - (a) fall through to step 2, which uses our own Keychain-saved passphrase. This is the reliable path.
   - (b) re-check the agent every 30s while in "needs you", so a later `ssh` in a terminal unblocks us automatically.
   - (c) in the passphrase prompt, offer "Load my keys from macOS Keychain" (runs `ssh-add --apple-load-keychain` with no secrets on the command line).
2. **Identity file:** parse the key. On `*ssh.PassphraseMissingError`, look up the passphrase in the keyring. If it's missing, go to **needs you** and ask via the fix flow (an inline field in the status block, or a small window from the tray; "Remember in Keychain" checked by default, docs/UX.md §2.5), then retry.
3. **Password:** from the keyring. Also handle `keyboard-interactive`, answering with the password.
- Support RSA (rsa-sha2-256/512), ECDSA and Ed25519 keys, in OpenSSH and PEM formats.
- Never log secrets. Redact them in error messages.

### 6.4 Host keys (`internal/hostkeys`)
- Check against `~/.ssh/known_hosts` (read-only) and `<appdata>/known_hosts` (read/write).
- **Unknown host:** always TOFU, once **per server** (not per tunnel). Show "First time connecting to host" with the SHA256 fingerprint behind *Show fingerprint*, and buttons **Trust and Connect** / **Cancel**. On accept, append the key to the app's known_hosts. There's no strict on/off option.
- **Mismatch:** always a hard error with a scary message and both fingerprints, never a silent accept. The user can explicitly choose **Trust New Identity…** (a destructive-styled confirmation that shows both fingerprints) from the error UI.
- Secure Pipes' per-connection known_hosts files use the connection UUID as `HostKeyAlias`. Migrate them (§7).

### 6.5 Tray menu (`internal/ui`)
**Spec: docs/UX.md §2.2.** Engineering notes:
- Native menu via Wails. Rows are glyph + name, alphabetical, and never reordered by state. A caption item (disabled, indented) is shown only while the tunnel is on. Clicking the name toggles; clicking a caption that ends in `…` opens the fix.
- Glyph images per state (○ ◌ ● ◐ ! ✕) are non-template images so their colours show. The **tray icon** is a template image with 3 states: idle / healthy / attention badge (attention after 60s of not connecting, or at once for needs-you or a problem).
- Rebuild the menu on state events, debounced 250ms. Don't rebuild while the menu is open if the platform can't refresh it in place.
- Windows: left- and right-click open the menu; double-click opens the main window.
- Only show tunnels with `ShowInMenu`. "Turn All Off" only when ≥1 is on.
- **Quit:** stop all tunnels gracefully (2s max), then exit.

### 6.6 Windows (frontend)
**Spec: docs/UX.md §2.3–2.10.** It covers the main window (list grouped by server + inline detail/editor with Save / Save & Restart), the fix flows, the first-run empty state, the one-pane Settings window, the import sheet, delete with an Undo toast, and the copy vocabulary (Turn On / Turn Off). There's **no Test connection button** in the UI; turning on is the test. Notifications are grouped per server, rate-limited, and controlled by the OS (no in-app toggle).

### 6.7 Local Claude control (MCP + CLI) (`internal/control`, `internal/mcp`)

**Goal:** the owner can say to Claude "add a tunnel to the staging server's Postgres on 5434", "change CRM MySQL to bind localhost only", "delete the Old RabbitMQ Admin tunnel" or "why is VPN Postgres red?" and it just happens in the running app.

**Architecture: one writer, many clients.**
```
Claude Code / Claude Desktop ──stdio──▶ pipewrench mcp ──┐
Terminal / scripts ─────────────────▶ pipewrench ctl ──┼──JSON-RPC──▶ control API ──▶ manager ──▶ config.json + tunnels
Tray + main window UI ──────────────(in-process)───────┘                (inside the running app)
```
- The running app is the **only** process that reads or writes `config.json` and owns tunnels. The UI, the tray, the CLI and Claude all go through the same `manager` methods, so validation, port-clash checks, live apply and events behave identically whoever made the change.
- **Control API:** JSON-RPC 2.0, newline-delimited, served by the app on:
  - macOS: unix socket `~/Library/Application Support/PipeWrench/control.sock` (socket `0600`, dir `0700`). Reject peers whose UID differs from ours (`getsockopt LOCAL_PEERCRED`).
  - Windows: named pipe `\\.\pipe\PipeWrench-<user SID>` with a DACL that grants only the current user (`go-winio` `PipeConfig.SecurityDescriptor`).
  - Binding the socket/pipe also serves as the **single-instance lock**. If it's already held by a live app, a second launch just asks the first to open its main window and exits.
- **`pipewrench mcp`:** the same binary, started by Claude as a stdio MCP server, using the official Go SDK (`github.com/modelcontextprotocol/go-sdk`). It's a thin translator from MCP tools to control-API calls and holds no state of its own. If the app isn't running, it launches it (`open -g -a PipeWrench` / `Start-Process`) and waits up to 5s for the socket. If that fails, it returns a clear tool error. It never falls back to editing the file directly.
- **`pipewrench ctl`:** the same calls for humans and scripts (`ctl list`, `ctl add --json -`, `ctl rm "CRM MySQL"`, `ctl up/down <name>`, `ctl status --json`). This **replaces the hidden `--headless` dev CLI** from M1: the integration tests and the owner both drive the engine through it.

**MCP tools** (names are stable API; tunnels are addressed by `id` or exact `name`):

| Tool | Does | Notes |
|---|---|---|
| `list_tunnels` | All tunnels with full config + live state (`state`, `message`, `since`, `activeConns`) | Read-only |
| `get_tunnel` | One tunnel, plus its last 50 log lines (redacted) | Read-only. This is how Claude answers "why is it red?" |
| `add_tunnel` | Create from a full or partial spec; unspecified fields get the app defaults (§6.1) | Returns the saved tunnel, `revision`, and any warnings (port clash with a saved tunnel, `*` bind, port < 1024) |
| `update_tunnel` | Partial patch (`{id, revision?, changes:{…}}`) | If `revision` is given and stale, fail with `conflict` and return the current record. If the tunnel is running and a connection-affecting field changed, apply on next start and return `pendingRestart: true`, unless `restart: true` was passed |
| `remove_tunnel` | Delete. Stops it first if running | Returns the **full deleted record** so Claude can re-create it if the owner says "undo" |
| `start_tunnel` / `stop_tunnel` | Toggle | Start returns once the state is `connected` or a terminal error (10s timeout), so Claude can report the actual outcome |
| `test_tunnel` | SSH connect + auth + dial remote, without binding the local port (MCP/CLI only; not in the UI) | Works on a saved tunnel or an unsaved spec |

Every tool description includes the field list, units and defaults so Claude doesn't have to guess. Validation errors come back structured (`{field:"localPort", error:"must be 1–65535"}`) so Claude can correct itself and retry.

**Guardrails (non-negotiable):**
1. **No secrets cross this API, in either direction.** There are no tools to read or set passwords or passphrases, and no fields that carry them. If a tunnel needs one, `start_tunnel` returns `state: "needsInput", message: "Waiting for the SSH key passphrase in PipeWrench"`, and the app shows its own prompt. Claude never sees it.
2. **Host-key trust is human-only.** TOFU approval and "remove old key and retry" exist only in the app UI. Over the API they surface as `needsInput` / `hostKeyMismatch` with fingerprints, never as something Claude can accept.
3. **LAN exposure needs explicit intent.** Setting `localBind` to `*`, `0.0.0.0`, `::` or a non-loopback IP requires `allowLanExposure: true` in the same call. Without it the call fails, explaining why. The UI shows its usual ⚠ badge.
4. **The owner always sees what Claude did.** Every write is stamped `updatedBy: "claude"`, appended to an audit log (`<appdata>/audit.log`: timestamp, tool, tunnel id/name, before/after diff, secrets impossible by construction), and raises a quiet notification ("Claude added 'Staging Postgres'"). Each tunnel's Activity shows "Changed by Claude … — Undo" (docs/UX.md §2.7).
5. **Recoverable.** Each write keeps the previous `config.json` as a rolling snapshot in `<appdata>/history/` (last 50). `remove_tunnel` returns the deleted record.
6. **Kill switch.** The Settings window has *Claude can:* **Manage tunnels** (default) / **Only look** / **Nothing**. Read-only exposes only `list_tunnels`, `get_tunnel` and `test_tunnel`. Off makes `pipewrench mcp` refuse every call. `ctl` is separate: it identifies itself as `cli` and isn't affected by this switch, because it's the owner typing.
7. The control API exposes **only** the operations above. There's no generic "set config", no file paths that are read back to the caller (an `identityFile` path is stored, never read and returned), and no exec.

**Setup UX (one click):** the Settings window's **Claude** section (docs/UX.md §2.7):
- If `claude` is on `PATH`, a button runs `claude mcp add --scope user pipewrench -- "<path to app binary>" mcp` and shows the result. Otherwise it shows that exact command with a Copy button.
- For Claude Desktop, a second Copy button gives the JSON snippet for `claude_desktop_config.json`.
- A status line shows "Last used by Claude: 2 minutes ago" so the owner knows it's wired up.

**Acceptance:** from a fresh Claude Code session, with only the MCP server installed, Claude can (a) list all 14 imported tunnels with live status, (b) add a new tunnel and start it, and the tray dot turns green, (c) change its local port while it's running and restart it, (d) remove it, and (e) when asked to bind `*` without `allowLanExposure`, get refused and explain why. All five show in the audit log, and no passphrase ever appears in the MCP transcript.

---

## 7. Secure Pipes importer (`internal/importer/securepipes`)

**Source:** `~/Library/Preferences/net.edgeservices.connections.plist` (macOS only; hide the menu item on Windows). It's a real binary/XML plist; use `howett.net/plist`.

**Structure:** see `fixtures/sample-connections.plist`.
```
root (dict)
└── "Local Forwards" (dict)
    └── "children" (dict)  name → { "type": 1, "config": {…} }
```
`type: 1` = local forward. Skip any other type, and any section other than "Local Forwards", but log it.

**Field mapping** (watch out for mixed types: bools appear as `<true/>`, `<false/>` **or** `<integer>0/1</integer>`; ports are strings; unused strings are `" "`; trim everything):

| Secure Pipes key | Type in plist | → PipeWrench field |
|---|---|---|
| `UUID` | string | `ID` |
| `name` | string | `Name` |
| `sshServer` | string | `SSHHost` |
| `sshPort` | string | `SSHPort` (int) |
| `sshUsername` | string | `SSHUser` |
| `useCustomIdentity` + `sshIdentityFile` | bool-ish + string | `IdentityFile` (only if useCustomIdentity); `AuthMethod = "auto"` |
| `localBindAddress` | string (`*`, `localhost`, IP) | `LocalBind` (keep as-is; flag `*`) |
| `localBindPort` | string | `LocalPort` |
| `remoteHost` / `remotePort` | string / string | `RemoteHost` / `RemotePort` |
| `compressData` | bool-ish | `Legacy.Compress` (ignored) |
| `strictHostKeys` | bool-ish | `Legacy.StrictHostKeys` (ignored; always TOFU) |
| `startOnLaunch` | bool-ish | `StartOnLaunch` |
| `includeInMenu` | bool-ish | `ShowInMenu` |
| `autoReconnect` | bool-ish | `Legacy.AutoReconnect` (ignored; on means on) |
| `reconnectInterval` | int | `Legacy.ReconnectDelaySec` (ignored) |
| `sshServerAliveInterval` / `sshServerAliveCountMax` | int | Not imported: new defaults 15 × 3 apply (§6.2) |
| `useHTTPProxy`, `httpProxy*`, `useScriptForHostname`, `hostnameScriptFile`, `bonjourServiceName`, `managedConnection` | — | ignore in MVP; if enabled (truthy) for any connection, show an import warning "feature X not supported yet" |
| `dirty`, `lastRevisionBy`, `revisionTime` | — | ignore |

**Passwords:** Secure Pipes may have saved SSH passwords in the macOS Keychain. The owner's connections all use keys, so password import is **not** needed for the MVP. Just leave the password empty and let the user enter it.

**Known hosts migration:** Secure Pipes stores per-connection files at `~/Library/Application Support/Secure Pipes/<UUID>.known_hosts`. Each line's host field is the UUID (it used `HostKeyAlias <UUID>`). For each imported connection, read the file if it exists, rewrite each line's host field to `[sshHost]:sshPort` (or just `sshHost` when the port is 22), and append it to PipeWrench's known_hosts. Skip duplicates. That way the owner gets no TOFU prompts on first connect.

**Generated ssh_config files** live in the same directory as `<UUID>.ssh_config`. They're useful as a cross-check in tests but aren't needed for import. Example (sanitized):
```
Host <UUID>
HostName db.example.com
Port 22
HostKeyAlias <UUID>
User root
ServerAliveInterval 30
ServerAliveCountMax 5
ConnectTimeout 10
Compression no
StrictHostKeyChecking ask
PreferredAuthentications publickey
IdentityFile "/Users/example/.ssh/id_rsa"
LocalForward localhost:3308 localhost:3306
UserKnownHostsFile ".../Secure Pipes/<UUID>.known_hosts"
```

**Import UX: docs/UX.md §2.8.** A one-sheet preview with every tunnel checked. Warnings in plain words: network-exposed binds with an unchecked "Make them private (127.0.0.1)" option; shared ports ("only one can be on at a time — that's fine"); "PipeWrench always reconnects and checks connections faster"; unsupported features listed only if enabled; duplicates (by ID) skipped and counted. The button reads "Import N Tunnels". Import is **read-only** with respect to Secure Pipes files and must never modify them.

### 7.1 SSH config + `ssh -L` paste (`internal/importer/sshconfig`)
- **Host autocomplete:** parse `~/.ssh/config` (and `Include`s) read-only. In the Server field, typing matches `Host` aliases (excluding wildcards). Choosing one fills `user@HostName:Port` and `IdentityFile`. If the alias has `ProxyJump`/`ProxyCommand`, show the inline note "Jump hosts aren't supported yet" (still fillable).
- **`LocalForward` import:** each `LocalForward [bind:]port host:hostport` under a concrete `Host` becomes a suggested tunnel. They're offered on first run and in Settings → Import, through the same preview sheet as Secure Pipes.
- **Paste an ssh command:** parse `ssh [-p port] [-i key] [-l user] -L [bind:]lport:rhost:rport [user@]host` (multiple `-L` become multiple tunnels; other flags are ignored with a note). Pure function, table-driven tests including malformed input. **Never execute anything that's pasted.**
- Windows: `%USERPROFILE%\.ssh\config`.

---

## 8. Platform notes

### macOS
- Minimum macOS 13. Build `arm64` and `amd64`; a universal binary via `lipo` is a nice-to-have.
- Menu-bar-only app: `LSUIElement = true` in Info.plist. Show the Dock icon while the main window is open, and hide it when the window closes (docs/UX.md §2.6).
- Unsigned local builds: document `xattr -dr com.apple.quarantine PipeWrench.app` in the README.
- Binding to `*` / 0.0.0.0 may trigger the macOS firewall "accept incoming connections" prompt. That's expected; mention it in the UI warning.
- Local Network privacy (macOS 15+): binding to all interfaces and talking to private LAN/VPN IPs may trigger the Local Network permission prompt. Add `NSLocalNetworkUsageDescription` to Info.plist.

### Windows
- Tray via Wails. Config lives in `%APPDATA%\PipeWrench`.
- ssh-agent via named pipe `\\.\pipe\openssh-ssh-agent` (Windows OpenSSH agent service). Pageant support is post-MVP.
- `~` in identity paths expands to `%USERPROFILE%`.
- Binding to 0.0.0.0 triggers a Windows Defender Firewall prompt.
- **MVP bar for Windows = same as macOS** (owner decision: colleagues use it daily). That means the full UX in docs/UX.md, toast notifications (grouped per server, click opens the tunnel), Credential Manager, launch at login, and sleep/network recovery. The Secure Pipes import is hidden; SSH config import and `ssh -L` paste work.
- Tray: left- and right-click open the menu, double-click opens the window. Windows 11 hides new tray icons in the overflow, so show the one-time pinning tip (docs/UX.md §2.2).
- System font Segoe UI Variable, system accent, light/dark. The window gets a taskbar button while open.
- Port-owner lookup via `GetExtendedTcpTable` + process name.

---

## 9. Security requirements
1. **Default local bind is `127.0.0.1`** for new connections. Choosing `*` / `0.0.0.0` shows an inline warning: "Anyone on your network can connect to this port." Give network-exposed tunnels a ⚠ on their row. The import sheet offers "Make them private", and the form's **Open it on** menu switches one tunnel.
2. No secrets in config.json, logs, crash output or the frontend state dump. Store them only in the OS keyring.
3. Host key mismatches are always fatal unless the user explicitly overrides them.
4. Config file permissions are `0600`; the app data dir is `0700`.
5. The frontend can only reach Go through explicit bound methods, with no generic exec or file-read bridges.
6. When the app quits, all listeners close. No orphaned port bindings.
7. The control socket/pipe is reachable only by the current OS user (§6.7). Nothing listens on TCP for control, so there's no localhost HTTP API for a browser page to hit.
8. The MCP/control API cannot read or write secrets, accept host keys, or expose a port to the LAN without an explicit flag (§6.7 guardrails).

---

## 10. Milestones and acceptance criteria

Commit after each milestone, with tests passing.

**M0 — Scaffold (½ day)**
- Wails v3 project, Go module, frontend builds, `task dev` runs. A tray icon appears with a Quit item.
- CLAUDE.md in the repo with build/test commands.
- Tooling from §11.1 wired up: `task setup/dev/check/test`, lefthook, golangci-lint, Prettier + ESLint + stylelint, CI green on macOS and Windows runners on the empty scaffold.

**M1 — Tunnel engine + CLI harness (1 day)**
- `internal/tunnel`, `auth` (agent + key + passphrase via callback), `hostkeys`.
- A headless mode, `pipewrench --headless --config x.json`, which runs the manager and control API with no tray or webview. It's driven by `pipewrench ctl` (§6.7). The integration tests use the same path.
- Integration tests against an in-process SSH server (`x/crypto/ssh` server in tests, or `gliderlabs/ssh`). Cover connect, forward bytes, keepalive timeout leading to reconnect, auth failure going to needs-you (toggle stays on), host key mismatch going to problem (never auto-accepted), a port-in-use error, and start/stop leaks.
- ✅ Acceptance: `mysql -h 127.0.0.1 -P 3307` works through a tunnel started by the CLI on the owner's machine.

**M2 — Config + importers (1 day)**
- `config` load/save/validate. Importer with unit tests on `fixtures/sample-connections.plist` (mixed bool types, `" "` strings, port clash detection). Known_hosts migration test.
- `importer/sshconfig`: host parsing, `LocalForward` extraction, the `ssh -L` paste parser (table-driven tests).
- ✅ Acceptance: importing the owner's real plist yields exactly the 14 rows in §4.

**M2.5 — Control API, `ctl`, MCP (1 day)**
- `internal/manager` as the single mutation path; `internal/control` over socket/pipe with peer-UID check; single-instance lock; `pipewrench ctl`; `pipewrench mcp` with the tools in §6.7; audit log + history snapshots; `assistantAccess` switch.
- Tests: each tool against a headless app with the in-process SSH server; stale-`revision` conflict; `*` bind refused without `allowLanExposure`; secrets absent from every response (assert by scanning responses for the test passphrase); second instance hands off and exits.
- ✅ Acceptance: the five-step Claude scenario at the end of §6.7, run for real in Claude Code.

**M3 — Tray menu (½ day)**
- docs/UX.md §2.2 on macOS **and Windows**: glyph + name rows, captions, click behaviour, Turn All Off, the 3-state tray icon, grouped notifications, and Quit with graceful shutdown.
- ✅ Acceptance: toggle each of the 14 tunnels from the menu. Status is correct. Starting a second 5672 tunnel shows "Port 5672 is used by …" and the caption opens the "Turn off X and use this" fix.

**M4 — Main window, Settings, fix flows, first run (2–3 days)**
- docs/UX.md §2.3–2.9: grouped list + detail/editor, Save / Save & Restart, delete with Undo, Activity, every fix flow in §2.5 wired to the engine, the first-run empty state (Secure Pipes detection, `ssh -L` paste, SSH config import), the in-context launch-at-login offer, the Settings window, and the import sheet.
- ✅ Acceptance (on macOS **and** Windows):
  - A new user with no prior config creates a working tunnel by pasting an `ssh -L` command in under 30s.
  - Create, edit, duplicate and delete (then Undo) all take effect without an app restart. Editing a tunnel that's on shows **Save & Restart**.
  - Every state in UX.md §2.5 can be triggered against `task sshd` and shows its sentence + fix button.

**M5 — Resilience + packaging (½–1 day)**
- Sleep/wake reconnect, network-change reconnect, backoff. `task build:mac` produces `PipeWrench.app` (arm64 + amd64); `task build:windows` produces `PipeWrench.exe` + an installer (MSIX or Inno Setup).
- All resilience checks below run on **macOS and Windows 11**.
- ✅ Acceptance: with 3 tunnels up, close the laptop lid for more than 5 minutes and reopen. All 3 are green again within about 10s without user action. Pull Wi-Fi for 1 minute and restore it: the tunnels recover.

- ✅ Acceptance (resilience, "keep pipes open"):
  - Reboot with 3 tunnels set to start on launch and the agent empty. They come up from Keychain passphrases with no prompts, or show "Needs you" exactly once.
  - `kill -9` sshd's child on the server. The tunnel is green again within 20s, and an open `mysql` client survives its next query via the 15s hold.
  - Start a local Docker RabbitMQ on 127.0.0.1:5672, then start a `*`:5672 tunnel. It refuses and names Docker.
  - Turn the VPN off and on with VPN Postgres on. It retries within 5s of the VPN coming up.

**MVP done when:** the owner can quit Secure Pipes permanently and use PipeWrench for all 14 tunnels on macOS, local Claude can add, edit and remove tunnels in the running app (§6.7), and the owner's Windows colleagues use it daily with the same behaviour.

**M6 — Public release gate (after the MVP):** Apple Developer ID signing + notarization, Windows code signing, a README with screenshots (made from `task sshd` demo data, never real hosts), and a GitHub release. No public binaries before this.

---

## 11. Testing strategy
- **Unit:** config validation, importer mapping (table-driven over fixture variants), known_hosts rewrite, backoff calculator, bind address normalization (`*` → `0.0.0.0` + `::`, `localhost` → `127.0.0.1` + `::1`).
- **Integration:** an in-process SSH server with an echo TCP server behind it. Run with `go test -race ./...`.
- **Manual QA script** (`docs/QA.md`): the acceptance items from §10, run on macOS arm64 **and Windows 11** (a real machine or VM, same script).
- CI (GitHub Actions, macOS + Windows runners): `task check` (below), `go test -race`, and cross-compile for darwin/arm64, darwin/amd64 and windows/amd64. A failing lint or format check fails the build.

### 11.1 Lint, format, and developer experience
Root config files already exist: `.editorconfig`, `.prettierrc.json`, `.prettierignore`, `.golangci.yml`, `.gitignore`. Wire them up in M0.

| Concern | Tool | Notes |
|---|---|---|
| Go format | `gofumpt` + `goimports` (run via `golangci-lint fmt`) | Stricter than `gofmt`; no style debates |
| Go lint | `golangci-lint` v2 using `.golangci.yml` | Includes `gosec`, `errorlint`, `contextcheck`, `noctx`, which matter for a network/security app |
| Go vulns | `govulncheck ./...` | In CI and in `task check` |
| Frontend format | **Prettier** (`.prettierrc.json`; add `prettier-plugin-svelte` if Svelte is chosen) | Also formats Markdown/JSON/YAML in the repo |
| Frontend lint | **ESLint** flat config (`eslint.config.js`) with `typescript-eslint` `strictTypeChecked` (+ `eslint-plugin-svelte` if Svelte) and `eslint-config-prettier` so they never fight | `tsc --noEmit` / `svelte-check` as the typecheck |
| CSS | `stylelint` + `stylelint-config-standard` | Catches the hard-coded colours that break dark mode |
| Task runner | `Taskfile.yml` ([go-task](https://taskfile.dev)) rather than Make: it works the same on Windows | See targets below |
| Git hooks | `lefthook` (single Go binary, cross-platform) | pre-commit: format staged files + lint changed packages; pre-push: `task test` |
| Tool versions | `mise.toml` pinning Go, Node, task, golangci-lint, lefthook | `mise install` is the whole setup step on a new machine |
| Deps | Renovate (or Dependabot) weekly, grouped, auto-merge patch updates when CI is green | |

**Taskfile targets** (one command each, the same on macOS and Windows):
- `task setup`: `mise install`, `npm ci`, `lefthook install`.
- `task dev`: Wails dev mode with hot reload of the frontend **plus** a local test SSH server (below), with a dev config preloaded.
- `task fmt` / `task lint` / `task check` (`fmt --check` + lint + typecheck + govulncheck; this is exactly what CI runs).
- `task test` (`go test -race ./...` + frontend unit tests) and `task test:e2e`.
- `task build:mac` / `task build:windows` / `task build:universal`.
- `task sshd`: starts a throwaway OpenSSH server in Docker (`linuxserver/openssh-server`), with a test key, plus a `redis` and `postgres` behind it. Then you can exercise real tunnels, sleep/wake and `kill -9` scenarios without touching the owner's servers.
- `task chaos`: drops and restores that container's network on a loop (`docker network disconnect/connect`) to watch reconnect behaviour live.

**Make Claude a first-class contributor** (it's also a user, §6.7):
- `CLAUDE.md`: the build/test/lint commands, the "one writer" rule (§6.7), the "never put secrets in config/logs/MCP" rule, and "run `task check` before saying done".
- `.claude/settings.json` (committed): allowlist `task *`, `go test *`, `golangci-lint *`, `npm run *`, `pipewrench ctl *`, so routine loops don't prompt.
- `.mcp.json` (committed, project scope): registers the dev build's `pipewrench mcp`, so Claude Code working in this repo can drive the app it's building. That gives the fastest possible loop for "add a tunnel, check the tray goes green".
- A `.claude/skills/qa/` skill that runs `docs/QA.md` against `task sshd` via `pipewrench ctl` and reports pass/fail.

**Fast feedback in the app itself** (dev builds only): a hidden *Developer* tab that shows the live event stream, pooled SSH clients, and buttons to simulate wake, a network change, and a keepalive loss.

## 12. Risks and open questions
| Risk | Mitigation |
|---|---|
| Wails v3 maturity / tray quirks on macOS 27 | Spike tray + window in M0. If it's blocked, fall back as described in §5 and tell the owner. |
| `SSH_AUTH_SOCK` not present when launched at login | Fall back to key file + Keychain-stored passphrase. Agent re-checked every 30s; "Load from macOS Keychain" fix (§6.3). |
| Unsigned builds change code identity on every rebuild, so macOS Keychain asks "PipeWrench wants to access…" again after each update | Ad-hoc sign with a stable self-signed certificate from the owner's login keychain (`codesign -s "PipeWrench Dev"`) so the identity survives rebuilds. Document it in the README. |
| Two app instances fight over ports and config | The control socket/pipe is the single-instance lock (§6.7) |
| Owner's keys are RSA (old servers might only offer `ssh-rsa` SHA-1) | x/crypto/ssh supports rsa-sha2-*. If a server only offers ssh-rsa SHA-1, surface a clear error (this is unlikely on modern Ubuntu). |
| Compression unsupported in x/crypto/ssh | Not offered; none of the owner's tunnels use it. |
| The native Keychain library needs cgo | Mac builds must run on macOS (CI uses macOS runners). Windows still cross-compiles |
| Wails menu API may not support per-item images or disabled caption items on both OSes | Verify in the M0 spike. Fallback: prefix glyph characters in titles and put the caption text after an em dash |
| Port clashes between saved tunnels | Allowed by design; resolved at start time (§4). |

## 13. Post-MVP backlog
1. ~~Code signing + notarization~~ → now the **M6 public release gate**. Auto-update (Sparkle on macOS / Wails updater) remains post-MVP.
2. ~~Import from `~/.ssh/config`~~ → host autocomplete + `LocalForward` import moved into the MVP (§7.1). Honouring `ProxyJump` at connect time remains here (#3).
3. ProxyJump / bastion support (chain SSH clients).
4. Remote (`-R`) and dynamic SOCKS (`-D`) forwards.
5. ~~Shared SSH sessions~~ → done in the MVP engine (§6.2 pooling).
6. Groups/folders and search in the list; per-environment groups (dev/test/prod).
7. HTTP/SOCKS proxy for the SSH connection; "script for SSH server hostname".
8. Bonjour advertising.
9. Pageant support on Windows; 1Password / Secretive agent docs.
10. JSON export/import for syncing between machines (no secrets).
11. ~~CLI companion~~ → moved into the MVP as `pipewrench ctl` (§6.7).
12. MCP resources/notifications so Claude can subscribe to tunnel state changes rather than poll.

---

## 14. Notes for the building agent
- The UX is **docs/UX.md**. Follow it; don't redesign it. Use §3 and the private screenshots only to understand which data exists.
- Follow the owner's global rule: **never put credentials on command lines or in plain files.** That applies to how this app stores secrets too.
- App name is **PipeWrench**; bundle ID `io.github.dk253.pipewrench` (confirm with owner before any signing work).
- Do not modify anything under `~/Library/Preferences/net.edgeservices.*` or `~/Library/Application Support/Secure Pipes/`.
- When verifying on the owner's machine, the safest first test target is the localhost-bound MySQL tunnel named in `docs/private/ACCEPTANCE.md`.
- Screenshots, demos and READMEs use `task sshd` demo data only. Never real hostnames.
