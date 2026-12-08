# Entrypoints

Use README’s 起動 and 検証 sections for the build, TUI, and opt-in live OpenCode smoke commands. Keep `KASURI_HOME` separate for manual experiments because it selects both daemon socket and SQLite state (`internal/daemon/main.go` — `paths`).