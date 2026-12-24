# Contributing to PipeWrench

Thanks for helping! PipeWrench is maintained by @dk253. Contributions come in as
pull requests from forks; only the maintainer can push to `main` or create releases.

## How to contribute

1. Open an issue first for anything bigger than a small fix, so we can agree on the approach.
2. Fork the repo and create a branch.
3. Make your change. Keep it focused, and follow [docs/UX.md](docs/UX.md) for anything the user sees.
4. Run the checks locally:
   ```sh
   task check   # golangci-lint, TypeScript, ESLint, Go tests with -race, Windows cross-build
   ```
5. Open a pull request. CI runs on macOS and Windows. A maintainer review is required
   before it can be merged.

Releases are automatic: every merge to `main` gets the next patch version and a published
release. Put `#minor` or `#major` in a commit message for a bigger bump.

## Ground rules

- **No private data, ever.** Don't commit real hostnames, IP addresses, usernames, AWS
  account or instance IDs, profile names, keys, tokens, or screenshots of real setups. Use
  `example.com`, the documentation IP ranges (`192.0.2.0/24`, `198.51.100.0/24`,
  `203.0.113.0/24`) and obviously fake IDs (`i-0123456789abcdef0`). GitHub secret scanning
  and push protection are on for this repo.
- **Secrets stay in the OS vault.** Passwords, passphrases and tokens only ever go through
  `internal/secrets` (Keychain / Credential Manager). Never in config, logs, or MCP output.
- **On means on.** Errors must never turn a tunnel off.
- **macOS and Windows at the same bar.** If you can only test on one, say so in the PR.

## Licence

PipeWrench is licensed under the [Apache License 2.0](LICENSE); see [NOTICE](NOTICE) for attribution. By contributing you agree your contribution is licensed the same way.
Code under `internal/ssmproto/internal/` is vendored from AWS's session-manager-plugin
(Apache-2.0); see `internal/ssmproto/UPSTREAM.md`.
