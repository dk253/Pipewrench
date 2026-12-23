# Product

<!-- impeccable:product-schema 1 -->

## Platform

adaptive

Menu bar / system tray app with small webview windows (Wails). There's one product, and it follows each OS's conventions: the macOS menu bar with a template icon and `LSUIElement`, and the Windows notification-area tray. The shell is web-rendered, but every surface should feel native on its OS.

## Stack

Go engine + Wails v3 shell + Vite/TypeScript frontend (see docs/PLAN.md §5). Fallback shell over the control API if Wails v3 fails its spike.

## Users

- **Primary:** developers who reach databases, queues and dashboards on remote servers through SSH local port forwards, every day. They're in the middle of another task ("I need staging MySQL now") and want a tunnel to be on without thinking about it.
- **Secondary (confirmed):** the owner's colleagues, two of whom are on **Windows**, plus the public: developers installing PipeWrench fresh with no Secure Pipes history.
- **Also a user:** the developer's local Claude (Claude Code / Claude Desktop), which adds, edits, removes, starts and stops tunnels through MCP (docs/PLAN.md §6.7).

## Product Purpose

Keep SSH tunnels open. You turn a pipe on and it stays on (through sleep, Wi-Fi changes, VPN drops and server restarts) until you turn it off. When it truly can't connect, it says exactly why and what to do, in one place. Success means the user forgets the app exists until the moment it needs them.

## Positioning

- A replacement for Secure Pipes (abandoned, Intel-only) with one-click import of existing tunnels.
- Cross-platform: identical behaviour on macOS and Windows.
- Embeds SSH, so it can say *precisely* what went wrong (port in use and by whom, key needs passphrase, host key changed, remote service refused).
- An AI-manageable tunnel manager: "Claude, add a tunnel to prod Postgres" just works, with guardrails.

## Operating Context

- Glanced at from the menu bar or tray dozens of times a day. Opened briefly to toggle a tunnel or check why it's amber or red.
- Used alongside DB GUIs (TablePlus, DBeaver, Mongo Compass), terminals, browsers (RabbitMQ admin, Grafana) and Claude Code.
- Starts at login, and often runs for weeks.
- Real-world shapes: 5–20 tunnels, several per server, intentional local-port clashes between environments, keys with passphrases, some hosts reachable only on VPN.

## Capabilities and Constraints

- MVP: local forwards (`-L`) only; ssh-agent / key file / password auth; TOFU host keys; keepalive + auto-reconnect; sleep/wake and network-change recovery; Secure Pipes import (macOS only); MCP + CLI control.
- Secrets live only in the OS keychain (macOS Keychain, Windows Credential Manager). They never appear in config, logs or the MCP API.
- Host-key trust and passphrase entry are human-only actions.
- Terminology: the UI calls each forward a **tunnel**. The app name is PipeWrench, and "pipe" is fine in casual copy.
- Open: `~/.ssh/config` host import timing (MVP vs. post-MVP), signing/notarization before public distribution.

## Brand Commitments

- Name: **PipeWrench**.
- Must not copy Secure Pipes' icons or artwork.
- Owner's directive: "dead simple", following Steve Krug's *Don't Make Me Think*. Modern and native-feeling, not overdesigned.

## Evidence on Hand

- Screenshots of Secure Pipes (old IA reference only): `docs/private/screenshots/` (gitignored).
- Sanitized config fixture: `docs/fixtures/sample-connections.plist`.
- Real acceptance data: `docs/private/ACCEPTANCE.md` (gitignored; never copy into tracked files).
- No testimonials, metrics or user research exist. Don't fabricate them.

## Product Principles

1. **On means on.** A tunnel the user turned on is never silently turned off. The app retries forever on transient failures and waits patiently when it needs the user.
2. **One glance, one click.** Status is readable from the menu bar icon alone. The common action (toggle a tunnel) is a single click from the tray.
3. **Say what happened and what to do.** Every non-green state names the cause in plain words and offers the fix as a button.
4. **Defaults over settings.** If almost everyone would choose the same value, it's a default, not a checkbox.
5. **Same app on both OSes.** Windows users get the same behaviour and polish, following native conventions.

## Accessibility & Inclusion

- Status is never colour-only: shape and text accompany the colour (colour-blind users, and macOS template icons are monochrome).
- Full keyboard operation of windows. VoiceOver / Narrator labels on tray items and status.
- Respect light/dark mode, increased contrast and reduced motion settings.
