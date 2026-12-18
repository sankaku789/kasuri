package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func appendCommandLog(path, line string) {
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

func TestCommandPiPeer(t *testing.T) {
	if os.Getenv("KASURI_COMMAND_PI_FIXTURE") != "yes" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m harness.Object) {
		if enc.Encode(m) != nil {
			os.Exit(1)
		}
	}
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		os.Exit(2)
	}
	cwd, err := os.Getwd()
	if err != nil {
		fail("cwd: %v", err)
	}
	session := filepath.Join(cwd, "native.jsonl")
	if err := os.WriteFile(session, nil, 0600); err != nil {
		fail("session: %v", err)
	}
	logPath := os.Getenv("KASURI_COMMAND_LOG")
	scan := harness.NDJSON(os.Stdin)
	for scan.Scan() {
		raw := scan.Text()
		appendCommandLog(logPath, raw)
		var m harness.Object
		if json.Unmarshal([]byte(raw), &m) != nil {
			os.Exit(3)
		}
		id := harness.StringAt(m, "id")
		switch harness.StringAt(m, "type") {
		case "get_state":
			send(harness.Object{"id": id, "type": "response", "command": "get_state", "success": true, "data": harness.Object{"sessionFile": session}})
		case "get_commands":
			send(harness.Object{"id": id, "type": "response", "command": "get_commands", "success": true, "data": harness.Object{"commands": []any{
				harness.Object{"name": "skill:review", "source": "skill", "description": "Review"},
				harness.Object{"name": "other", "source": "prompt", "description": "Not a skill"},
			}}})
		case "compact":
			instructions := harness.StringAt(m, "customInstructions")
			switch {
			case strings.Contains(instructions, "eventfail"):
				send(harness.Object{"type": "compaction_start", "reason": "manual"})
				send(harness.Object{"type": "compaction_end", "reason": "manual", "aborted": false, "errorMessage": "event compact failed"})
			case strings.Contains(instructions, "abort"):
				send(harness.Object{"type": "compaction_start", "reason": "manual"})
				send(harness.Object{"type": "compaction_end", "reason": "manual", "aborted": true})
			case strings.Contains(instructions, "fail"):
				send(harness.Object{"id": id, "type": "response", "command": "compact", "success": false, "error": "compact failed"})
			default:
				send(harness.Object{"id": id, "type": "response", "command": "compact", "success": true, "data": harness.Object{
					"summary": "summary", "firstKeptEntryId": "entry-1", "tokensBefore": 100, "estimatedTokensAfter": 20,
				}})
			}
		case "prompt":
			send(harness.Object{"id": id, "type": "response", "command": "prompt", "success": true, "data": harness.Object{"disposition": "started"}})
			send(harness.Object{"type": "agent_end", "messages": []any{}})
		case "abort":
			send(harness.Object{"id": id, "type": "response", "command": "abort", "success": true})
		}
	}
	os.Exit(0)
}

