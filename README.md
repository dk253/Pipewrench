# PipeWrench

A menu bar app that keeps SSH and AWS Session Manager tunnels open. Turn a
tunnel on and it stays on.
It reconnects after sleep, Wi-Fi changes, VPN drops and server restarts, until
you turn it off. It runs on macOS and Windows and replaces the abandoned
Secure Pipes.

- **On means on.** Errors never switch a tunnel off. PipeWrench keeps retrying
  and tells you in plain words what it's waiting for.
- **AWS Session Manager, nothing to install.** Reach private AWS databases and
  caches through an EC2 instance with no SSH bastion and no inbound ports. There's
  no AWS CLI or session-manager-plugin to install, and you can sign in to AWS SSO
  right from the app.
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
  or off. Each one has a dot: 🟢 open, 🟡 connecting or retrying,
  🟠 needs you, 🔴 problem, ⚪ off.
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

## AWS Session Manager tunnels

Use these when the private network has no SSH server you can reach, which is common
in AWS. PipeWrench opens an [AWS Systems Manager Session Manager](https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager.html)
port-forwarding session through an EC2 instance and forwards a local port through it,
like `aws ssm start-session … AWS-StartPortForwardingSessionToRemoteHost` but kept
open. It reconnects after AWS ends an idle session, after sleep, and after network
changes.

**What you need:** an AWS sign-in on your computer (an `~/.aws/config` profile with SSO,
static keys, or a `credential_process`), and IAM permission to start sessions on the
instance (below). **You don't need the AWS CLI or the session-manager-plugin.**
PipeWrench includes the protocol.

**Adding one:**
1. Click **New Tunnel**, then choose **Connect through: AWS Session Manager**.
2. **Target:** the instance ID (`i-0123456789abcdef0`), or `tag:Name=my-runner` to find
   the running instance by its Name tag. With a tag, a replaced instance just works.
