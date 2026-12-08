# Pi UI attribution

The `dark.json` and `light.json` theme palettes are from `@earendil-works/pi-coding-agent` 1.7.0 (`packages/coding-agent/src/modes/interactive/theme/` in [Pi](https://github.com/earendil-works/pi)). `messages.mjs` adapts the interactive `user-message`, `assistant-message`, and `tool-execution` display components for Kasuri timeline records. See [LICENSE](LICENSE).

Kasuri retains its own RPC transport, host and thread selection, approval UI, and harness lifecycle. The port omits Pi extension callbacks and shell-integration escapes; remote transcript rendering strips OSC links.