func TestCommandCodexPeer(t *testing.T) {
	if os.Getenv("KASURI_COMMAND_CODEX_FIXTURE") != "yes" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m harness.Object) {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			os.Exit(1)
		}
	}
	fail := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, format+"\n", args...)
		os.Exit(2)
	}
	cwd, err := os.Getwd()
	if err != nil {
		fail("cwd: %v", err)
	}
	logPath := os.Getenv("KASURI_COMMAND_LOG")
	threadID := ""
	turnCounter := 0
	scan := harness.NDJSON(os.Stdin)
	for scan.Scan() {
		raw := scan.Text()
		appendCommandLog(logPath, raw)
		var m harness.Object
		if json.Unmarshal([]byte(raw), &m) != nil {
			os.Exit(3)
		}
		method := harness.StringAt(m, "method")
		id, hasID := m["id"]
		params := harness.ObjectAt(m, "params")
		switch method {
		case "initialize":
			send(harness.Object{"id": id, "result": harness.Object{"codexHome": filepath.Join(cwd, "codex-home"), "platformFamily": "unix", "platformOs": "linux", "userAgent": "fixture"}})
		case "initialized":
			continue
		case "thread/start":
			threadID = "native-command"
			send(harness.Object{"id": id, "result": harness.Object{"thread": harness.Object{"id": threadID}}})
		case "thread/resume":
			threadID = harness.StringAt(params, "threadId")
			if threadID != "native-command" {
				send(harness.Object{"id": id, "error": harness.Object{"code": -32600, "message": "no rollout found for thread id " + threadID}})
				continue
			}
			send(harness.Object{"id": id, "result": harness.Object{"thread": harness.Object{"id": threadID}}})
		case "skills/list":
			send(harness.Object{"id": id, "result": harness.Object{"data": []any{
				harness.Object{"cwd": cwd, "errors": []any{}, "skills": []any{
					harness.Object{"name": "review", "description": "Review", "enabled": true, "path": "/tmp/kasuri-skills/review/SKILL.md", "scope": "repo"},
					harness.Object{"name": "disabled", "description": "Disabled", "enabled": false, "path": "/tmp/kasuri-skills/disabled/SKILL.md", "scope": "repo"},
				}},
			}}})
		case "review/start":
			if harness.StringAt(params, "threadId") != threadID || harness.StringAt(params, "delivery") != "inline" || harness.StringAt(harness.ObjectAt(params, "target"), "type") != "uncommittedChanges" {
				fail("review/start params: %#v", params)
			}
			send(harness.Object{"id": id, "result": harness.Object{
				"reviewThreadId": threadID,
				"turn":           harness.Object{"id": "review-turn", "status": "inProgress", "items": []any{}},
			}})
			send(harness.Object{"method": "turn/started", "params": harness.Object{"threadId": threadID, "turn": harness.Object{"id": "review-turn", "status": "inProgress", "items": []any{}}}})
			send(harness.Object{"method": "item/completed", "params": harness.Object{"threadId": threadID, "turnId": "review-turn", "completedAtMs": 1, "item": harness.Object{"id": "review-msg", "type": "exitedReviewMode", "review": "review result"}}})
			send(harness.Object{"method": "turn/completed", "params": harness.Object{"threadId": threadID, "turn": harness.Object{"id": "review-turn", "status": "completed", "items": []any{}}}})
		case "turn/start":
			if harness.StringAt(params, "threadId") != threadID {
				fail("turn/start thread: %#v", params)
			}
			inputs, _ := params["input"].([]any)
			if len(inputs) == 0 {
				fail("turn/start missing input")
			}
			first, _ := inputs[0].(harness.Object)
			if harness.StringAt(first, "type") == "skill" {
				if len(inputs) != 2 || harness.StringAt(first, "name") != "review" || harness.StringAt(first, "path") != "/tmp/kasuri-skills/review/SKILL.md" {
					fail("skill input: %#v", inputs)
				}
				second, _ := inputs[1].(harness.Object)
				if harness.StringAt(second, "type") != "text" {
					fail("skill text input: %#v", inputs)
				}
			} else if len(inputs) != 1 || harness.StringAt(first, "type") != "text" {
				fail("text input: %#v", inputs)
			}
			turnCounter++
			turnID := fmt.Sprintf("turn-%d", turnCounter)
			send(harness.Object{"id": id, "result": harness.Object{"turn": harness.Object{"id": turnID, "status": "inProgress", "items": []any{}}}})
			send(harness.Object{"method": "item/completed", "params": harness.Object{"threadId": threadID, "turnId": turnID, "completedAtMs": 1, "item": harness.Object{"id": turnID + "-msg", "type": "agentMessage", "text": "done"}}})
			send(harness.Object{"method": "turn/completed", "params": harness.Object{"threadId": threadID, "turn": harness.Object{"id": turnID, "status": "completed", "items": []any{}}}})
		case "turn/interrupt":
			send(harness.Object{"id": id, "result": harness.Object{}})
		default:
			if hasID {
				send(harness.Object{"id": id, "error": harness.Object{"code": -32601, "message": "method not found"}})
			}
		}
	}
	os.Exit(0)
}

func commandFixtureScript(t *testing.T, testName string, env map[string]string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake-peer")
	body := "#!/bin/sh\nexec \"" + strings.ReplaceAll(exe, "\"", "\\\"") + "\" '-test.run=^" + testName + "$'\n"
	if err = os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	for key, value := range env {
		t.Setenv(key, value)
	}
	return script
}

func commandLogEntries(t *testing.T, path string) []harness.Object {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return []harness.Object{}
	}
	if err != nil {
		t.Fatal(err)
	}
	entries := []harness.Object{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var entry harness.Object
		if err = json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		entries = append(entries, entry)
	}
	return entries
}

func commandEntryMethods(entries []harness.Object) []string {
	methods := []string{}
	for _, entry := range entries {
		if method := harness.StringAt(entry, "method"); method != "" {
			methods = append(methods, method)
		}
		if typ := harness.StringAt(entry, "type"); typ != "" && typ != "response" {
			methods = append(methods, typ)
		}
	}
	return methods
}

