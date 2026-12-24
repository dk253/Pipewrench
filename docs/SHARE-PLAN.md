# Sharing tunnels with colleagues: export and import

Status: built and tested (2026-12-24). Section 5 lists where the build differs
from this plan.

## 1. Why

A team usually reaches the same databases and queues. Today each colleague
rebuilds every tunnel by hand, or gets an `ssh -L` command pasted in chat. One
person should be able to pick some tunnels, save them to a file, and send it; the
colleague opens the file, checks what's in it, and gets working tunnels in one
step, on macOS or Windows.

## 2. Draft

- **Export:** Settings → *Export tunnels…* opens a sheet listing every tunnel
  with a checkbox. **Save** writes a JSON file `name.pipewrench`.
- **Import:** Settings → *Import from a file…* opens the file, then shows the
  existing import preview sheet (checkboxes, LAN warning, "make private").
- **CLI:** `ctl export` and `ctl import`.
- Same `config.Connection` JSON as `config.json`, wrapped with a format tag
  and a version number.

## 3. Brutal review

| # | Problem with the draft | Fix |
|---|---|---|
| S1 | **Personal data leaks into the file.** `Connection` carries `identityFile` (a path with the exporter's home folder and username), `startOnLaunch`, `revision`, `updatedBy`, `legacy`. None of it means anything on another machine, and the path is private. | Export writes a separate, minimal `SharedTunnel` type. It has an allow-list of fields, not a copy of `Connection` with a few fields removed. |
| S2 | **Usernames differ per person**, but many teams share logins (`ubuntu`, `ec2-user`, `root`). If you always strip names, shared-login tunnels break; if you always keep them, personal names leak and break for others. | The export sheet has **Include sign-in names** (on by default, because shared logins are common). On import, if any SSH tunnels have no name, ask once: **Your username on these servers** (defaults to the computer's username). |
| S3 | **AWS profile names are personal.** The exporter's `my-company-sso` won't exist on a colleague's machine. The tunnel then sits in "No AWS profile named…". | Keep the profile name. On import, for each profile name the colleague doesn't have, show a picker of *their* profiles ("default" included) and rewrite those tunnels. |
| S4 | **The file is untrusted input.** A malicious or broken file could be huge, hold thousands of tunnels, have control characters in names, bind `0.0.0.0`, or turn itself on at launch. | Max 1 MiB and 500 tunnels. Format tag and version are checked, and unknown fields are ignored. Every tunnel goes through `Trim` + `ApplyDefaults` + `Validate`. Names lose control characters. Imports always arrive **off** with `startOnLaunch` false. LAN binds trigger the existing warning, with **Make them private** pre-checked for files (unlike Secure Pipes, where the user's own setup is trusted). |
| S5 | **Duplicates on re-import.** A colleague who imports an updated file gets a second copy of every tunnel. | Keep the exporter's tunnel IDs. Tunnels whose ID already exists are skipped and counted ("You already have 3"). Updating an existing tunnel from a file is out of scope for v1. |
| S6 | **Local port clashes** with the colleague's own tunnels are silent until they turn one on. | The preview lists clashes: "47306 is also used by your *Old DB*. Only one can be on at a time." This is not a blocker (same rule as today). |
| S7 | **Secrets.** Someone will ask "does it include my password?" | Passwords and passphrases live only in the keychain, so they can't be exported. Say so in the export sheet: "Not included: passwords, key files, AWS sign-ins. Your colleague signs in as themselves." Test that no keychain read happens during export. |
| S8 | **Windows paths and line endings.** | JSON, UTF-8, `\n`. No paths are exported (S1), so nothing is platform-specific. Tested by round-tripping in the Windows build's unit tests. |
| S9 | **"Export everything" by accident** shares prod tunnels. | Nothing is pre-selected on export. Tunnels are grouped by server/AWS target, and each group has a "select all" checkbox, so picking a whole environment is one click but never the default. |
| S10 | **Host keys.** Every colleague gets "First time connecting to…" for each server. | Acceptable and correct (trust on first use). Sharing host keys is a v2 idea; it needs a trust story. |
| S11 | **Discoverability.** Tucking it in Settings hides it. | Also put **Export…** in the main window's ⋯ menu next to New Tunnel, and **Import from a file…** in the empty state. |
| S12 | **CLI and Claude.** | `ctl export [NAME…] [--no-users] [-o FILE]` (stdout by default) and `ctl import FILE [--private] [--user NAME] [--profile OLD=NEW] [--dry-run]`. MCP is out of scope for v1 (`add_tunnel` already covers Claude's need). |
| S13 | **File-type association** (double-click a `.pipewrench` file). | v2. It needs packaging changes on both platforms. v1 uses the Open dialog and drag-and-drop onto the window. |

## 4. Decisions

1. Format:
   ```json
   {
     "format": "pipewrench-tunnels",
     "version": 1,
     "exportedAt": "2026-12-24T10:00:00Z",
     "app": "1.0.1",
     "tunnels": [ { "id": "…", "name": "…", "transport": "ssh|ssm",
                    "sshHost": "…", "sshPort": 22, "sshUser": "…",
                    "ssmTarget": "…", "awsProfile": "…", "awsRegion": "…",
                    "remoteHost": "…", "remotePort": 3306,
                    "localBind": "127.0.0.1", "localPort": 3307 } ]
   }
   ```
   Allowed fields only (S1). An unknown `version` greater than 1 is refused with
   "This file is from a newer PipeWrench; update to import it."
2. Package `internal/share`: `Export([]Connection, Options) ([]byte, error)`,
   `Parse([]byte) (File, error)`, and `ToConnections(File, ImportOptions)`, which
   rewrites usernames and profiles and forces off/no-launch. Pure functions,
   fully unit-tested.
3. Manager: `ExportTunnels(ids, includeUsers)` and `PreviewFile(data)`, which
   returns the existing `ImportPreview` plus `missingUser bool`,
   `missingProfiles []string` and `portClashes`. Importing reuses
   `ImportTunnels` (which already skips existing IDs, de-duplicates names and
   validates).
4. UI: export sheet (S9, S7 copy), file preview (S2, S3, S4, S6), Settings
   entries, a ⋯ menu entry and drag-and-drop (S11).
5. CLI per S12. Control socket: `export` and `importPreview`/`import`
   endpoints.
6. Tests:
   - share: round trip, field allow-list (no identityFile, startOnLaunch, etc.),
     limits, version, control characters, username fill and profile mapping.
   - manager: skip existing IDs, port clashes.
   - End to end: two throwaway data dirs; export from A with `ctl`, import into B
     with `ctl`, then compare.

## 5. As built (differences from the plan)

- S9: the tunnel you're viewing starts ticked. Nothing else does, so "export
  everything" is never the default.
- S11: **Share…** is a button at the bottom of the sidebar (the window has no ⋯
  menu).
- S12: `ctl import` makes tunnels private by default, matching the app.
  `--allow-lan` keeps network binds; `--private` was dropped.
- Lookups during import use the tunnel ID only (`config.File.FindID`). Before
  this, a crafted ID that matched one of your tunnel *names* could make
  PipeWrench skip that tunnel as "already imported".
- Tested:
  - share and manager unit tests.
  - Two throwaway instances, `ctl export` then `ctl import`: dry run, user and
    profile mapping, re-import skipping, and hostile files (control characters,
    LAN bind, `startOnLaunch`, `identityFile`, bad ports, a newer version, junk).
  - A real AWS Session Manager tunnel exported from one instance, imported into
    the other, turned on, and queried (`SELECT 1`).
  - In the app: the share sheet, group select, the Save dialog, Import from a
    file, the preview, and import.
