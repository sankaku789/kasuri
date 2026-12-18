package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/store"
)

// Re-exec the test binary as an ACP peer. Exercise actual framing and process ownership.
func TestACPPeer(t *testing.T) {
	if os.Getenv("KASURI_ACP_FIXTURE") != "yes" {
		return
	}
	enc := json.NewEncoder(os.Stdout)
	send := func(m Object) {
		m["jsonrpc"] = "2.0"
		if enc.Encode(m) != nil {
			os.Exit(1)
		}
	}
	update := func(session, text string) {
		send(Object{"method": "session/update", "params": Object{"sessionId": session, "update": Object{"sessionUpdate": "agent_message_chunk", "content": Object{"type": "text", "text": text}}}})
	}
	options := []Object{{"category": "model", "id": "model-id", "options": []Object{{"value": "demo", "name": "Demo"}}}, {"category": "thought_level", "id": "effort"}}
	var prompt any
	var model, effort string
	scan := NDJSON(os.Stdin)
	for scan.Scan() {
		var m Object
		if json.Unmarshal(scan.Bytes(), &m) != nil || m["jsonrpc"] != "2.0" {
			os.Exit(2)
		}
		id, p := m["id"], ObjectAt(m, "params")
		result := Object{}
		switch m["method"] {
		case "initialize":
			result = Object{"protocolVersion": 1, "agentCapabilities": Object{"loadSession": true}}
		case "session/new", "session/load":
			cwd, _ := os.Getwd()
			if p["cwd"] != cwd || p["mcpServers"] == nil {
				os.Exit(3)
			}
			if m["method"] == "session/new" {
				result["sessionId"] = "native"
			} else {
				if p["sessionId"] != "native" {
					send(Object{"id": id, "error": Object{"code": -32602, "message": "session not found"}})
					continue
				}
				for range 50 {
					update("native", "replay")
				}
			}
			result["configOptions"] = options
		case "session/set_config_option":
			switch p["configId"] {
			case "model-id":
				model = StringAt(p, "value")
			case "effort":
				effort = StringAt(p, "value")
			}
			result["configOptions"] = options
		case "session/prompt":
			prompt = id
			if p["sessionId"] != "native" || model != "demo" || effort != "high" {
				os.Exit(4)
			}
			text := p["prompt"].([]any)[0].(Object)["text"]
			if text == "exit" {
				os.Exit(5)
			}
			update("other", "foreign")
			update("native", "hello ")
			send(Object{"id": 42, "method": "session/request_permission", "params": Object{"sessionId": "native", "toolCall": Object{"title": "Read"}, "options": []Object{{"kind": "allow_always", "optionId": "forever"}, {"kind": "allow_once", "optionId": "once"}, {"kind": "reject_once", "optionId": "deny"}}}})
			continue
		case "session/cancel":
			if id != nil || p["sessionId"] != "native" {
				os.Exit(6)
			}
			send(Object{"id": prompt, "result": Object{"stopReason": "cancelled"}})
			continue
		case nil:
			if id != float64(42) {
				os.Exit(7)
			}
			outcome := ObjectAt(ObjectAt(m, "result"), "outcome")
			if outcome["outcome"] == "cancelled" {
				continue
			}
			update("native", StringAt(outcome, "optionId"))
			id = prompt
			result["stopReason"] = "end_turn"
		default:
			os.Exit(8)
		}
		send(Object{"id": id, "result": result})
	}
	os.Exit(0)
}

func TestACPLifecycle(t *testing.T) {
	t.Setenv("KASURI_ACP_FIXTURE", "yes")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a := &ACPAdapter{Name: "fixture", Command: exe, Args: []string{"-test.run=^TestACPPeer$"}, Ledger: NewProcessLedger(db)}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	thread := store.Thread{ID: "test", Cwd: dir, Model: "demo", Reasoning: "high"}
	if choices, err := a.Models(ctx, dir); err != nil || len(choices) != 1 || choices[0].ID != "demo" {
		t.Fatalf("models: %v %v", choices, err)
	}
	h, err := a.OpenSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	thread.Native = h.NativeSessionID()
	h.Close()
	h.Close()
	h, err = a.OpenSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	next := func(kind string) Object {
		t.Helper()
		select {
		case ev := <-h.Events():
			if ev.Kind != kind {
				t.Fatalf("want %s, got %#v", kind, ev)
			}
			return ev.Data
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	for _, choice := range []string{"once", "deny", "cancel"} {
		if err = h.SendTurn(choice, "prompt"); err != nil {
			t.Fatal(err)
		}
		if next("delta")["delta"] != "hello " {
			t.Fatal("history or foreign session leaked")
		}
		key := StringAt(next("interaction"), "id")
		if choice == "cancel" {
			if h.CancelTurn("other") == nil {
				t.Fatal("wrong run cancelled")
			}
			if err = h.CancelTurn(choice); err != nil {
				t.Fatal(err)
			}
			next("assistant_message")
			next("interaction_resolved")
			if next("turn_failed")["reason"] != "cancelled" {
				t.Fatal("bad cancellation")
			}
			continue
		}
		if err = h.RespondInteraction(key, Object{"confirmed": choice == "once"}); err != nil {
			t.Fatal(err)
		}
		next("delta")
		if next("assistant_message")["text"] != "hello "+choice {
			t.Fatal("wrong permission or chunks")
		}
		next("turn_completed")
	}
	if err = h.SendTurn("exit", "exit"); err != nil {
		t.Fatal(err)
	}
	select {
	case _, ok := <-h.Events():
		if ok {
			t.Fatal("unexpected event")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	h.Close()
	thread.Native = "missing"
	if _, err = a.OpenSession(ctx, thread); !errors.Is(err, ErrUnrecoverableResume) {
		t.Fatalf("missing resume: %v", err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM managed_processes").Scan(&n); err != nil || n != 0 {
		t.Fatalf("leaked process: %d %v", n, err)
	}
}
