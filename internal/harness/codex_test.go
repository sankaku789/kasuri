package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kasuri/internal/store"
)

// Re-exec the test binary as a mock Codex app-server stdio peer.
func TestCodexPeer(t *testing.T) {
	if os.Getenv("KASURI_CODEX_FIXTURE") != "yes" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m Object) {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			os.Exit(1)
		}
	}
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		os.Exit(2)
	}
	sendResult := func(id any, result Object) {
		send(Object{"id": id, "result": result})
	}
	cwd, err := os.Getwd()
	if err != nil {
		fail("cwd: %v", err)
	}
	validateThreadParams := func(method string, p Object, raw string) {
		if p["cwd"] != cwd || p["approvalsReviewer"] != "user" || p["model"] != "codex-model" {
			fail("%s params: %#v", method, p)
		}
		token := os.Getenv("KASURI_MCP_TOKEN")
		if token != "secret-token" || strings.Contains(raw, token) {
			fail("%s token exposure", method)
		}
		if os.Getenv("KASURI_HOME") != cwd || os.Getenv("KASURI_MCP_SESSION_ID") != "thread-id" {
			fail("%s env: %q %q", method, os.Getenv("KASURI_HOME"), os.Getenv("KASURI_MCP_SESSION_ID"))
		}
		for _, arg := range os.Args {
			if strings.Contains(arg, token) {
				fail("token in argv")
			}
		}
		config := ObjectAt(p, "config")
		servers := ObjectAt(config, "mcp_servers")
		server := ObjectAt(servers, "kasuri_thread-id")
		if server["command"] == "" || StringAt(server, "command") == "" {
			fail("%s missing MCP command", method)
		}
		args, _ := server["args"].([]any)
		if len(args) != 1 || args[0] != "mcp-bridge" {
			fail("%s MCP args: %#v", method, server["args"])
		}
		envVars, _ := server["env_vars"].([]any)
		found := false
		for _, v := range envVars {
			if v == "KASURI_MCP_TOKEN" {
				found = true
			}
		}
		if !found {
			fail("%s MCP env_vars: %#v", method, server["env_vars"])
		}
		policy := ObjectAt(config, "shell_environment_policy")
		set := ObjectAt(policy, "set")
		if value, ok := set["KASURI_MCP_TOKEN"]; !ok || value != "" {
			fail("%s shell token scrubbing: %#v", method, set)
		}
	}
	threadID := ""
	turnID := ""
	prompt := ""
	handleTurn := func(id any, promptText string) {
		switch promptText {
		case "approve":
			turnID = "turn-approve"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"method": "item/started", "params": Object{"threadId": threadID, "turnId": turnID, "startedAtMs": 1, "item": Object{"id": "tool-1", "type": "commandExecution", "command": "echo hi", "cwd": cwd, "status": "inProgress"}}})
			send(Object{"method": "item/agentMessage/delta", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "msg-1", "delta": "hello "}})
			send(Object{"method": "item/reasoning/summaryTextDelta", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "reason-1", "summaryIndex": 0, "delta": "think"}})
			send(Object{"method": "item/agentMessage/delta", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "msg-1", "delta": "world"}})
			send(Object{"id": 42, "method": "item/commandExecution/requestApproval", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "tool-1", "command": "echo hi", "cwd": cwd, "startedAtMs": 1}})
		case "deny":
			turnID = "turn-deny"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"id": 43, "method": "item/fileChange/requestApproval", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "file-1", "startedAtMs": 1, "reason": "needs write"}})
		case "permissions":
			turnID = "turn-permissions"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"id": 46, "method": "item/permissions/requestApproval", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "perm-1", "cwd": cwd, "startedAtMs": 1, "permissions": Object{"network": Object{"enabled": true}}}})
		case "cancel":
			turnID = "turn-cancel"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"id": 45, "method": "item/commandExecution/requestApproval", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "tool-cancel", "command": "sleep 10", "cwd": cwd, "startedAtMs": 1}})
		case "unsupported":
			turnID = "turn-unsupported"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"id": 44, "method": "item/tool/requestUserInput", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "q-1", "isBlocking": true, "questions": []any{}}})
		case "fail":
			turnID = "turn-fail"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			send(Object{"method": "error", "params": Object{"threadId": threadID, "turnId": turnID, "willRetry": false, "error": Object{"message": "temporary"}}})
			send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "failed", "items": []any{}, "error": Object{"message": "model failed"}}}})
		case "exit":
			turnID = "turn-exit"
			sendResult(id, Object{"turn": Object{"id": turnID, "status": "inProgress", "items": []any{}}})
			os.Exit(0)
		default:
			fail("unexpected prompt %q", promptText)
		}
	}
	scan := NDJSON(os.Stdin)
	for scan.Scan() {
		raw := scan.Text()
		var m Object
		if json.Unmarshal([]byte(raw), &m) != nil {
			os.Exit(3)
		}
		method := StringAt(m, "method")
		id, hasID := m["id"]
		if method == "" && hasID {
			switch id {
			case float64(42):
				result := ObjectAt(m, "result")
				if result["decision"] != "accept" {
					fail("command approval response: %#v", result)
				}
				send(Object{"method": "item/completed", "params": Object{"threadId": threadID, "turnId": turnID, "completedAtMs": 2, "item": Object{"id": "tool-1", "type": "commandExecution", "command": "echo hi", "cwd": cwd, "status": "completed", "aggregatedOutput": "hi\n", "exitCode": 0}}})
				send(Object{"method": "item/completed", "params": Object{"threadId": threadID, "turnId": turnID, "completedAtMs": 3, "item": Object{"id": "msg-1", "type": "agentMessage", "text": "hello world"}}})
				send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "completed", "items": []any{}}}})
			case float64(43):
				result := ObjectAt(m, "result")
				if result["decision"] != "decline" {
					fail("file approval response: %#v", result)
				}
				send(Object{"method": "item/completed", "params": Object{"threadId": threadID, "turnId": turnID, "completedAtMs": 2, "item": Object{"id": "msg-2", "type": "agentMessage", "text": "denied"}}})
				send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "completed", "items": []any{}}}})
			case float64(44):
				if m["error"] == nil {
					fail("unsupported request was not rejected: %#v", m)
				}
				send(Object{"method": "item/agentMessage/delta", "params": Object{"threadId": threadID, "turnId": turnID, "itemId": "msg-3", "delta": "ok"}})
				send(Object{"method": "item/completed", "params": Object{"threadId": threadID, "turnId": turnID, "completedAtMs": 2, "item": Object{"id": "msg-3", "type": "agentMessage", "text": "ok"}}})
				send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "completed", "items": []any{}}}})
			case float64(45):
				if StringAt(ObjectAt(m, "result"), "decision") != "cancel" {
					fail("cancel approval response: %#v", m)
				}
			case float64(46):
				result := ObjectAt(m, "result")
				if ObjectAt(result, "permissions")["network"] == nil || result["scope"] != "turn" {
					fail("permissions approval response: %#v", result)
				}
				send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "completed", "items": []any{}}}})
			default:
				fail("unexpected response id %#v", id)
			}
			continue
		}
		switch method {
		case "initialize":
			sendResult(id, Object{"codexHome": cwd + "/codex-home", "platformFamily": "unix", "platformOs": "linux", "userAgent": "fixture"})
		case "initialized":
			continue
		case "model/list":
			p := ObjectAt(m, "params")
			switch StringAt(p, "cursor") {
			case "":
				sendResult(id, Object{"data": []any{
					Object{"id": "gpt-test", "model": "gpt-test", "displayName": "GPT Test", "hidden": false, "supportedReasoningEfforts": []any{Object{"reasoningEffort": "low"}, Object{"reasoningEffort": "high"}}},
					Object{"id": "gpt-hidden", "model": "gpt-hidden", "displayName": "Hidden", "hidden": true, "supportedReasoningEfforts": []any{}},
				}, "nextCursor": "page-2"})
			case "page-2":
				sendResult(id, Object{"data": []any{
					Object{"id": "gpt-sol", "model": "gpt-sol", "displayName": "GPT Sol", "hidden": false, "supportedReasoningEfforts": []any{Object{"reasoningEffort": "low"}}},
				}, "nextCursor": nil})
			default:
				fail("unexpected model cursor %q", StringAt(p, "cursor"))
			}
		case "thread/start":
			validateThreadParams(method, ObjectAt(m, "params"), raw)
			threadID = "native-1"
			sendResult(id, Object{"thread": Object{"id": threadID}, "model": "codex-model"})
		case "thread/resume":
			p := ObjectAt(m, "params")
			if idText := StringAt(p, "threadId"); idText != "native-1" {
				send(Object{"id": id, "error": Object{"code": -32600, "message": "no rollout found for thread id " + idText}})
				continue
			}
			validateThreadParams(method, p, raw)
			sendResult(id, Object{"thread": Object{"id": "native-1"}, "model": "codex-model"})
		case "turn/start":
			p := ObjectAt(m, "params")
			if StringAt(p, "threadId") != threadID || StringAt(p, "model") != "codex-model" || StringAt(p, "effort") != "high" {
				fail("turn/start params: %#v", p)
			}
			inputs, _ := p["input"].([]any)
			input, _ := inputs[0].(Object)
			prompt = StringAt(input, "text")
			handleTurn(id, prompt)
		case "turn/interrupt":
			p := ObjectAt(m, "params")
			if StringAt(p, "threadId") != threadID || StringAt(p, "turnId") != turnID {
				fail("turn/interrupt params: %#v", p)
			}
			sendResult(id, Object{})
			send(Object{"method": "turn/completed", "params": Object{"threadId": threadID, "turn": Object{"id": turnID, "status": "interrupted", "items": []any{}}}})
		default:
			if hasID {
				send(Object{"id": id, "error": Object{"code": -32601, "message": "method not found"}})
			}
		}
	}
	os.Exit(0)
}

