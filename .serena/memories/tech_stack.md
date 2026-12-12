# Protocol boundary

- Pi uses its native RPC envelope, not the daemon’s JSON-RPC envelope. Persist the native session file, not the displayed Pi session ID. Anchor: `internal/harness/session.go` — `PiAdapter.OpenSession`.
- ACP session/load replays history. Do not persist replay as a new turn; only the matching session/prompt response terminates a turn. Anchor: `internal/harness/acp_events.go` — `acpSession.read`.
- The pi-tui dependency exposes `TuiAltScreen` rather than `TUI` in the pinned npm package. Anchor: `tui/main.mjs` — `tui`.