3. **AWS sign-in:** the profile from your AWS config (blank means your default
   credentials) and the region (blank means the profile's region).
4. **Service:** the host and port *as seen from the instance*, e.g. a private RDS
   endpoint and `3306`.
5. **Open it on:** the port on your computer, e.g. `47306`. Point your app at
   `localhost:47306`.

**Signing in:** if your SSO session has expired, the tunnel shows **Sign in to AWS**.
Click it, approve in your browser (check the code matches) and the tunnel connects
by itself. It writes the same token cache as `aws sso login`, so the AWS CLI is signed
in too. Prefer the terminal? Use **Copy command instead** and run
`aws sso login --profile <name>`; the tunnel notices within 30 seconds. PipeWrench
never stores AWS credentials. Profiles that need an MFA code aren't supported yet.

**Minimum IAM permissions** for each person (replace the placeholders):

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "ssm:StartSession",
      "Resource": [
        "arn:aws:ec2:<region>:<account-id>:instance/<instance-id>",
        "arn:aws:ssm:<region>::document/AWS-StartPortForwardingSessionToRemoteHost"
      ]
    },
    {
      "Effect": "Allow",
      "Action": "ssm:TerminateSession",
      "Resource": "arn:aws:ssm:*:*:session/${aws:userid}-*"
    },
    {
      "Effect": "Allow",
      "Action": "ec2:DescribeInstances",
      "Resource": "*"
    }
  ]
}
```

`ec2:DescribeInstances` is only needed for `tag:Name=…` targets. If your account's Session Manager preferences turn on KMS encryption, also allow
`kms:GenerateDataKey` on that key. The instance needs the SSM Agent running, with a
role that lets it register with Systems Manager, and its security groups must let it
reach the service. SSM Agent 3.0.196.0 or newer allows many connections at once;
older agents allow one connection at a time, and PipeWrench says so.

**Good to know:**
- **Idle sessions:** AWS ends idle sessions (20 minutes by default). PipeWrench reconnects
  straight away, so new connections work. Apps holding an old connection, like a
  database pool, reconnect as they normally would after a drop.
- **Testing:** `test_tunnel` (Claude) and `ctl test` report "couldn't confirm" for
  services that wait for the client to speak first (Redis, HTTP). That means the path
  works; it isn't an error.
- **Redis over TLS:** ElastiCache with in-transit encryption needs your client to send
  the real endpoint name (SNI / `servername`), because you connect to `localhost`.

---

## Examples

Every tunnel answers three questions: **how do I get in** (an SSH server, or AWS
Session Manager), **what service do I want** (host and port *as seen from there*),
and **where should it appear on my computer** (a local port). The names below are
placeholders; use your own.

### 1. A database on the SSH server itself

MySQL runs on `db.example.com` and only listens on that machine's localhost.

| Field | Value |
|---|---|
| Name | `Staging MySQL` |
| Server | `deploy@db.example.com` |
| Service on the server | `localhost` : `3306` |
| Open it on | `3307` |

Connect your client to `localhost:3307`. Using 3307 rather than 3306 avoids a
clash with a MySQL running on your own computer.

Same thing from the command line:

```sh
echo '{"name":"Staging MySQL","sshHost":"db.example.com","sshUser":"deploy","remoteHost":"localhost","remotePort":3306,"localPort":3307}' | $PW ctl add
```

### 2. A private database behind a bastion

The database (`10.0.2.15`, or a private RDS endpoint) can't be reached from the
internet, but the bastion `bastion.example.com` can reach it.

| Field | Value |
|---|---|
| Server | `you@bastion.example.com` |
| Service on the server | `prod-db.cluster-abc123.us-east-2.rds.amazonaws.com` : `5432` |
| Open it on | `5433` |

The service host is resolved **by the bastion**, so private DNS names and private IPs
work. Several tunnels through the same bastion share one SSH connection.

### 3. Several services through one server

Make one tunnel per service, all with the same server. They share the SSH
connection and turn on and off independently:

| Name | Service on the server | Open it on |
|---|---|---|
| `Dev Redis` | `redis.internal` : `6379` | `6380` |
| `Dev RabbitMQ` | `mq.internal` : `5672` | `5673` |
| `Dev RabbitMQ admin` | `mq.internal` : `15672` | `15673` |

Open `http://localhost:15673` in a browser for the RabbitMQ admin page.

### 4. A web dashboard

Grafana listens on port 3000 on `monitor.example.com`.

| Field | Value |
|---|---|
| Server | `you@monitor.example.com` |
| Service on the server | `localhost` : `3000` |
| Open it on | `3001` |

Open `http://localhost:3001`. If the site redirects to its real hostname, sign in
there or change its "root URL" setting; that's the site's behaviour, not the tunnel's.

### 5. Through AWS Session Manager (no SSH at all)

An EC2 instance named `ops-runner` has the SSM Agent and can reach a private
database. You sign in to AWS with the profile `dev`.

