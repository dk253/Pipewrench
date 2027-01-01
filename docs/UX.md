# PipeWrench UX: Critique and Redesign Brief

> Status: **APPROVED by the owner on 2026-12-23.** This is the UX source of truth; PLAN.md §3, §6.5, §6.6, the §6.7 setup UX and §7 defer to it.
> Lens: Steve Krug, *Don't Make Me Think*. Product truth: `/PRODUCT.md`. Mode: **Operate**. The tool should disappear into the task.

---

## Part 1: Critique of the plan as written

The plan says to "keep the same information architecture" as Secure Pipes. That is the root problem. Secure Pipes' IA is a 2012 preferences pane: a three-tab modal editor, 17 settings per tunnel, and a separate menu that can only toggle. Ranked by how much each issue makes the user think:

| # | Issue | Krug principle broken | Fix (Part 2) |
|---|---|---|---|
| 1 | **"On" isn't a promise.** Auto-reconnect, reconnect delay, keepalive ×2 and "reconnect on wake" are all user-facing knobs. The user has to work out how to make a pipe stay up. | Don't make me think. If everyone wants the same value, it's not a choice | Remove all five. On means on (§2.1) |
| 2 | **Tray: click-to-toggle vs. submenus for details** is impossible on macOS, since an item with a submenu can't be clicked. | Make clickable things obviously clickable, and make them behave one way | Name-first rows, one click, captions instead of submenus (§2.2) |
| 3 | **`Connect X` / `Disconnect X` labels.** The verb comes first, so 14 rows all start with "Connect", and the state is buried in grammar. Users scan for the *name*. | We scan, we don't read; put the distinguishing word first | Name first; state shown by glyph + caption |
| 4 | **The three-tab modal editor** splits one 8-field form across tabs and hides fields behind clicks. A modal also blocks the status of the thing you're editing. | Tabs are for different *places*, not chunks of one form; eliminate modals first | One inline form, plain-language sections, one "More options" disclosure (§2.4) |
| 5 | **Dead and disabled UI.** Compression is a disabled checkbox with a "not yet supported" tooltip. | Get rid of half the words, then half again; never show what doesn't work | Delete it |
| 6 | **The subtitle is jargon.** `Local bind *:5672 forwards to localhost:5672 via host:22` is accurate, but it's sentence-length and engineer-voiced. | Omit needless words | `localhost:5672 → mq.example.com` (§2.3) |
| 7 | **Errors are states without actions.** "Red = error", "show the last error on hover". The user has to diagnose the problem and then hunt for the fix. | Reservoir of goodwill: tell me what happened and *fix it for me* | Every non-green state carries one cause and one fix button (§2.5) |
| 8 | **No first-run story.** The plan assumes the owner's import. Public users open an empty Preferences window with `+ − ⚙`. | Make the obvious path obvious | A teaching empty state, Secure Pipes import detection and `ssh` paste (§2.6) |
| 9 | **Settings that the OS already owns.** Notifications on/off, launch at login buried in General, a tunnel-count toggle. | Defaults over settings; use conventions | Use OS notification settings; ask about login *in context*; drop the count toggle |
| 10 | **Pooling and server-level failures are invisible.** If one server dies, four rows go red with four copies of the same error. | Clear visual hierarchy: group what belongs together | Group by server in the window; the server header carries the shared error (§2.3) |
| 11 | **Strict host keys as a checkbox** offers a security downgrade with no explanation. | Don't ask questions users can't answer | Always trust-on-first-use; mismatch always blocks |
| 12 | **"Test connection" button** duplicates turning the tunnel on, and the status panel already reports the exact failure. | Fewer things to choose between | Drop it from the UI (MCP keeps `test_tunnel`) |
| 13 | **Toolbar tabs `Connections / General / Info`.** Two of the three are rarely visited, yet they take equal visual weight. | Trunk test: the important thing should dominate | One main window. Settings in a standard ⌘, window. About in the app menu |

---

## Part 2: Redesign

### 2.1 The one rule: on means on
A tunnel is either **on** (the user wants it) or **off**. While it's on, PipeWrench keeps it working: it reconnects with backoff and immediately on wake or network change, holds incoming connections for 15s during blips, and waits patiently when it needs the user. **Only the user turns a tunnel off.** Even a fatal error leaves the toggle on, showing the problem, so fixing the cause (freeing the port, entering the passphrase) brings it straight up.

