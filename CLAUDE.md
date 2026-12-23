# PipeWrench: notes for Claude

- Go backend (`internal/`), Wails v3 shell, vanilla TS frontend (`frontend/src`).
  Bindings in `frontend/bindings` are generated (`task build` regenerates; they're gitignored).
- Build: `export PATH=$PATH:$(go env GOPATH)/bin; task package` gives `bin/PipeWrench.app`.
- Test against a throwaway data dir, never the user's real one:
  `PIPEWRENCH_DATA_DIR=/tmp/pw-x PIPEWRENCH_SOCKET=/tmp/pw-x.sock bin/PipeWrench.app/Contents/MacOS/PipeWrench`
  then `PIPEWRENCH_SOCKET=/tmp/pw-x.sock bin/PipeWrench ctl list`.
- Never modify Secure Pipes data (`~/Library/Preferences/net.edgeservices.*`,
  `~/Library/Application Support/Secure Pipes/`). Import is read-only.
- Never put real hostnames, IPs or usernames in tracked files, fixtures or commits.
  Real acceptance data lives in gitignored `docs/private/`.
- Secrets only via `internal/secrets` (Keychain / Credential Manager). Never in config, logs, or MCP output.
- macOS: Wails dock helpers `dispatch_sync` to the main queue; never call them on the main thread.
- UX copy and behaviour follow `docs/UX.md` (approved). "On means on": errors never turn a tunnel off.
