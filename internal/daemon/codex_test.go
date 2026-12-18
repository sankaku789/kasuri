package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestCodexDaemonFixture(t *testing.T) {
	if os.Getenv("KASURI_CODEX_DAEMON_FIXTURE") != "yes" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m harness.Object) {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			os.Exit(1)
		}
	}
	logLine := func(method string, params harness.Object, raw string) {
		path := os.Getenv("KASURI_CODEX_DAEMON_LOG")
		if path == "" {
			return
		}
		token := os.Getenv("KASURI_MCP_TOKEN")
		config := harness.ObjectAt(params, "config")
		serverName := ""
		var envVars []any
		shellScrub := false
		for name, value := range harness.ObjectAt(config, "mcp_servers") {
			serverName = name
			if server, ok := value.(harness.Object); ok {
				envVars, _ = server["env_vars"].([]any)
			}
		}
		shellScrub = harness.ObjectAt(harness.ObjectAt(config, "shell_environment_policy"), "set")["KASURI_MCP_TOKEN"] == ""
		entry := harness.Object{"method": method, "has_token": token != "", "token_in_params": token != "" && strings.Contains(raw, token), "server_name": serverName, "env_vars": envVars, "shell_scrub": shellScrub}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err == nil {
			_ = json.NewEncoder(f).Encode(entry)
			_ = f.Close()
		}
	}
	scan := harness.NDJSON(os.Stdin)
	for scan.Scan() {
		raw := scan.Text()
		var m harness.Object
		if json.Unmarshal([]byte(raw), &m) != nil {
			os.Exit(2)
		}
		id, hasID := m["id"]
		method := harness.StringAt(m, "method")
		params := harness.ObjectAt(m, "params")
		switch method {
		case "initialize":
			send(harness.Object{"id": id, "result": harness.Object{"codexHome": "/tmp/fixture-codex", "platformFamily": "unix", "platformOs": "linux", "userAgent": "fixture"}})
		case "initialized":
			continue
		case "model/list":
			send(harness.Object{"id": id, "result": harness.Object{"data": []any{harness.Object{"id": "gpt-test", "model": "gpt-test", "displayName": "GPT Test", "hidden": false, "supportedReasoningEfforts": []any{harness.Object{"reasoningEffort": "low"}, harness.Object{"reasoningEffort": "high"}}}}, "nextCursor": nil}})
		case "thread/start":
			logLine(method, params, raw)
			send(harness.Object{"id": id, "result": harness.Object{"thread": harness.Object{"id": "native-daemon"}}})
		case "thread/resume":
			logLine(method, params, raw)
			if harness.StringAt(params, "threadId") != "native-daemon" {
				send(harness.Object{"id": id, "error": harness.Object{"code": -32600, "message": "no rollout found for thread id " + harness.StringAt(params, "threadId")}})
				continue
			}
			send(harness.Object{"id": id, "result": harness.Object{"thread": harness.Object{"id": "native-daemon"}}})
		case "turn/start":
			turnID := "turn-" + harness.StringAt(params, "clientUserMessageId")
			send(harness.Object{"id": id, "result": harness.Object{"turn": harness.Object{"id": turnID, "status": "inProgress", "items": []any{}}}})
			send(harness.Object{"method": "item/agentMessage/delta", "params": harness.Object{"threadId": "native-daemon", "turnId": turnID, "itemId": "m1", "delta": "hello"}})
			send(harness.Object{"method": "item/completed", "params": harness.Object{"threadId": "native-daemon", "turnId": turnID, "completedAtMs": 1, "item": harness.Object{"id": "m1", "type": "agentMessage", "text": "hello"}}})
			send(harness.Object{"method": "turn/completed", "params": harness.Object{"threadId": "native-daemon", "turn": harness.Object{"id": turnID, "status": "completed", "items": []any{}}}})
		default:
			if hasID {
				send(harness.Object{"id": id, "error": harness.Object{"code": -32601, "message": "method not found"}})
			}
		}
	}
	os.Exit(0)
}

