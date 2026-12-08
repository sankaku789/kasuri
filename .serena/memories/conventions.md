# Ordering invariants

- Append durable user receipts before waking the harness; two identical retries must not call the adapter twice. Anchor: `internal/daemon/daemon.go` — `sendLocked`.
- Nonpersistent deltas and durable items have different loss rules; a client must use persisted `seq` for catch-up, not a token or render count. Anchor: `internal/daemon/main.go` — `client.enqueue`.
- OpenCode releases its shared process only after the last lease; putting per-thread credentials in server-wide configuration without session isolation changes the trust boundary. Anchor: `internal/harness/opencode.go` — `OpenCodeAdapter.release`.