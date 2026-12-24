# Automatic updates

Status: built and tested (2026-12-24). Section 5 lists where the build differs
from this plan.

## 1. Why

Colleagues install PipeWrench once and never visit the download page again. Fixes
(like the "Connected before listening" bug in 1.0.1) only reach them if the app
updates itself. The owner asked for an auto-update **option**: on by default, with
a switch.

## 2. Draft

Check GitHub's "latest release" API once a day. If the version is newer,
download the installer for this OS, run it, and restart.

## 3. Brutal review

| # | Problem with the draft | Fix |
|---|---|---|
| U1 | **Unsigned builds mean nothing proves the download is ours.** HTTPS protects the transfer, not the release contents. If someone gets a GitHub session or a token, or there's a mistake in CI, every colleague's machine runs whatever is uploaded. | CI signs each update asset with an **ed25519** key kept only in a GitHub Actions secret (plus the owner's Keychain as a backup). The public key is compiled into the app. The app refuses any update without a valid signature. |
| U2 | **Replay or downgrade.** A valid signature over an *old* build could be served as "latest". | The signature covers a statement, not just the bytes: `pipewrench-update v1`, version, asset name, SHA-256. The app checks that the signed version equals the release tag and is newer than its own. |
| U3 | **Restarting drops every tunnel**, and today a restart only brings back *Turn on when PipeWrench starts* tunnels ("On means on" broken). | Before restarting, write `resume.json` (the IDs of tunnels that are on, plus a time stamp). The new process turns exactly those back on if the file is under 10 minutes old, then deletes it. |
| U4 | **Restarting at a bad moment**: mid-query, or while the user is editing a tunnel (unsaved form). | In automatic mode, restart only when the **window is closed** and **no connections are active** (no client connected through any tunnel). Checked every minute; it waits for a quiet minute. Otherwise it installs when the user quits. After 24h of waiting, show **Restart to Update** in the menu. |
| U5 | **Dev and test builds update themselves**: `task package` builds carry real versions, and trial instances run from `bin/`. | Install only when running from the installed location (`/Applications` or `~/Applications` on macOS, `%LOCALAPPDATA%\Programs\PipeWrench` on Windows). Never with version `0.0.0-dev`, a custom `PIPEWRENCH_DATA_DIR`, or `PIPEWRENCH_NO_UPDATE=1`. Elsewhere, it only reports "Update available". |
| U6 | **The macOS swap must be atomic**, and a half-written app is a brick. | Unzip to a hidden staging folder **on the same volume** as the app (`/Applications/.PipeWrench-update`). Zip-slip and symlink-escape checks. Verify the bundle has `Contents/MacOS/PipeWrench` and the expected version in `Info.plist`. Then rename old → `.PipeWrench-old`, new → `PipeWrench.app`, and delete old after the new one starts. If `/Applications` isn't writable, fall back to "Update available" with a download link. |
| U7 | **Windows: you can't overwrite a running .exe**, and a silent NSIS install doesn't relaunch. | Start a hidden PowerShell helper: wait for our process to exit, run `Setup.exe /S`, then start `PipeWrench.exe --background`. The installer is per-user (no UAC). The portable exe only gets the "Update available" notice. |
| U8 | **Single instance.** A relaunch that starts before the old process exits hands off to the old one and quits, so nothing comes back. | Relaunch from a helper that waits for our PID to exit (`/bin/sh` loop on macOS, PowerShell on Windows). |
| U9 | **GitHub API rate limit**: 60 requests/hour per IP, unauthenticated. An office behind one NAT shares it. | Check at launch (after 2 minutes) and every 6 hours with jitter, using `If-None-Match` (ETag). 304s are cheap. Failures are silent and retried next cycle. |
| U10 | **Privacy.** Update checks phone home. | The request carries only `User-Agent: PipeWrench/<version>`; there are no IDs. README says so. The switch turns checks off completely. |
| U11 | **Release ordering**: the app might see a release before its assets and signatures are uploaded. | `releases/latest` excludes drafts, and our workflow publishes only after every asset and `.sig` is uploaded. A missing `.sig` means "skip this release". |
| U12 | **Claude's `pipewrench mcp` processes** run the old binary after the swap. | They only talk to the control socket, whose API stays compatible. On macOS the old inode lives until they exit. Documented, no action. |
| U13 | **Rollback** if the new version fails to start. | v1: keep `.PipeWrench-old` until the new app has run for 60s. If the new app never starts, the old copy is still on disk (documented recovery). Automatic rollback is v2. |
| U14 | **Testing Windows install** without a Windows machine. | Unit-test the logic that also runs on Windows in CI on `windows-latest`: asset choice, signature, PowerShell helper script. The real silent install is verified on the first release that ships the updater. That's stated, not hidden. |

## 4. Decisions

1. `internal/update`:
   - `Check(ctx, current) (*Release, error)` covers the ETag, version compare and
     asset choice.
   - `Download(ctx, rel, dir) (path, error)` covers the size cap and the
     signature and statement check (U1, U2).
   - Platform `Install` / `Relaunch` (U6, U7, U8).
   - `Eligible()` (U5).
2. Signing tool `tools/signupdate` (Go, reads `UPDATE_SIGNING_KEY` from the
   environment). The release workflow writes `<asset>.sig` next to each asset.
3. Manager:
   - `WriteResume` / `ResumeOnStart` (U3).
   - `ActiveConnections()` (U4).
4. Shell: an updater loop (U4, U9). Settings **Install updates automatically**
   (on by default), **Check for Updates**, and a status line. A tray item
   **Restart to Update to X** when one is ready but waiting. A notice after
   updating: "Updated to X."
5. Config: `Settings.AutoUpdate *bool` (nil = on).
6. Tests:
   - Signature and statement (good, tampered, wrong version, wrong asset)
   - Version compare
   - Asset choice
   - Zip extraction safety
   - The macOS swap in a temp dir
   - Resume file
   - The Windows helper script text

## 5. As built (differences from the plan)

- U10: with the switch off, PipeWrench makes **no** background checks.
  **Check for Updates** in Settings checks and downloads on request, then
  offers **Restart to Update** (also in the tray).
- U4: the tray's **Restart to Update to X** appears straight away when the
  switch is off, and after 24h of waiting when it's on.
- U6: the release zip is made by `ditto`, which stores extended attributes as
  AppleDouble `._*` entries. Unzipping those as files broke the app's code
  seal, so they are skipped. The staged bundle must also pass
  `codesign --verify --deep --strict` before it can replace the app.
- U8: `open(1)` doesn't pass the environment on, so the relaunch passes
  `PIPEWRENCH_DATA_DIR`, `PIPEWRENCH_SOCKET` and the test URL with `--env`
  (test copies only; normal installs don't set them).
- Key handling: `go run ./tools/updatekey` made the key. It sits in the
  owner's Keychain (account `update-signing-key`) and the Actions secret
  `UPDATE_SIGNING_KEY`, and was never on disk or a command line.
  `-restore` re-sends the Keychain copy to GitHub. `tools/signupdate` refuses
  a key that doesn't match the public key built into the app.
- Test hook: `PIPEWRENCH_UPDATE_TEST_URL=http://127.0.0.1:PORT/…` points a
  copy at a local fake release server and lets it update from any folder,
  with short timings. Only 127.0.0.1 URLs are accepted, and signatures are
  still required.
- Tested:
  - Unit tests: signature and statement (tampered, replayed version, wrong
    asset, wrong key), version compare, asset choice, ETag, unsigned, old and
    draft releases, eligibility, zip-slip and symlink escapes, AppleDouble
    skipping, the bad-seal refusal, the swap and cleanup, the resume file
    (including stale and junk files), and the Windows helper text.
  - End to end on macOS with throwaway copies: a 9.0.0 copy updated itself
    to a signed 9.0.1 from a local fake release server.
    - Automatic mode: it waited while the window was open, then restarted at
      a quiet moment.
    - Manual mode: no checks ran by themselves; Check for Updates, then
      Restart to Update, worked.
    - In both: the code seal was valid, the tunnel that was on came back on,
      the one that was off stayed off, and the old copy was removed.
  - The published v1.1.0 macOS zip passes the same staging checks
    (version, bundle, strict codesign).
  - Not yet verified: the silent Windows install (U14). That happens on the
    first release after the one that ships the updater.