| Field | Value |
|---|---|
| Connect through | AWS Session Manager |
| Target | `tag:Name=ops-runner` (or `i-0123456789abcdef0`) |
| AWS sign-in | profile `dev`, region blank (uses the profile's) |
| Service | `app-db.cluster-abc123.us-east-2.rds.amazonaws.com` : `3306` |
| Open it on | `47306` |

```sh
echo '{"name":"Dev DB (AWS)","transport":"ssm","ssmTarget":"tag:Name=ops-runner","awsProfile":"dev","remoteHost":"app-db.cluster-abc123.us-east-2.rds.amazonaws.com","remotePort":3306,"localPort":47306}' | $PW ctl add
```

### 6. From an `ssh -L` command you already use

Click **New Tunnel** and paste the command into **Have an `ssh -L` command?**:

```sh
ssh -L 3307:localhost:3306 deploy@db.example.com
```

PipeWrench fills in the form (`-L local:host:port`). Hosts from your
`~/.ssh/config` also appear as suggestions in the Server field.

### Tips

- **Pick unusual local ports** (3307, 5433, 47306…) so tunnels don't collide with
  services on your own computer or with each other.
- **Keep one tunnel per service.** Turning one off doesn't affect the others.
- **Always on:** set **Turn on when PipeWrench starts** on the tunnels you use daily.
- **Let a colleague's computer use it:** choose **Everyone on my network** next
  to **Open it on** only when you mean to; PipeWrench warns you while it's open.
- **Not supported yet:** jump hosts (`ProxyJump` / `ProxyCommand`) and MFA codes for
  AWS profiles. PipeWrench tells you when a host from your SSH config needs one.

---

## Sharing tunnels with colleagues

Set tunnels up once and send them to your team as a file.

**To share:** click **Share…** at the bottom of the tunnel list (or **Settings →
Export tunnels for a colleague…**). Tick the tunnels to include (ticking a server
ticks all its tunnels), then **Export**. You get a `.pipewrench` file to send by
chat or email.

- **Include sign-in names** is on by default, for teams that share logins such
  as `ubuntu`. Turn it off if everyone signs in as themselves.
- **Never included:** passwords, passphrases, key files, AWS credentials, and
  personal settings such as *Turn on when PipeWrench starts*.

**To import:** drop the file onto the PipeWrench window, or use **Settings →
Import from a file…**. You see what's inside before anything changes:

- Untick anything you don't want.
- If the file has no usernames, enter yours once.
- If a tunnel uses an AWS profile you don't have, pick one of yours (or your
  default AWS sign-in).
- Tunnels that asked to be open to the network are made private unless you
  untick **Make them private**.
- Tunnels arrive **off**. Importing the same file again skips the ones you
  already have.

Works between Mac and Windows in either direction. From the command line:

```sh
$PW ctl export "Staging MySQL" "Dev Redis" -o team        # writes team.pipewrench
$PW ctl import team.pipewrench --dry-run                   # see what it would do
$PW ctl import team.pipewrench --user alex --profile team-dev=my-profile
```

`ctl import` makes tunnels private unless you add `--allow-lan`.

---

## Updates

PipeWrench updates itself from this repository's releases. **Settings →
Updates → Install updates automatically** is on by default.

- It checks two minutes after it starts and then every six hours. The check
  sends only `User-Agent: PipeWrench/<version>`; there are no IDs.
- Every update is signed in the release workflow. PipeWrench refuses a
  download unless its signature, version and file name all match, and on
  macOS it also checks Apple's code seal before replacing the app.
- It restarts into the new version only when the window is closed and
  nothing is connected through any tunnel. Otherwise it installs when you
  quit. If it has waited a day, the menu shows **Restart to Update to X**.
- **Tunnels that were on come back on** after the restart.
- Turn the switch off and PipeWrench makes no checks at all. **Check for
  Updates** in Settings still works, then **Restart to Update**.
- Self-updating needs the normal install: `/Applications` (or
  `~/Applications`) on macOS, or the Windows installer. A portable or other
  copy only tells you there's a new version. Set `PIPEWRENCH_NO_UPDATE=1` to
  switch updates off for a copy.
- Updating from 1.1 or earlier: download the latest version once by hand.
  Those versions don't have the updater.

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

**Releases are automatic.** Every push to `main` that passes CI gets the next version
tag (patch by default; `#minor` or `#major` in a commit message bumps more; `[skip release]`
skips) and a published release with the macOS zip and Windows installer. You can also
run **Actions → Release → Run workflow** by hand. See [CONTRIBUTING.md](CONTRIBUTING.md).

Design docs: [docs/PLAN.md](docs/PLAN.md), [docs/UX.md](docs/UX.md),
[docs/SSM-PLAN.md](docs/SSM-PLAN.md), [PRODUCT.md](PRODUCT.md).

## Licence

[Apache License 2.0](LICENSE). Created by Dave Kearney ([@dk253](https://github.com/dk253)); see [NOTICE](NOTICE).
