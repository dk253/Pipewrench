# PLAN.md — Brutal Review (2026-12-23)

Status key: **FIXED** means the fix is already applied in PLAN.md. **UX** means it was handed to the /impeccable pass. **OWNER** means it's your decision.

## Blockers (the plan would have shipped something broken)

1. **Real infrastructure in a repo with a GitHub remote. FIXED:** §4 and the screenshots were moved to gitignored `docs/private/`. §4 lists real hostnames, a public IP, SSH usernames (mostly `root`) and the ports where each DB and broker listens. `docs/` isn't committed yet. If `dk253/Pipewrench` is or might become public, move §4 into an ignored `docs/private/ACCEPTANCE.md` (or sanitize it) **before the first push**. That table is a recon map.

2. **"Agent first" fails at exactly the wrong moment. FIXED (§6.3).** Apple's ssh-agent is empty after reboot until `/usr/bin/ssh` or `ssh-add --apple-load-keychain` runs. Combined with "auth failure is fatal, don't retry", every launch-at-login would leave tunnels dead and silent. Now: fall through to our own Keychain passphrase, add a "Needs you" state that re-checks the agent every 30s, and never silently turn a tunnel off.

3. **`zalando/go-keyring` leaks secrets on macOS. FIXED (§5).** It shells out to `/usr/bin/security`, so the Keychain item trusts `security`, and any process running as you can read the passphrase back with no prompt. That breaks your own "no credentials in plain sight" rule. Switched to native `keybase/go-keychain` on macOS and `wincred` on Windows.

4. **Wildcard binds silently shadow local services. FIXED (§6.2).** On macOS, `SO_REUSEADDR` lets `*:5672` bind even when a local Docker RabbitMQ holds `127.0.0.1:5672`. "Port in use" never fires, and your client talks to the *wrong* broker. With prod and dev tunnels on the same ports, that's a data-safety bug, not a cosmetic one. Now: probe the loopback addresses before a wildcard bind, and name the foreign process.

5. **The Wails fallback wasn't a fallback. FIXED (§5).** `fyne.io/systray` and Wails v2 both want the macOS main thread / NSApplication. Now: go/no-go criteria for the M0 spike. The fallback is "headless Go engine + a different shell over the control API", which the Claude feature makes almost free.

6. **No single-instance lock. FIXED (§6.7, §12).** Two copies (e.g. login item plus a double-click) would fight over ports and race on `config.json`. The control socket is now the lock.

## Serious ("keep pipes open" was under-specified)

7. **Failure handling was binary (retry or die). FIXED (§6.2).** Added a classification table: transient, needs-you, failed, degraded. An off-VPN private IP is transient. An empty agent is needs-you. A host key mismatch is failed. SSH up with the remote port refused is a new *degraded* state the plan didn't model at all.
8. **Dead-link detection took 2.5 minutes. FIXED.** 30s × 5. New defaults are 15s × 3, and imports keep their values but get an offer to switch. `SendRequest` has no timeout in `x/crypto/ssh`, so the plan's "with a timeout" needed an implementation note (a goroutine + timer, plus TCP keepalive). Added.
9. **The 5-minute backoff cap looks like a hang. FIXED.** Cap is now 60s, the first retry is at 2s, and network changes trigger an immediate retry.
10. **Network-change detection was in the acceptance tests but not in the design. FIXED (§5).** Interface polling, no cgo. Sleep detection now uses wall-clock vs monotonic drift instead of a vague "2× tick".
11. **Dropping connections during reconnect. FIXED.** "Accept then close" turns every blip into a client error. Accepted conns now wait up to 15s for SSH to return.
12. **One SSH session per tunnel. FIXED (engine-level pooling).** One server with 4 tunnels and two with 2 each meant four auths, four TOFU prompts and four uncoordinated reconnects for one server. They're pooled now; the data model is unchanged for the MVP.
13. **Unsigned rebuilds re-trigger Keychain prompts. FIXED (§12).** Use a stable self-signed dev certificate.

## Moderate

14. **Estimates are fiction.** About 4–5 days for a cross-platform tray app with an embedded SSH engine, Keychain, importer, MCP and packaging. Expect 2–3 weeks including your QA on real tunnels. That doesn't change the plan, but don't judge progress against those numbers.
15. **Windows is "compiles and runs"**, but you said Mac *and* Windows. The M5 acceptance criteria have no Windows resilience test. OWNER: is Windows a real daily target for the MVP, or a smoke test?
16. **Compression is dead UI.** It's a disabled checkbox with a "not supported" tooltip, which is exactly the "make me think" anti-pattern. UX: remove it.
17. The **"Reconnect on wake" setting** should not exist; nobody wants it off. UX.
18. **Tray: "submenu shows details" conflicts with "click toggles".** On macOS, an item with a submenu can't be clicked. UX.
19. **Three-tab editor kept "for parity".** Most fields are defaults nobody changes. UX.
20. **Go "≥1.23"** is stale. FIXED: now "latest stable". Swapped `runtime.NumGoroutine` for `goleak`.
21. **Makefile won't work on Windows.** FIXED: Taskfile.

## Added in this pass (by request)

- §6.7 **Local Claude control**: MCP server + `ctl` CLI over a user-only socket/pipe, with the app as the single writer. Guardrails: no secrets, host-key trust is human-only, LAN exposure needs an explicit flag, audit log, history snapshots, kill switch. Milestone M2.5.
- §11.1 **Lint/format/DX**: golangci-lint v2, gofumpt, Prettier, ESLint, stylelint, lefthook, Taskfile, mise, a Docker sshd test bed, a chaos task, and a committed `.mcp.json` so Claude can drive the dev build.
- Root configs: `.gitignore`, `.editorconfig`, `.prettierrc.json`, `.prettierignore`, `.golangci.yml`.

## Owner decisions (2026-12-23): all recommendations accepted
- docs/UX.md approved and folded into PLAN.md.
- Reconnect and keepalive settings are **removed** from the UI (not hidden). Fast defaults (15 × 3) are applied to imported tunnels too.
- `~/.ssh/config` host autocomplete + `LocalForward` import and `ssh -L` paste are **in the MVP** (§7.1).
- Code signing is a **release gate** (M6), not a blocker for development.
- Windows is at the **same bar** as macOS for the MVP.
- Engine change for consistency: errors never turn a tunnel off; "Problem" states recover automatically when the cause clears (§6.2).
