# Protocol boundary

- Pi uses its native RPC envelope, not the daemon’s JSON-RPC envelope. Persist the native session file, not the displayed Pi session ID. Anchor: `internal/harness/session.go` — `PiAdapter.OpenSession`.
- OpenCode 2’s OpenAPI document at `/openapi.json` is a better source than 1.x examples. The v2 prompt endpoint enqueues; generation completion comes from SSE execution events. Anchor: `internal/harness/opencode.go` — `openCodeSession.read`.
- The pi-tui dependency exposes `TuiAltScreen` rather than `TUI` in the pinned npm package. Anchor: `tui/main.mjs` — `tui`.