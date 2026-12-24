# Upstream

`internal/ssmproto/internal/` contains code from AWS's Session Manager plugin, used under the Apache License 2.0
(see `LICENSE` and `NOTICE` in this directory).

- Repository: https://github.com/aws/session-manager-plugin
- Version: 1.3.0.0
- Commit: `51c5a46755fc4c41e13e7fe30e0cc94008973c24`

The public package (`session.go`, `bufconn.go`) and `ssmfake/` are PipeWrench's own code. `session.go` reimplements
the parts of upstream's `sessionmanagerplugin/session` and `session/portsession` that port forwarding needs.

## Files

| Here (`internal/…`) | Upstream (`src/…`) | Changes |
|---|---|---|
| `config/config.go` | `config/config.go` | none |
| `service/service.go` | `service/service.go` | none |
| `version/*.go` | `version/*.go` | none |
| `message/*.go` | `message/*.go` | uuid import only |
| `encryption/encrypter.go` | `encryption/encrypter.go` | `Decrypt` rejects input shorter than the nonce instead of panicking |
| `encryption/kmsservice.go` | `encryption/kmsservice.go` | `NewKMSService(log, aws.Config)` replaces `sdkutil` |
| `websocketutil/websocketutil.go` | `websocketutil/websocketutil.go` | adds `OpenConnectionContext` (`DialContext`), closes the response body, stops logging URLs, vet printf fixes |
| `communicator/websocketchannel.go` | `communicator/websocketchannel.go` | body rewritten, see below |
| `datachannel/streaming.go` | `datachannel/streaming.go` | patched, see below |
| `streamurl/streamurl.go` | stream-URL validation from `sessionmanagerplugin/session/session.go` | extra trusted hosts are a parameter instead of an environment variable |
| `log/log.go` | (replaces `cihub/seelog` via `log/`) | PipeWrench sink; redacts registered secrets; Trace dropped; Debug only when verbose |
| `uuid/uuid.go` | (replaces `twinj/uuid`) | shim over `google/uuid` with the same wire layout |

All import paths `github.com/aws/session-manager-plugin/src/…` became
`github.com/dk253/pipewrench/internal/ssmproto/internal/…`.

**Not copied:** `retry` (the resume loop is in `session.go`), `sdkutil`, `jsonutil`, `sessionmanagerplugin/session/*`
(shell, port and session layers, reimplemented), the CLI and the `main` package.

## Behaviour changes

`communicator/websocketchannel.go`:
- `isOpen` is an `atomic.Bool`; `writeLock` is a value, not a pointer; `Dialer` is overridable for tests.
- `OpenContext(ctx, log)`; the reader and pinger goroutines stop on `Close`, and `Wait()` joins them.
- The pinger uses a ticker. The reader stops on error once closed, and a panic in it becomes `OnError` instead of
  crashing the process.
- `Close` is idempotent (CAS) and does not wait. `SendMessage` checks for a nil connection under the lock.

`datachannel/streaming.go`:
- `OpenContext`; `AWSConfig aws.Config` replaces the SDK v1 session for KMS; `Shutdown()` stops the resend scheduler.
- **A send that fails stays buffered for resend** (upstream dropped it), so data written during a websocket drop
  survives a resume.
- **If an ack fails to send after the payload was delivered, the expected sequence number still advances** (upstream
  didn't, so the agent's retransmission was delivered twice and broke the stream).
- **Duplicates (sequence < expected) are acknowledged again** (upstream ignored them, so a lost ack meant the agent
  resent until timeout).
- The resend scheduler updates the element's `LastSentTime` after resending, and signals timeout without blocking.
- Locking added around the outgoing buffer, the incoming buffer and RTO calculation; sends are serialised.
- Handshake-complete and session-type signals are non-blocking.
- Raw messages, payloads and action parameters are no longer logged. Messages to stdout (customer message on
  handshake complete, channel-closed output) go to the logger or to `ChannelClosedOutput`.
- vet fixes (`Warn`→`Warnf`, `Error`→`Errorf`, verbs); gofmt.

`session.go`, compared with upstream's port session:
- Mux mode (agent > 3.0.196.0): smux client over the data channel, keepalive off for agent > 3.1.1511.0, 1024-byte
  chunks — as upstream.
- Basic mode: one connection at a time (`ErrBusy` otherwise); `DisconnectToPort` is sent when the app closes. Data for
  an already-closed connection is acknowledged and dropped. Flag messages are handled, not written to the stream.
- `TerminateSession` is sent on `Close` for mux, and for basic when agent > 2.3.722.0 — as upstream.
- Resume on websocket error: up to 5 attempts with upstream's delays, via a caller-supplied `Resume` callback; an empty
  token means the session is gone.

## Updating

Diff a fresh upstream checkout against this table's files, re-apply the import rewrite, and re-check each change above.