func countMethod(entries []harness.Object, method string) int {
	count := 0
	for _, entry := range entries {
		if harness.StringAt(entry, "method") == method {
			count++
		}
	}
	return count
}

func lastMethod(entries []harness.Object, method string) harness.Object {
	for i := len(entries) - 1; i >= 0; i-- {
		if harness.StringAt(entries[i], "method") == method {
			return entries[i]
		}
	}
	return nil
}

func commandCall(t *testing.T, d *Daemon, method string, params harness.Object) (any, error) {
	t.Helper()
	data, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	return d.dispatch(nil, method, data)
}

func commandTimeline(t *testing.T, d *Daemon, id string) []store.Item {
	t.Helper()
	after := int64(0)
	page, err := d.timeline(id, 0, &after, 100)
	if err != nil {
		t.Fatal(err)
	}
	return page["items"].([]store.Item)
}

func commandItemPayload(t *testing.T, item store.Item) harness.Object {
	t.Helper()
	var payload harness.Object
	if err := json.Unmarshal(item.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestParseRunCommand(t *testing.T) {
	for _, tc := range []struct {
		command, input, name, args string
		wantInput                  string
		want                       harness.RunCommand
	}{
		{"review", "//review", "", "", "//review", harness.RunCommand{Kind: "review"}},
		{"//review", "", "", "", "//review", harness.RunCommand{Kind: "review"}},
		{"compact", "//compact focus", "x", "focus", "//compact focus", harness.RunCommand{Kind: "compact", Args: "focus"}},
		{"skill", "$review focus", "review", "focus", "$review focus", harness.RunCommand{Kind: "skill", Name: "review", Args: "focus"}},
		{"skill", "", "review", "focus", "$review focus", harness.RunCommand{Kind: "skill", Name: "review", Args: "focus"}},
		{"$review", "", "", "", "$review", harness.RunCommand{Kind: "skill", Name: "review"}},
	} {
		input, command, err := parseRunCommand(tc.command, tc.input, tc.name, tc.args)
		if err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		if input != tc.wantInput || *command != tc.want {
			t.Fatalf("%+v: got %q %+v", tc, input, *command)
		}
	}
	for _, bad := range [][4]string{
		{"//unknown", "", "", ""},
		{"review", "//compact", "", ""},
		{"skill", "normal text", "", ""},
		{"compact", "//compact focus", "", "other"},
	} {
		if _, _, err := parseRunCommand(bad[0], bad[1], bad[2], bad[3]); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}

func TestCodexCommands(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "codex.log")
	script := commandFixtureScript(t, "TestCommandCodexPeer", map[string]string{"KASURI_COMMAND_CODEX_FIXTURE": "yes", "KASURI_COMMAND_LOG": logPath})
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["codex"] = &harness.CodexAdapter{Command: script, Ledger: harness.NewProcessLedger(db)}
	d.idle = 15 * time.Millisecond
	defer func() { cancel(); d.workers.Wait() }()
	created, err := commandCall(t, d, "thread.create", harness.Object{"harness": "codex", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	id := created.(store.Thread).ID
	waitDormant := func(seq int64) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			thread, err := d.thread(id)
			if err != nil {
				t.Fatal(err)
			}
			if thread.State == "failed" {
				t.Fatalf("unexpected failure: %+v timeline=%+v", thread, commandTimeline(t, d, id))
			}
			if thread.State == "dormant" && thread.LastSeq > seq {
				return
			}
			time.Sleep(time.Millisecond)
		}
		thread, _ := d.thread(id)
		t.Fatalf("did not become dormant: %+v", thread)
	}
	waitFailed := func(message string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			thread, err := d.thread(id)
			if err != nil {
				t.Fatal(err)
			}
			if thread.State == "failed" {
				items := commandTimeline(t, d, id)
				last := items[len(items)-1]
				if last.Kind != "error" || !strings.Contains(harness.StringAt(commandItemPayload(t, last), "error"), message) {
					t.Fatalf("unexpected error item: %+v", last)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("did not fail with %q", message)
	}
	// Ordinary run.send never interprets command-like text.
	literal, err := commandCall(t, d, "run.send", harness.Object{"thread_id": id, "client_msg_id": "literal-1", "prompt": "//review"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(literal.(harness.Object)["seq"].(int64))
	literalSkill, err := commandCall(t, d, "run.send", harness.Object{"thread_id": id, "client_msg_id": "literal-2", "prompt": "$missing literal"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(literalSkill.(harness.Object)["seq"].(int64))
	entries := commandLogEntries(t, logPath)
	if countMethod(entries, "review/start") != 0 || countMethod(entries, "skills/list") != 0 || countMethod(entries, "turn/start") != 2 {
		t.Fatalf("literal run.send invoked commands: %v", commandEntryMethods(entries))
	}
	turn := lastMethod(entries, "turn/start")
	inputs := harness.ObjectAt(turn, "params")["input"].([]any)
	if first := inputs[0].(harness.Object); harness.StringAt(first, "text") != "$missing literal" {
		t.Fatalf("literal prompt changed: %#v", inputs)
	}
	// //review uses review/start inline for uncommitted changes.
	reviewReceipt, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "review-1", "command": "review", "input": "//review"})
	if err != nil {
		t.Fatal(err)
	}
	startSeq := reviewReceipt.(harness.Object)["seq"].(int64)
	waitDormant(startSeq)
	items := commandTimeline(t, d, id)
	var reviewStatus harness.Object
	var reviewText string
	for _, item := range items {
		if item.Run != "" && item.Run != reviewReceipt.(harness.Object)["run_id"].(string) {
			continue
		}
		payload := commandItemPayload(t, item)
		if item.Kind == "status" && payload["status"] == "turn_completed" {
			reviewStatus = payload
		}
		if item.Kind == "assistant_message" {
			reviewText = harness.StringAt(payload, "text")
		}
	}
	if reviewStatus == nil || reviewText != "review result" {
		t.Fatalf("review timeline: %+v", items)
	}
	entries = commandLogEntries(t, logPath)
	review := lastMethod(entries, "review/start")
	if review == nil || harness.StringAt(harness.ObjectAt(review, "params"), "delivery") != "inline" || harness.StringAt(harness.ObjectAt(harness.ObjectAt(review, "params"), "target"), "type") != "uncommittedChanges" {
		t.Fatalf("review/start request: %#v", review)
	}
	if countMethod(entries, "turn/start") != 2 {
		t.Fatalf("review used turn/start: %v", commandEntryMethods(entries))
	}
	if _, err := commandCall(t, d, "run.send", harness.Object{"thread_id": id, "client_msg_id": "review-1", "prompt": "//review"}); err == nil {
		t.Fatal("ordinary prompt reused command receipt")
	}
	dupe, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "review-1", "command": "review", "input": "//review"})
	if err != nil || dupe.(harness.Object)["seq"].(int64) != startSeq {
		t.Fatalf("duplicate review: %#v %v", dupe, err)
	}
	// $review resolves skills/list and sends skill + text input.
	skillReceipt, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "skill-1", "command": "skill", "input": "$review focus tests", "name": "review", "args": "focus tests"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(skillReceipt.(harness.Object)["seq"].(int64))
	skill2, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "skill-2", "command": "skill", "input": "$review", "name": "review", "args": ""})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(skill2.(harness.Object)["seq"].(int64))
	entries = commandLogEntries(t, logPath)
	if countMethod(entries, "skills/list") != 2 {
		t.Fatalf("skills/list count: %v", commandEntryMethods(entries))
	}
	skillTurn := lastMethod(entries, "turn/start")
	skillInputs := harness.ObjectAt(skillTurn, "params")["input"].([]any)
	if len(skillInputs) != 2 {
		t.Fatalf("skill inputs: %#v", skillInputs)
	}
	skill := skillInputs[0].(harness.Object)
	text := skillInputs[1].(harness.Object)
	if harness.StringAt(skill, "type") != "skill" || harness.StringAt(skill, "name") != "review" || harness.StringAt(skill, "path") != "/tmp/kasuri-skills/review/SKILL.md" || harness.StringAt(text, "text") != "$review" {
		t.Fatalf("skill invocation: %#v", skillInputs)
	}
	items = commandTimeline(t, d, id)
	foundSkillPrompt := false
	for _, item := range items {
		if item.Kind == "user_message" && harness.StringAt(commandItemPayload(t, item), "text") == "$review focus tests" {
			foundSkillPrompt = true
		}
	}
	if !foundSkillPrompt {
		t.Fatalf("original skill input missing from timeline: %+v", items)
	}
	// Unknown and disabled skills fail without calling turn/start.
	beforeTurns := countMethod(commandLogEntries(t, logPath), "turn/start")
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "missing", "command": "$missing"}); err != nil {
		t.Fatal(err)
	}
	waitFailed("not available")
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "disabled", "command": "$disabled"}); err != nil {
		t.Fatal(err)
	}
	waitFailed("disabled")
	if countMethod(commandLogEntries(t, logPath), "turn/start") != beforeTurns {
		t.Fatal("unknown or disabled skill reached turn/start")
	}
	// Unsupported command for Codex is a clear immediate error.
	beforeEntries := len(commandLogEntries(t, logPath))
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact", "command": "//compact"}); err == nil || !strings.Contains(err.Error(), "only supported on Pi") {
		t.Fatalf("compact on Codex: %v", err)
	}
	if len(commandLogEntries(t, logPath)) != beforeEntries {
		t.Fatal("unsupported command started Codex traffic")
	}
}