func TestCodexLifecycle(t *testing.T) {
	t.Setenv("KASURI_CODEX_FIXTURE", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-codex")
	body := "#!/bin/sh\nexec \"" + strings.ReplaceAll(exe, "\"", "\\\"") + "\" '-test.run=^TestCodexPeer$'\n"
	if err = os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &CodexAdapter{Command: script, Ledger: NewProcessLedger(db)}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	models, err := a.Models(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "gpt-test" || models[0].Name != "GPT Test" || len(models[0].Reasoning) != 2 || models[0].Reasoning[1] != "high" || !models[0].SupportsReasoning || models[1].ID != "gpt-sol" {
		t.Fatalf("models: %+v", models)
	}
	thread := store.Thread{ID: "thread-id", Cwd: dir, Model: "codex-model", Reasoning: "high", Token: "secret-token", MCPDir: filepath.Join(dir, "mcp")}
	restricted := thread
	restricted.Permission = "read_only"
	if _, err = a.OpenSession(ctx, restricted); err == nil {
		t.Fatal("Codex accepted a restricted permission mode")
	}
	h, err := a.OpenSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.NativeSessionID() != "native-1" {
		t.Fatalf("native: %q", h.NativeSessionID())
	}
	next := func(kind string) Object {
		t.Helper()
		for {
			select {
			case ev, ok := <-h.Events():
				if !ok {
					t.Fatalf("session closed before %s", kind)
				}
				if ev.Kind == kind {
					return ev.Data
				}
				if ev.Kind == "turn_failed" && kind != "turn_failed" {
					t.Fatalf("unexpected failure before %s: %#v", kind, ev)
				}
			case <-ctx.Done():
				t.Fatalf("timeout waiting for %s", kind)
			}
		}
	}
	if err = h.SendTurn("run-1", "approve"); err != nil {
		t.Fatal(err)
	}
	if call := next("tool_call"); StringAt(call, "toolCallId") != "tool-1" || StringAt(call, "toolName") != "commandExecution" {
		t.Fatalf("tool call: %#v", call)
	}
	if delta := next("delta"); delta["type"] != "text_delta" || delta["delta"] != "hello " {
		t.Fatalf("delta: %#v", delta)
	}
	if delta := next("delta"); delta["type"] != "thinking_delta" || delta["delta"] != "think" {
		t.Fatalf("thinking delta: %#v", delta)
	}
	if delta := next("delta"); delta["delta"] != "world" {
		t.Fatalf("delta: %#v", delta)
	}
	interaction := next("interaction")
	if interaction["method"] != "confirm" || interaction["isSafetyCritical"] != true || StringAt(interaction, "title") != "Codex command approval" {
		t.Fatalf("interaction: %#v", interaction)
	}
	if err = h.RespondInteraction(StringAt(interaction, "id"), Object{"confirmed": true}); err != nil {
		t.Fatal(err)
	}
	result := next("tool_result")
	if result["isError"] != false || StringAt(result, "toolCallId") != "tool-1" {
		t.Fatalf("tool result: %#v", result)
	}
	if msg := next("assistant_message"); msg["text"] != "hello world" {
		t.Fatalf("assistant: %#v", msg)
	}
	if completed := next("turn_completed"); completed["reason"] != "completed" {
		t.Fatalf("completed: %#v", completed)
	}
	if err = h.SendTurn("run-2", "deny"); err != nil {
		t.Fatal(err)
	}
	interaction = next("interaction")
	if StringAt(interaction, "title") != "Codex file change approval" {
		t.Fatalf("file interaction: %#v", interaction)
	}
	if err = h.RespondInteraction(StringAt(interaction, "id"), Object{"confirmed": false}); err != nil {
		t.Fatal(err)
	}
	if msg := next("assistant_message"); msg["text"] != "denied" {
		t.Fatalf("denied assistant: %#v", msg)
	}
	next("turn_completed")
	if err = h.SendTurn("run-3", "unsupported"); err != nil {
		t.Fatal(err)
	}
	var sawMessage bool
	for {
		select {
		case ev, ok := <-h.Events():
			if !ok {
				t.Fatal("closed during unsupported request test")
			}
			switch ev.Kind {
			case "interaction":
				t.Fatalf("unsupported request surfaced as interaction: %#v", ev)
			case "assistant_message":
				sawMessage = true
			case "turn_completed":
				if !sawMessage {
					t.Fatal("missing assistant message")
				}
				goto unsupportedDone
			case "turn_failed":
				t.Fatalf("unsupported request failed turn: %#v", ev)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
unsupportedDone:
	if err = h.SendTurn("run-4", "permissions"); err != nil {
		t.Fatal(err)
	}
	interaction = next("interaction")
	if StringAt(interaction, "title") != "Codex permissions request" {
		t.Fatalf("permissions interaction: %#v", interaction)
	}
	if err = h.RespondInteraction(StringAt(interaction, "id"), Object{"confirmed": true}); err != nil {
		t.Fatal(err)
	}
	next("turn_completed")
	if err = h.SendTurn("run-5", "cancel"); err != nil {
		t.Fatal(err)
	}
	interaction = next("interaction")
	if err = h.CancelTurn("other"); err == nil {
		t.Fatal("wrong run cancelled")
	}
	if err = h.CancelTurn("run-5"); err != nil {
		t.Fatal(err)
	}
	if resolved := next("interaction_resolved"); StringAt(resolved, "id") != StringAt(interaction, "id") {
		t.Fatalf("resolved: %#v", resolved)
	}
	if failed := next("turn_failed"); failed["reason"] != "interrupted" {
		t.Fatalf("interrupted: %#v", failed)
	}
	if err = h.SendTurn("run-6", "fail"); err != nil {
		t.Fatal(err)
	}
	if failed := next("turn_failed"); failed["reason"] != "failed" || failed["error"] != "model failed" {
		t.Fatalf("failed: %#v", failed)
	}
	if err = h.SendTurn("run-7", "exit"); err != nil {
		t.Fatal(err)
	}
	select {
	case ev, ok := <-h.Events():
		if ok {
			t.Fatalf("unexpected event after exit: %#v", ev)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	h.Close()
	thread.Native = "native-1"
	resumed, err := a.OpenSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.NativeSessionID() != "native-1" {
		t.Fatalf("resume switched thread: %q", resumed.NativeSessionID())
	}
	resumed.Close()
	thread.Native = "missing-id"
	if _, err = a.OpenSession(ctx, thread); !errors.Is(err, ErrUnrecoverableResume) {
		t.Fatalf("missing resume: %v", err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM managed_processes").Scan(&n); err != nil || n != 0 {
		t.Fatalf("leaked process: %d %v", n, err)
	}
}

// This smoke test exercises the installed app-server without a model turn.
func TestCodexAppServerSmoke(t *testing.T) {
	if os.Getenv("KASURI_TEST_CODEX") != "1" {
		t.Skip("set KASURI_TEST_CODEX=1 to run the installed Codex app-server")
	}
	root := t.TempDir()
	codexHome := filepath.Join(root, ".codex")
	if err := os.MkdirAll(codexHome, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", root)
	t.Setenv("CODEX_HOME", codexHome)
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, filepath.Join(root, key))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := CodexProfile(ProcessLedger{})
	models, err := a.Models(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) == 0 {
		t.Fatal("no Codex models reported")
	}
	one, err := a.OpenSession(ctx, store.Thread{Cwd: root, Title: "Kasuri codex smoke 1"})
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := a.OpenSession(ctx, store.Thread{Cwd: root, Title: "Kasuri codex smoke 2"})
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	if one.NativeSessionID() == "" || two.NativeSessionID() == "" || one.NativeSessionID() == two.NativeSessionID() {
		t.Fatalf("sessions must be independent: %q %q", one.NativeSessionID(), two.NativeSessionID())
	}
}
