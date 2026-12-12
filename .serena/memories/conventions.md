# Ordering invariants

- Append durable user receipts before waking the harness; two identical retries must not call the adapter twice. Anchor: `internal/daemon/daemon.go` — `sendLocked`.
- Nonpersistent deltas and durable items have different loss rules; a client must use persisted `seq` for catch-up, not a token or render count. Anchor: `internal/daemon/main.go` — `client.enqueue`.
- OpenCode issues the session ID. Bind the MCP token to that returned ID before the first prompt; do not trust a token alone. Anchor: `internal/daemon/mcp.go` — `Daemon.mcp`.