func TestPiCommands(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "pi.log")
	script := commandFixtureScript(t, "TestCommandPiPeer", map[string]string{"KASURI_COMMAND_PI_FIXTURE": "yes", "KASURI_COMMAND_LOG": logPath})
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["pi"] = harness.PiAdapter{Command: script, Ledger: harness.NewProcessLedger(db)}
	d.idle = 15 * time.Millisecond
	defer func() { cancel(); d.workers.Wait() }()
	created, err := commandCall(t, d, "thread.create", harness.Object{"harness": "pi", "cwd": dir})
	if err != nil {
		t.Fatal(err)
	}
	id := created.(store.Thread).ID
	waitDormant := func(seq int64) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			thread, err := d.thread(id)
			if err != nil {
				t.Fatal(err)
			}
			if thread.State == "failed" {
				t.Fatalf("unexpected failure: %+v timeline=%+v", thread, commandTimeline(t, d, id))
			}
			if thread.State == "dormant" && thread.LastSeq > seq {
				return
			}
			time.Sleep(time.Millisecond)
		}
		thread, _ := d.thread(id)
		t.Fatalf("did not become dormant: %+v", thread)
	}
	waitFailed := func(message string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			thread, err := d.thread(id)
			if err != nil {
				t.Fatal(err)
			}
			if thread.State == "failed" {
				items := commandTimeline(t, d, id)
				last := items[len(items)-1]
				if last.Kind != "error" || !strings.Contains(harness.StringAt(commandItemPayload(t, last), "error"), message) {
					t.Fatalf("unexpected error item: %+v", last)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("did not fail with %q", message)
	}
	statusFor := func(seq int64) harness.Object {
		t.Helper()
		items := commandTimeline(t, d, id)
		var runID string
		for _, item := range items {
			if item.Seq == seq {
				runID = item.Run
			}
		}
		for _, item := range items {
			if item.Run == runID && item.Kind == "status" {
				payload := commandItemPayload(t, item)
				if payload["status"] != nil {
					return payload
				}
			}
		}
		t.Fatalf("missing status for run at seq %d: %+v", seq, items)
		return nil
	}
	// Ordinary run.send keeps command-like and $100 text literal.
	literal, err := commandCall(t, d, "run.send", harness.Object{"thread_id": id, "client_msg_id": "literal", "prompt": "$review //compact $100"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(literal.(harness.Object)["seq"].(int64))
	entries := commandLogEntries(t, logPath)
	if countMethod(entries, "get_commands") != 0 || countMethod(entries, "compact") != 0 {
		t.Fatalf("literal run.send invoked commands: %v", commandEntryMethods(entries))
	}
	var literalFound bool
	for _, entry := range entries {
		if harness.StringAt(entry, "type") == "prompt" && harness.StringAt(entry, "message") == "$review //compact $100" {
			literalFound = true
		}
	}
	if !literalFound {
		t.Fatalf("literal prompt not sent unchanged: %#v", entries)
	}
	// //compact success and idempotency.
	compact, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-1", "command": "compact", "input": "//compact"})
	if err != nil {
		t.Fatal(err)
	}
	seq := compact.(harness.Object)["seq"].(int64)
	waitDormant(seq)
	status := statusFor(seq)
	if status["status"] != "turn_completed" || status["reason"] != "compact" {
		t.Fatalf("compact status: %#v", status)
	}
	result := harness.ObjectAt(status, "result")
	if harness.StringAt(result, "summary") != "summary" || result["tokensBefore"] != float64(100) {
		t.Fatalf("compact result: %#v", status)
	}
	items := commandTimeline(t, d, id)
	foundUser := false
	for _, item := range items {
		if item.Seq == seq && item.Kind == "user_message" && harness.StringAt(commandItemPayload(t, item), "text") == "//compact" {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("original compact input missing: %+v", items)
	}
	dupe, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-1", "command": "compact", "input": "//compact"})
	if err != nil || dupe.(harness.Object)["seq"].(int64) != seq {
		t.Fatalf("duplicate compact: %#v %v", dupe, err)
	}
	// Custom instructions reach Pi compact.
	custom, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-2", "command": "compact", "input": "//compact focus on code", "args": "focus on code"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(custom.(harness.Object)["seq"].(int64))
	entries = commandLogEntries(t, logPath)
	var compactEntry harness.Object
	for _, entry := range entries {
		if harness.StringAt(entry, "type") == "compact" {
			compactEntry = entry
		}
	}
	if harness.StringAt(compactEntry, "customInstructions") != "focus on code" {
		t.Fatalf("compact instructions: %#v", compactEntry)
	}
	// Response failure, compaction_end failure and abort all map to Failed/Interrupted.
	failed, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-fail", "command": "compact", "input": "//compact fail", "args": "fail"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(failed.(harness.Object)["seq"].(int64))
	status = statusFor(failed.(harness.Object)["seq"].(int64))
	if status["status"] != "turn_failed" || !strings.Contains(harness.StringAt(status, "error"), "compact failed") {
		t.Fatalf("compact response failure: %#v", status)
	}
	eventFailed, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-eventfail", "command": "compact", "input": "//compact eventfail", "args": "eventfail"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(eventFailed.(harness.Object)["seq"].(int64))
	status = statusFor(eventFailed.(harness.Object)["seq"].(int64))
	if status["status"] != "turn_failed" || !strings.Contains(harness.StringAt(status, "error"), "event compact failed") {
		t.Fatalf("compact event failure: %#v", status)
	}
	aborted, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "compact-abort", "command": "compact", "input": "//compact abort", "args": "abort"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(aborted.(harness.Object)["seq"].(int64))
	status = statusFor(aborted.(harness.Object)["seq"].(int64))
	if status["status"] != "turn_failed" || status["reason"] != "aborted" {
		t.Fatalf("compact abort: %#v", status)
	}
	// Valid Pi skill verifies get_commands, then sends /skill:name with args.
	skill, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "skill-1", "command": "skill", "input": "$review check tests", "name": "review", "args": "check tests"})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(skill.(harness.Object)["seq"].(int64))
	skill2, err := commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "skill-2", "command": "skill", "input": "$review", "name": "review", "args": ""})
	if err != nil {
		t.Fatal(err)
	}
	waitDormant(skill2.(harness.Object)["seq"].(int64))
	entries = commandLogEntries(t, logPath)
	var prompts []string
	for _, entry := range entries {
		if harness.StringAt(entry, "type") == "prompt" {
			prompts = append(prompts, harness.StringAt(entry, "message"))
		}
	}
	joined := strings.Join(prompts, "\n")
	if !strings.Contains(joined, "/skill:review check tests") || !strings.Contains(strings.Join(append(prompts, "end"), "\n"), "/skill:review\nend") {
		t.Fatalf("skill prompts: %#v", prompts)
	}
	items = commandTimeline(t, d, id)
	foundSkillUser := false
	for _, item := range items {
		if item.Kind == "user_message" && harness.StringAt(commandItemPayload(t, item), "text") == "$review check tests" {
			foundSkillUser = true
		}
	}
	if !foundSkillUser {
		t.Fatalf("original skill input missing: %+v", items)
	}
	// Unknown and non-skill commands are rejected before sending a prompt.
	promptCount := len(prompts)
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "missing", "command": "$missing"}); err != nil {
		t.Fatal(err)
	}
	waitFailed("not available")
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "other", "command": "$other"}); err != nil {
		t.Fatal(err)
	}
	waitFailed("not available")
	entries = commandLogEntries(t, logPath)
	afterPrompts := 0
	for _, entry := range entries {
		if harness.StringAt(entry, "type") == "prompt" {
			afterPrompts++
		}
	}
	if afterPrompts != promptCount {
		t.Fatalf("unknown skill reached prompt: %#v", entries)
	}
	beforeEntries := len(entries)
	if _, err = commandCall(t, d, "run.command", harness.Object{"thread_id": id, "client_msg_id": "review", "command": "//review"}); err == nil || !strings.Contains(err.Error(), "only supported on Codex") {
		t.Fatalf("review on Pi: %v", err)
	}
	if len(commandLogEntries(t, logPath)) != beforeEntries {
		t.Fatal("unsupported command started Pi traffic")
	}
}