**Removed from the UI:** auto-reconnect, reconnect delay, keepalive interval and max missed, reconnect on wake, compression, strict host keys, show tunnel count, notifications toggle. The fields stay in `config.json` and the MCP API for importer fidelity and power users, but there are no UI controls for them. Imported `autoReconnect: false` is ignored (noted in the import preview).

### 2.2 Menu bar / tray (the primary surface)
A native menu, not a custom popover: it's conventional, accessible, and behaves the same on macOS and Windows.

```
  ● CRM MySQL
      localhost:3308
  ○ Grafana
  ◐ Staging MySQL
      Reconnecting… next try in 12s
  ! VPN Postgres
      Can't reach 10.x.x.x. On the VPN?
  ✕ Dev RabbitMQ
      Port 5672 is used by Docker…
  ○ Staging RabbitMQ
  ────────────────────
  Turn All Off                       (only when ≥1 is on)
  ────────────────────
  Open PipeWrench…              ⌘O
  Settings…                     ⌘,
  Quit PipeWrench               ⌘Q
```
- **Row = colour dot + name** (🟢 open, 🟡 connecting/retrying, 🟠 needs you, 🔴 problem, ⚪ off; emoji because menu-item images don't render in the macOS status menu), sorted alphabetically and never reordered by state (preserves spatial memory).
- **Caption line** (a disabled, indented item) appears **only when the tunnel is on**. Connected rows show the address to point your client at. Problem rows show the cause. Off rows stay single-line and quiet, so live and broken tunnels stand out without reading.
- **One click does the obvious next thing:**
  - Off: turn on.
  - On (any healthy or retrying state): turn off.
  - Needs you or problem: the caption ends in `…` (the platform convention for "opens something"), and clicking **the caption** opens the fix. Clicking the name still turns it off.
- **Option-click (macOS) / Shift-click (Windows) a connected row** copies `localhost:3308`. This is a shortcut only; the window has a visible Copy button.
- **Icon:** a monochrome template icon with three readable states: *idle* (outline), *all on tunnels healthy* (filled), *something needs attention* (filled + small badge dot). No count and no animation. Retrying alone does **not** badge, so it isn't noisy during a 5-second blip; the badge appears after 60s of not connecting, or at once for needs-you or a problem.
- **Windows:** both left- and right-click open the menu, and double-click opens the window. Windows 11 hides tray icons in the overflow by default, so first run shows a one-time tip: "Drag PipeWrench next to the clock to keep it visible."

### 2.3 Main window ("PipeWrench")
One window: a **list on the left grouped by server**, and the **selected tunnel's detail on the right**. Opened from the tray, by double-clicking the tray icon on Windows, or by relaunching the app.

```
┌──────────────────────────────────────────────────────────────────────────┐
│  PipeWrench                                              [+ New Tunnel]  │
├────────────────────────────┬─────────────────────────────────────────────┤
│ staging.example.com    ●   │  Staging MySQL                     [  On ●] │
│   ● Staging MySQL     3307 │  ┌────────────────────────────────────────┐ │
│   ○ Staging MongoDB  27018 │  │ ● Connected for 2 h                    │ │
│   ○ Staging RabbitMQ  5672 │  │   localhost:3307            [Copy]     │ │
│                            │  └────────────────────────────────────────┘ │
│ crm.example.com        ●   │                                             │
│   ● CRM MySQL         3308 │  Name           [Staging MySQL           ]  │
│                            │                                             │
│ 10.x.x.x               !   │  Server         [root@staging.example.com]  │
│   ! VPN Postgres      5433 │                 Sign in automatically ▾     │
│     Can't reach — VPN?     │                                             │
│                            │  Service on     [localhost  ] : [3306 ]     │
│                            │  the server                                 │
│                            │                                             │
│                            │  Open it on     [This Mac only ▾] : [3307 ] │
│                            │                                             │
│                            │  ☐ Turn on when PipeWrench starts           │
│                            │  ▸ More options                             │
│                            │  ▸ Activity                                 │
│                            │                                             │
│                            │  Duplicate   Delete           [Save]        │
└────────────────────────────┴─────────────────────────────────────────────┘
```
- **Group header = SSH server**, showing the *shared* connection status (pooling made visible). When a server is down, the reason appears **once** on the header, and each row just shows its glyph. A server with a single tunnel still gets a header, for consistency.
- **Row:** glyph, name, local port (the number users actually type into TablePlus). A ⚠ appears on rows open to the network. No jargon subtitle.
- **Filter field** appears at the top of the list only when there are more than 8 tunnels (⌘F).
- **Status block** at the top of the detail is the single answer to "is it working, and where do I connect?" It holds the state sentence, the address with **Copy**, and the fix buttons when needed (§2.5).
- **The on/off toggle is in the detail header**, the same control everywhere. Space toggles the selected row from the list.
- **Edit in place, no modal.** **Save** appears only when the form is dirty. If the tunnel is on, the button reads **Save & Restart**, which shows the consequence without a confirmation dialog. ⌘S saves; Esc reverts.
- **Delete** happens immediately, with an **Undo** toast for 10s (backed by the config history snapshots). There's no "are you sure?". Duplicate creates "Staging MySQL copy", selected and turned off.
- **Activity** (collapsed): the last 20 human-readable events for this tunnel ("Reconnected after 4s", "Changed by Claude"), plus **Copy log** for bug reports.
- **Context menu** on a row: Turn On/Off, Copy Address, Duplicate, Delete.
- **Keyboard:** ⌘N new, ⌘D duplicate, ⌫ delete, ⌘C copy the address of the selected tunnel, ↑↓ select, Space toggle.

### 2.3a Folders (added 2027-01-01)
Folders let the user file tunnels by client or project ("Acme", "Globex"). They sit **above** the server groups: folder ▸ server ▸ tunnel, so pooled server status still shows once per server.
- **Folder row:** chevron, folder icon, name, tunnel count. Click (or Enter/Space, ←/→) collapses it; collapsed state is remembered on this computer. A collapsed folder shows the **worst** state of its on tunnels (e.g. ✕), so a problem is never hidden.
- **Create:** the folder+ button in the title bar, ⇧⌘N, or right-click empty list space → *New Folder*. The name is typed in place: Enter saves, Esc cancels. Names are unique (ignoring case), up to 60 characters.
- **Rename:** double-click the name, or right-click → *Rename*.
- **Delete:** right-click → *Delete Folder*. Immediate, with an Undo toast. **The tunnels are never deleted**; they move out of the folder ("Deleted folder “Acme”. Its 3 tunnels are still here.").
- **Move:** drag a tunnel, or a whole server header, onto a folder, or onto the unfiled area ("Drop here to take it out of the folder"). Or right-click a tunnel or server header → *Move to* ▸ folder / *No Folder* / *New Folder…*. The form has a **Folder** field once any folder exists.
- Moving is organisation only: it never restarts or turns off a tunnel.
- Unfiled tunnels appear below the folders, grouped by server as before. With no folders, the list looks exactly as it did.
- **Tray:** each folder's name is a grey heading above its tunnels, then a separator and the unfiled tunnels. There are no submenus, so every tunnel stays one click away.
- **Claude / MCP:** tunnels have a `folder` field (the name). Setting it files the tunnel, creating the folder if needed; `""` takes it out.
- The right-click menu on a tunnel row (§2.3) is: Turn On/Off, Copy Address, Move to ▸, Duplicate, Delete.

### 2.4 The tunnel form (new and edit share it)
Labels follow the data's path from the server to your machine, in plain words:

| Field | Control | Defaults and behaviour |
|---|---|---|
| **Name** | text | Auto-filled ("Staging MySQL") from the server's short name + the service preset; the user can overwrite it |
| **Server** | one text field, `user@host[:port]` | The syntax users already type after `ssh`. Autocompletes `Host` aliases from `~/.ssh/config` (fills HostName, User, Port, IdentityFile). If the alias uses `ProxyJump`, show an inline note: "Jump hosts aren't supported yet" |
| ↳ Sign in | small popover: **Automatically** (default: agent → key → password, asks only when needed) / *Use a specific key…* / *Use a password* | Passwords and passphrases are only entered when needed, in the fix flow (§2.5), and saved to the Keychain / Credential Manager |
| **Service on the server** | host + port | Host defaults to `localhost`, with the hint "as seen from the server". The port has **service presets** in a combo (MySQL 3306, Postgres 5432, MongoDB 27017, Redis 6379, RabbitMQ 5672, RabbitMQ admin 15672, HTTP 80/443) |
| **Open it on** | menu + port | **This Mac only** / **This PC only** (127.0.0.1, default) or **Everyone on my network** (shows ⚠ "Anyone on your Wi-Fi can connect to this port"). The local port defaults to the remote port; if that's taken, it suggests the next free one |
| ☐ **Turn on when PipeWrench starts** | checkbox | off |
| ▸ **More options** | disclosure | *Show in menu* (on), *Bind address (custom IP)*. Nothing else. Reconnect and keepalive are **not** here: they've been removed from the UI entirely (owner decision) |

- **Paste an ssh command:** the New Tunnel form opens with one line at the top: "Have an `ssh -L` command? Paste it here." Parsing `ssh -L 3307:localhost:3306 root@host -p 2222 -i ~/.ssh/key` fills every field. Developers already have these commands in their shell history and notes.
- **Validation is inline and calm:** show it on blur, not while typing, with no red until a field is left invalid. Port clashes with *saved* tunnels are just a note ("Also used by Dev RabbitMQ; only one can be on at a time"), not an error.
- **After the first save of a new tunnel**, the toggle sits right there, unchanged. The primary button becomes **Save & Turn On**, the expected next step.

### 2.4a AWS Session Manager tunnels (added 2026-12-24, SSM-PLAN.md)

- The form gains one row under Name: **Connect through: [SSH server | AWS Session Manager]**, a
  segmented control. SSH keeps every field above. AWS replaces *Server / Sign in* with:
  - **Target**: `i-0123…` or `tag:Name=my-runner`. Hint: "The instance to go through. With tag:Name=…
    PipeWrench finds it by name, so a replaced instance just works."
  - **AWS sign-in**: profile (autocomplete from `~/.aws/config` names; shows region and "SSO") plus a
    region field whose placeholder is the profile's region. Hint: "PipeWrench never stores AWS credentials."
  - **Service** (not "Service on the server"): no `localhost` default. Hint: "As seen from the target
    instance, e.g. a private database endpoint." Switching to AWS clears a `localhost` remote host.
- **List/tray:** SSM tunnels group under their target label with a small **AWS** tag. Each SSM tunnel
  has its own session, so the group header shows no shared status or reason.
- **States** use the same vocabulary. New fixes:
  - *Needs you: "Sign in to AWS for profile X"* → **Sign in to AWS** (browser device flow; the status
    shows the code to check) and **Copy command instead** (`aws sso login --profile X`). Recovers by
    itself within 30 s either way.
  - *Needs you: region* → **Choose a Region** (focuses the field).
  - *Needs you: MFA* → plain explanation + **Try Again** (MFA prompts are backlog).
  - *Problem: "AWS won't let you start a session on X (needs ssm:StartSession)"* → explanation + **Try Again**;
    rechecks every minute.
  - *Problem: "N running instances are named X"* → **Use an Instance ID** (focuses Target).
  - *Degraded* for an old SSM Agent: "X's SSM Agent allows only one connection at a time; update the agent."
- No new windows, no Settings additions (no plugin to locate; the protocol is built in).

### 2.5 States: one vocabulary, everywhere (tray, window, notifications, MCP)
Glyphs differ by **shape**, not only colour (for colour-blind users and monochrome contexts).

| State | Glyph | Menu caption / status sentence | Fix buttons | Notification |
|---|---|---|---|---|
| Off | ○ grey | — | — | — |
| Connecting | ◌ grey-blue | "Connecting…" | — | — |
| Connected | ● green | `localhost:3307` / "Connected for 2 h" | Copy | Only "Back online", and only if a "Lost" notification was sent |
| Reconnecting | ◐ amber | "Reconnecting… next try in 12s" + short cause | **Try Now** | "Lost connection to staging.example.com": only after 60s down, **once per outage, per server** |
| Partly working (degraded) | ◐ amber | "Connected, but MySQL isn't answering on the server (port 3306)" | **Try Again** | No |
| Needs you | ! amber | "Needs your key passphrase…", "Waiting for you to trust this server…", "Your SSH key isn't loaded…" | **Enter Passphrase** / **Review Server** / **Load from macOS Keychain** | Once, actionable |
| Problem | ✕ red | "Port 5672 is used by Docker…", "Server's identity changed…" | See below | Once |

**Fix flows** (each fixes the cause and resumes the tunnel automatically):
- **Port used by another tunnel:** **Turn Off "Dev RabbitMQ" and Use This**.
- **Port used by another app:** "Port 5672 is used by Docker (com.docker.backend)." Offers **Use Port 5673 Instead** and **Try Again**.
- **Passphrase needed:** an inline field in the status block (or a small window when it comes from the tray), with ☑ *Remember in Keychain* (checked by default). One field, one button.
- **Unknown server (first connect):** "First time connecting to staging.example.com. If you set this server up, this is expected." The fingerprint sits behind *Show fingerprint*. Buttons **Trust and Connect** / **Cancel**. Shown **once per server**, not per tunnel.
- **Server identity changed:** red, plain words: "staging.example.com is presenting a different identity than last time. This happens when a server is rebuilt, or if someone is intercepting your connection." Offers **Show Details** and **Trust New Identity…**. The latter is a confirmation styled as destructive, showing both fingerprints.
- **Key rejected:** "staging.example.com didn't accept your key for root." Offers **Choose Another Key…** and **Use a Password…**.
- **Unreachable private IP:** "Can't reach 10.x.x.x. Are you on the VPN?" It retries by itself as soon as the network changes, and the copy says so: "We'll connect as soon as it's reachable."
- **Notification storms:** server-level, grouped, and rate-limited ("3 tunnels lost connection to staging.example.com"). Clicking a notification opens the window on that tunnel.

### 2.6 First run (public users)
1. **Secure Pipes detected** (macOS, plist exists): the window opens on "Found 14 tunnels from Secure Pipes." with **Import Them** as primary and *Start fresh* as a link. This leads to the import preview (§2.8).
2. **Otherwise**, an empty state that teaches: "A tunnel makes a service on a remote server, like a database, appear on your computer." Offers **New Tunnel** (primary) and *Paste an ssh command*. If `~/.ssh/config` has `LocalForward` lines, also: "Found 3 tunnels in your SSH config — **Import**."
3. **In context, not in a wizard:** the first time a tunnel turns green, the status block shows a one-time inline offer: "Keep tunnels running after you restart? **Start PipeWrench at Login**." The Windows tray-pinning tip shows here too.
4. Dock/taskbar: on macOS, the window shows a Dock icon while open and hides it when closed. On Windows, there's a taskbar button while the window is open.

### 2.7 Settings (⌘, / standard small window, one pane, no tabs)
```
General      ☑ Start PipeWrench at login
Claude       Claude can:  (•) Manage tunnels  ( ) Only look  ( ) Nothing
             [Connect Claude Code]   Connected · last used 2 min ago
             Copy setup for Claude Desktop
Import       Import from Secure Pipes…   (macOS, only if found)
             Import from SSH config…
Updates      ☑ Install updates automatically
             [Check for Updates] → [Restart to Update]   "1.2.0 is ready."
Help         Open log folder · Report a problem
```
That's it. **About PipeWrench** (added 2027-01-01) is a small sheet opened from the tray menu (*About PipeWrench…*) and from Settings → Help. It shows the app mark, the version (with a copy button for bug reports) and the update status line. It links to the source on GitHub, *What's new in this version* (that release's notes), *Report a problem or suggest a feature* (GitHub issues) and the download page. It ends with the license line: Apache 2.0 and the AWS Session Manager credit. Links open in the browser through a fixed list; the window can't open arbitrary URLs.

- **Changes made by Claude** are visible where the user looks: the Activity line "Changed by Claude 5 min ago — **Undo**", a subtle ✦ on the row for 24h, and a grouped quiet notification. Claude never triggers trust or passphrase prompts on its own; those surface as normal needs-you states.

### 2.8 Import preview (Secure Pipes and SSH config)
One sheet, scannable, honest:
```
Import 14 tunnels from Secure Pipes
  ☑ CRM MySQL   ☑ Grafana   ☑ Staging MySQL   …   (all checked; uncheck to skip)

  ⚠ 12 are open to everyone on your network.
     [ ] Make them private (127.0.0.1)   ← recommended; leave unchecked to import as-is
  ℹ 3 tunnels share port 5672. Only one can be on at a time. That's fine.
  ℹ PipeWrench always reconnects, and checks connections faster than Secure Pipes.
  ℹ Already imported: 0. Your Secure Pipes settings won't be changed.

                                     [Cancel]  [Import 14 Tunnels]
```
- Known-hosts migration is silent, so imported servers never trigger a "first time connecting" prompt.
- Unsupported features (proxy, hostname script, Bonjour) are listed per tunnel only if they were actually enabled.
- The button label carries the count, so the user knows exactly what will happen.

### 2.8a Sharing tunnels (export and import a file)
See docs/SHARE-PLAN.md.
- **Share…** sits at the bottom of the sidebar, and **Export tunnels for a colleague…** is in Settings. The sheet groups tunnels by server: a server checkbox selects its tunnels, and only the tunnel you're viewing starts ticked. It also has **Include sign-in names** (on), and a line saying what's never included. The button says **Export N Tunnels…** and opens the Save dialog.
- **Import from a file…** is in Settings and the empty state; you can also drop a `.pipewrench` file on the window. It reuses the import preview (§2.8). Files add **Your username on these servers** (only if names are missing), one AWS profile picker per profile the importer doesn't have, and port-clash notes. **Make them private** starts ticked, because the file came from someone else.

### 2.8b Updates (added 2026-12-24, UPDATE-PLAN.md)
- **Install updates automatically** is on by default. PipeWrench restarts into an update only at a quiet moment (window closed, no connections through any tunnel), or installs it at quit. Tunnels that were on come back on, so the restart doesn't break "on means on".
- The tray shows **Restart to Update to X** when an update is ready and the switch is off, or after one has waited a day.
- After an update, one notification: "Updated to X." / "Your tunnels are back on."
- Copies that can't update themselves (portable, not in Applications) say so in Settings and offer **Open the Download Page**.

### 2.9 Copy and voice
- Verbs: **Turn On / Turn Off** (not Connect/Disconnect, Start/Stop, Enable). Nouns: **tunnel**, **server**, **service**.
- State sentences are short and in the present tense, and say what we're doing about it ("We'll keep trying"). Never blame the user.
- No raw errors in primary copy. The exact `x/crypto/ssh` error goes in Activity and Copy log.

### 2.10 Look and feel (visual authority = the OS)
- System font (SF Pro / Segoe UI Variable), system accent colour, light/dark/increased contrast, native controls wherever the webview allows. There's no custom brand world, because this is an Operate surface and familiarity is the feature.
- Colour is reserved for state glyphs and the primary button. Everything else is neutral.
- Motion: 150–200ms state cross-fades only, honouring reduced motion. No spinners in the tray; ◌ is static.
- Compact density like the old screenshots: 28px list rows and a 720×480 default window that remembers its size.

---

## Part 3: Plan changes this implies (applied to PLAN.md on 2026-12-23)
1. **§3 UI guidance:** "keep the same information architecture" becomes "Secure Pipes is a functional reference only; the UX is docs/UX.md".
2. **§6.1:** `AutoReconnect`, `ReconnectDelaySec`, `StrictHostKeys` and `Compress` are kept for import/MCP but ignored or hidden in the UI. The engine always reconnects. Drop `Settings.ReconnectOnWake`, `Notifications` and `ShowTunnelCountInMenuBar`.
3. **§6.5 / §6.6** are replaced by §2.2–2.7 above. The Test button is removed from the UI.
4. **New MVP scope:** `~/.ssh/config` host autocomplete + `LocalForward` import, and `ssh -L` paste parsing. Both are small, and both matter for public first-run. Move backlog item #2 partly into the MVP.
5. **Windows parity in the MVP** (owner confirmed 2 colleagues use it daily): tray click behaviour, toast notifications, Credential Manager, the tray-pinning tip, and M5 resilience acceptance tests run on Windows 11 too.
6. **Public distribution** makes signing/notarization (backlog #1) a **pre-release gate**, not post-MVP polish. Gatekeeper and SmartScreen warnings are the first "make me think" moment a stranger hits.
7. **§6.7 setup UX** becomes the Settings "Claude" section in §2.7.
