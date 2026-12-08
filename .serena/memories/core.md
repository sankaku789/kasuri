# Kasuri

Implementation of the local Agent Multiplexer described by the Notion page linked in README. Use its scope as the target and README’s implementation-status section to distinguish current capability from planned behavior.

- `cmd/kasuri/main.go` — `main` — CLI entry point.
- `internal/daemon/main.go` — `serve`, `serveConn` — daemon ownership, local transport and per-client output.
- `internal/daemon/daemon.go` — `SessionActor`, `runActor` — active run lifetime; a thread can exist with no actor.
- `internal/daemon/timeline.go` — `appendLocked` — durable timeline cursor and receipt commit.
- `internal/harness/session.go` and `internal/harness/opencode.go` — harness adapters; agent loop and tool execution stay outside Go.
- `internal/daemon/mcp.go` — `mcp` — internal caller/child scope checks. Do not assume token possession isolates processes sharing a Unix user.
- `tui/main.mjs` — client-side interaction, host selection and reconnecting cache.

See `mem:tech_stack` for protocol distinctions, `mem:conventions` for ordering invariants, `mem:suggested_commands` for run entry points and `mem:task_completion` for testing boundaries.