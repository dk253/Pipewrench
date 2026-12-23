# PipeWrench

A menu bar app that keeps SSH tunnels open. Turn a tunnel on and it stays on.
It reconnects after sleep, Wi-Fi changes, VPN drops and server restarts, until
you turn it off. It runs on macOS and Windows and replaces the abandoned
Secure Pipes.

- **On means on.** Errors never switch a tunnel off. PipeWrench keeps retrying
  and tells you in plain words what it's waiting for.
- **Brings your tunnels with you.** It imports Secure Pipes (macOS), your
  `~/.ssh/config`, or a pasted `ssh -L …` command.
- **Secrets stay in the OS vault.** Passwords and passphrases live only in the
  macOS Keychain or Windows Credential Manager. They never go in config files,
  logs, or anything Claude can see.
- **Claude can manage it.** A built-in MCP server lets Claude Code or Claude
  Desktop list, add, edit, remove, start and stop tunnels, within limits you
  set.

---

## Install on macOS

Requires macOS 13 (Ventura) or later, on Apple silicon or Intel.

1. Download **`PipeWrench-macOS.zip`** from the
   [latest release](https://github.com/dk253/Pipewrench/releases/latest) and
   double-click it to unzip.
2. Drag **PipeWrench** into your **Applications** folder.
3. Open it. This build isn't notarized by Apple yet, so the first launch is
   blocked. Either:
   - Open **System Settings → Privacy & Security**, scroll down, and click
     **Open Anyway** next to the PipeWrench message; or
   - run this once in Terminal:
     ```sh
     xattr -dr com.apple.quarantine /Applications/PipeWrench.app
     ```
4. PipeWrench opens its window and puts a **pipe icon in the menu bar**. It
   doesn't stay in the Dock. Close the window and it keeps running in the menu
   bar.

**Coming from Secure Pipes?** On first launch PipeWrench imports your Secure
Pipes tunnels and trusted servers automatically. Everything comes in switched
off. Your Secure Pipes settings are only read, never changed. **Quit Secure
Pipes** before turning tunnels on, because both apps can't hold the same
ports.

## Install on Windows

Requires Windows 10 or 11 (64-bit).

1. Download **`PipeWrench-Windows-Setup.exe`** from the
   [latest release](https://github.com/dk253/Pipewrench/releases/latest) and
   run it.
   - It installs for your user only, so you don't need admin rights. It goes in
     `%LOCALAPPDATA%\Programs\PipeWrench` and adds Start menu and desktop
     shortcuts.
   - The installer isn't code-signed yet, so Windows SmartScreen may show
     "Windows protected your PC". Click **More info → Run anyway**.
   - If Microsoft Edge WebView2 is missing (rare on Windows 10/11), the
     installer fetches it.
   - Prefer no installer? Download `PipeWrench-Windows-Portable.exe` and run it
     from anywhere.
2. PipeWrench opens its window and adds an icon to the **system tray** at the
   right of the taskbar. If you don't see it, click the **^** arrow. To keep it
   visible, drag it onto the taskbar, or use **Settings → Personalization →
   Taskbar → Other system tray icons** and turn PipeWrench on.
3. In the tray, **click** the icon for the menu and **double-click** it to open
   the window.

### Signing in to servers on Windows

PipeWrench uses the same keys as the `ssh` command, so if `ssh you@server`
works in PowerShell, PipeWrench will too. In order, it tries:

1. **The Windows OpenSSH agent.** It's off by default. To turn it on, run
   PowerShell **as Administrator** once:
   ```powershell
   Get-Service ssh-agent | Set-Service -StartupType Automatic
   Start-Service ssh-agent
   ```
   Then, in a normal PowerShell, add your key:
   ```powershell
   ssh-add $env:USERPROFILE\.ssh\id_ed25519
   ```
2. **Key files** in `%USERPROFILE%\.ssh\` (`id_ed25519`, `id_ecdsa`,
   `id_rsa`), or a specific key you choose in the tunnel. If a key has a
   passphrase, PipeWrench asks for it in the window and can save it in
   Credential Manager.
3. **A password**, if you pick "Use a password" for a tunnel. PipeWrench asks
   for it in the window and can save it in Credential Manager.

PuTTY/Pageant keys (`.ppk`) aren't supported. Convert them with PuTTYgen
(**Conversions → Export OpenSSH key**) and put the result in
`%USERPROFILE%\.ssh\`.

### Bringing tunnels over on Windows

Secure Pipes was Mac-only, so on Windows add tunnels in one of three ways:
- **Paste an `ssh -L` command.** Click **New Tunnel** and paste something like
  `ssh -L 3307:localhost:3306 me@db.example.com` into the box at the top.
- **Import your SSH config.** Go to **Settings → Import from SSH config…**. It
  reads `%USERPROFILE%\.ssh\config`, including `LocalForward` lines.
- **Fill in the form.** Click **New Tunnel** and enter the server, the service
  on the server, and the local port.

Mac colleagues can share their setup too: `PipeWrench ctl get NAME --json`
prints a tunnel's settings without any secrets. Send that, and on Windows pipe
it into `ctl add` (see [Command line](#command-line)).

---

## Using PipeWrench (both platforms)

**Turning tunnels on and off**
- Click a tunnel in the menu bar (macOS) or tray menu (Windows) to turn it on
  or off.
- In the window, use the switch at the top right, or double-click the row in
  the list.

**What the status means**

| Status | What it means |
|---|---|
| ● Connected | Working. Point your app at the address shown, e.g. `localhost:3307`. |
| ◐ Reconnecting | The server or network dropped. PipeWrench keeps retrying on its own. |
| ! Needs you | It's waiting on something only you can do: a passphrase, trusting a new server, a busy port. The menu line ends in "…"; click it to fix. |
| ✕ Problem | Something must change first, e.g. the server's identity changed. |
| ○ Off | You turned it off. |

**Common fixes**
- **"First time connecting to …"**: click **Trust and Connect** if you expect
  this server.
- **"… is presenting a different identity than last time"**: the server's key
  changed. That's normal after a rebuild or migration, but it can also mean
  someone is intercepting the connection. Check with whoever runs the server,
  then click **Trust New Identity…**.
- **"Port … is in use"**: another program, often Secure Pipes or another
  tunnel, is using that local port. Quit it, or click **Use Another Port**.
- **"Can't find … — are you online?" / VPN hint**: connect your VPN.
  PipeWrench connects by itself once the server is reachable.

**Other things**
- **Open to your network:** tunnels open on *This Mac/PC only* by default. If
  one is open to everyone on your network, the window warns you and offers
  **Make Them Private**.
- **Start at login:** turn on **Settings → Start PipeWrench at login**, then
  set **Turn on when PipeWrench starts** on the tunnels you always want on.
- **Delete and undo:** deleting a tunnel shows **Undo** for a few seconds.
- **Keyboard:** ⌘N / Ctrl+N new tunnel, ⌘S / Ctrl+S save, ⌘, / Ctrl+, settings,
  Space toggles the selected tunnel.

**Where things live**

| | macOS | Windows |
|---|---|---|
| App | `/Applications/PipeWrench.app` | `%LOCALAPPDATA%\Programs\PipeWrench\PipeWrench.exe` |
| Settings and tunnels | `~/Library/Application Support/PipeWrench/` | `%APPDATA%\PipeWrench\` |
| Logs | `…/PipeWrench/logs/` (Settings → Open log folder) | same, under `%APPDATA%` |
| Secrets | Keychain, items named "PipeWrench" | Credential Manager, entries starting with "PipeWrench" |

---

## Using it with Claude

PipeWrench includes an MCP server. Once connected, you can ask Claude things
like "add a tunnel to staging's Postgres on port 5433" or "why is the Redis
tunnel down?".

**Easiest:** in PipeWrench, open **Settings → Claude → Connect Claude Code**.
Then start a new Claude Code session.

**Or by hand**, using the path to the app on your machine:

macOS:
```sh
claude mcp add --scope user pipewrench -- /Applications/PipeWrench.app/Contents/MacOS/PipeWrench mcp
```

Windows (PowerShell):
```powershell
claude mcp add --scope user pipewrench -- "$env:LOCALAPPDATA\Programs\PipeWrench\PipeWrench.exe" mcp
```

**Claude Desktop:** go to **Settings → Claude → Copy setup for Claude
Desktop**, and paste it into `claude_desktop_config.json` (Claude Desktop →
Settings → Developer → Edit Config).

What Claude can and can't do:
- It can list, add, edit, remove, start, stop and test tunnels. If PipeWrench
  isn't running, Claude starts it in the background.
- It never sees passwords or passphrases, and can't trust a changed server
  identity. Only you can, in the window.
- It can't open a tunnel to your whole network unless the request explicitly
  allows it.
- Every change is logged and marked with a ✦ in the list. Deletes can be
  undone.
- **Settings → Claude** limits it to *Manage tunnels*, *Only look*, or
  *Nothing*.

---

## Command line

The app doubles as a CLI that talks to the running app:

```sh
# macOS
PW=/Applications/PipeWrench.app/Contents/MacOS/PipeWrench
# Windows (PowerShell)
$PW = "$env:LOCALAPPDATA\Programs\PipeWrench\PipeWrench.exe"

$PW ctl list
$PW ctl on "Staging MySQL"
$PW ctl off "Staging MySQL"
$PW ctl set "Staging MySQL" localPort=3310 --restart
$PW ctl get "Staging MySQL" --json
$PW ctl test "Staging MySQL"
$PW ctl rm "Staging MySQL"   # then: $PW ctl undo
```

To add a tunnel from JSON (no secrets in it, ever):

```sh
echo '{"name":"Dev Redis","sshHost":"dev.example.com","sshUser":"me","remotePort":6379,"localPort":6380}' | $PW ctl add
```

In PowerShell:

```powershell
'{"name":"Dev Redis","sshHost":"dev.example.com","sshUser":"me","remotePort":6379,"localPort":6380}' | & $PW ctl add
```

---

## Troubleshooting

- **The menu bar / tray icon is missing.** On macOS, a crowded menu bar can
  hide it; quit an app or two, or use Bartender/Ice. On Windows, check the **^**
  overflow. Opening the app again also brings up its window.
- **"PipeWrench isn't running" from `ctl`.** Open the app first.
- **A tunnel shows Reconnecting forever.** Open it and read the sentence under
  its name; it says exactly what's failing. **Activity** shows the history, and
  **Copy Log** copies it to send to someone.
- **Uninstall.**
  - macOS: quit PipeWrench, delete the app, then optionally delete
    `~/Library/Application Support/PipeWrench`.
  - Windows: **Settings → Apps → PipeWrench → Uninstall**, then optionally
    delete `%APPDATA%\PipeWrench`.

---

## Building from source

You need Go 1.27+, Node 22+, [Task](https://taskfile.dev), and the Wails v3 CLI:

```sh
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0
export PATH="$PATH:$(go env GOPATH)/bin"   # Windows: add %USERPROFILE%\go\bin to PATH
```

| Task | What it does |
|---|---|
| `task install` | macOS: build, ad-hoc sign, install to `/Applications` |
| `task package` | Build for this OS (`bin/PipeWrench.app` or the Windows installer; the installer needs [NSIS](https://nsis.sourceforge.io)) |
| `task darwin:package:universal` | macOS universal (Apple silicon + Intel) build |
| `task dev` | Run with hot reload |
| `task test` | Go tests with the race detector |
| `task lint` | golangci-lint, TypeScript, ESLint |
| `task check` | Lint, tests, and a Windows cross-build |

To try changes without touching your real tunnels, point the app at a scratch
folder:

```sh
PIPEWRENCH_DATA_DIR=/tmp/pw-test PIPEWRENCH_SOCKET=/tmp/pw-test.sock bin/PipeWrench.app/Contents/MacOS/PipeWrench
```

**Releases.** In GitHub, go to **Actions → Release → Run workflow** and give it
a tag such as `v0.1.0`. It builds the macOS zip and the Windows installer on
real Macs and Windows machines and attaches them to a draft release. Publish
the draft when you're happy.

Design docs: [docs/PLAN.md](docs/PLAN.md), [docs/UX.md](docs/UX.md),
[PRODUCT.md](PRODUCT.md).