func TestCodexDaemonLifecycle(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-codex")
	body := "#!/bin/sh\nexec \"" + strings.ReplaceAll(exe, "\"", "\\\"") + "\" '-test.run=^TestCodexDaemonFixture$'\n"
	if err = os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "fixture.log")
	t.Setenv("KASURI_CODEX_DAEMON_FIXTURE", "yes")
	t.Setenv("KASURI_CODEX_DAEMON_LOG", logPath)
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.idle = 25 * time.Millisecond
	d.mcpDir, err = writeMCPFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(d.mcpDir)
	d.adapters["codex"] = &harness.CodexAdapter{Command: script, Ledger: harness.NewProcessLedger(db)}
	defer func() { cancel(); d.workers.Wait() }()
	call := func(method string, params harness.Object) (any, error) {
		b, _ := json.Marshal(params)
		return d.dispatch(nil, method, b)
	}
	created, err := call("thread.create", harness.Object{"harness": "codex", "cwd": dir, "model": "gpt-test", "reasoning": "high"})
	if err != nil {
		t.Fatal(err)
	}
	thread := created.(store.Thread)
	if thread.Harness != "codex" || thread.Model != "gpt-test" || thread.Reasoning != "high" || thread.Permission != "default" {
		t.Fatalf("created: %+v", thread)
	}
	models, err := call("models.list", harness.Object{"thread_id": thread.ID})
	if err != nil {
		t.Fatal(err)
	}
	list := models.(harness.Object)["models"].([]harness.ModelChoice)
	if len(list) != 1 || list[0].ID != "gpt-test" || len(list[0].Reasoning) != 2 {
		t.Fatalf("models: %+v", list)
	}
	readOnly := "read_only"
	if _, err = call("thread.update", harness.Object{"thread_id": thread.ID, "permission_mode": readOnly}); err == nil {
		t.Fatal("Codex accepted read_only")
	}
	waitDormant := func(seq int64) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			current, err := d.thread(thread.ID)
			if err != nil {
				t.Fatal(err)
			}
			if current.State == "failed" {
				t.Fatalf("failed: %v", current)
			}
			if current.State == "dormant" && current.LastSeq == seq {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("did not become dormant")
	}
	if _, err = call("run.send", harness.Object{"thread_id": thread.ID, "client_msg_id": "one", "prompt": "first"}); err != nil {
		t.Fatal(err)
	}
	waitDormant(3)
	page, err := call("thread.timeline", harness.Object{"thread_id": thread.ID, "after_seq": 0})
	if err != nil {
		t.Fatal(err)
	}
	items := page.(harness.Object)["items"].([]store.Item)
	if len(items) != 3 || items[0].Kind != "user_message" || items[1].Kind != "assistant_message" || items[2].Kind != "status" {
		t.Fatalf("timeline: %+v", items)
	}
	if string(items[1].Payload) != `{"text":"hello"}` || !strings.Contains(string(items[2].Payload), `"turn_completed"`) {
		t.Fatalf("timeline payload: %s %s", items[1].Payload, items[2].Payload)
	}
	current, err := d.thread(thread.ID)
	if err != nil || current.Native != "native-daemon" {
		t.Fatalf("native not persisted: %+v %v", current, err)
	}
	if _, err = call("run.send", harness.Object{"thread_id": thread.ID, "client_msg_id": "two", "prompt": "second"}); err != nil {
		t.Fatal(err)
	}
	waitDormant(6)
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) < 2 {
		t.Fatalf("fixture log: %s", raw)
	}
	var started, resumed harness.Object
	if err = json.Unmarshal([]byte(lines[0]), &started); err != nil {
		t.Fatal(err)
	}
	for _, line := range lines[1:] {
		var entry harness.Object
		if json.Unmarshal([]byte(line), &entry) != nil {
			t.Fatal(err)
		}
		if harness.StringAt(entry, "method") == "thread/resume" {
			resumed = entry
		}
	}
	wantServer := "kasuri_" + thread.ID
	for name, entry := range map[string]harness.Object{"start": started, "resume": resumed} {
		if entry == nil || entry["has_token"] != true || entry["token_in_params"] != false || harness.StringAt(entry, "server_name") != wantServer || entry["shell_scrub"] != true {
			t.Fatalf("%s fixture entry: %#v", name, entry)
		}
		envVars, _ := entry["env_vars"].([]any)
		found := false
		for _, value := range envVars {
			if value == "KASURI_MCP_TOKEN" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s env_vars: %#v", name, entry)
		}
	}
	var processes int
	if err = db.QueryRow("SELECT count(*) FROM managed_processes").Scan(&processes); err != nil || processes != 0 {
		t.Fatalf("leaked process: %d %v", processes, err)
	}
	if _, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title,native_session_id) VALUES('lost','codex',?,'lost','missing-native')`, dir); err != nil {
		t.Fatal(err)
	}
	if _, err = call("run.send", harness.Object{"thread_id": "lost", "client_msg_id": "lost-1", "prompt": "test"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		lost, err := d.thread("lost")
		if err != nil {
			t.Fatal(err)
		}
		if lost.State == "failed" {
			if lost.Recoverable || lost.Native != "missing-native" {
				t.Fatalf("missing native: %+v", lost)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing native did not fail")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err = call("run.send", harness.Object{"thread_id": "lost", "client_msg_id": "lost-2", "prompt": "test"}); err == nil {
		t.Fatal("unrecoverable Codex resume was retried")
	}
}
