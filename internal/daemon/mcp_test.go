package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMCPDelegationGuards(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["pi"] = harness.PiAdapter{Command: "/does-not-exist"}
	defer func() { cancel(); d.workers.Wait() }()
	_, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title,state) VALUES('root','pi',?,'root','running'),('other','pi',?,'other','dormant')`, dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	root, err := d.thread("root")
	if err != nil {
		t.Fatal(err)
	}
	d.actors[root.ID] = &SessionActor{thread: root, run: "active", token: "test-token", stop: make(chan struct{})}
	call := func(token, name string, args harness.Object) (any, error) {
		p, _ := json.Marshal(harness.Object{"token": token, "name": name, "arguments": args})
		return d.mcp(p)
	}
	for _, check := range []struct {
		token, name string
		args        harness.Object
	}{
		{"wrong", "list_threads", harness.Object{}},
		{"test-token", "stop_thread", harness.Object{"target_thread_id": "other"}},
		{"test-token", "wait_threads", harness.Object{"target_thread_ids": []string{"root"}, "mode": "all"}},
		{"test-token", "delegate_task", harness.Object{"harness": "pi", "cwd": "/tmp", "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}}},
	} {
		if _, err = call(check.token, check.name, check.args); err == nil {
			t.Fatalf("allowed %s with %#v", check.name, check.args)
		}
	}
	result, err := call("test-token", "delegate_task", harness.Object{"harness": "pi", "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}})
	if err != nil {
		t.Fatal(err)
	}
	id := result.(harness.Object)["child_thread_id"].(string)
	d.workers.Wait()
	child, err := d.thread(id)
	if err != nil || child.Parent != "root" || child.Depth != 1 || child.Cwd != dir || child.State != "failed" {
		t.Fatalf("child: %+v, %v", child, err)
	}
	result, err = call("test-token", "wait_threads", harness.Object{"target_thread_ids": []string{id}, "mode": "all"})
	if err != nil || len(result.([]store.Thread)) != 1 {
		t.Fatalf("wait: %#v %v", result, err)
	}
	_, err = call("test-token", "get_thread_result", harness.Object{"target_thread_id": id})
	if err != nil {
		t.Fatal(err)
	}
	child, _ = d.thread(id)
	if !child.Archived || !child.HandoffDelivered {
		t.Fatal("child result not marked delivered")
	}
	d.adapters["opencode"] = &harness.ACPAdapter{Name: "opencode", Command: "/nonexistent-opencode"}
	d.adapters["custom"] = &harness.ACPAdapter{Name: "custom", Command: "/nonexistent"}
	d.adapters["codex"] = &harness.CodexAdapter{Command: "/nonexistent-codex"}
	for _, tc := range []struct{ parent, target, requested string }{
		{"read_only", "opencode", "default"},
		{"no_tools", "pi", "read_only"},
		{"no_tools", "opencode", "default"},
		{"default", "custom", "read_only"},
		{"default", "pi", "unknown"},
		{"default", "codex", "read_only"},
		{"default", "codex", "no_tools"},
	} {
		d.actors[root.ID].thread.Permission = tc.parent
		over := harness.Object{"harness": tc.target, "permission_mode": tc.requested, "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}}
		if _, err = call("test-token", "delegate_task", over); err == nil {
			t.Fatalf("allowed invalid delegation %+v", tc)
		}
	}
	d.actors[root.ID].thread.Permission = "default"
	d.actors[root.ID].thread.Model = "pi-model"
	d.actors[root.ID].thread.Reasoning = "high"
	cross, err := call("test-token", "delegate_task", harness.Object{"harness": "opencode", "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}})
	if err != nil {
		t.Fatal(err)
	}
	d.workers.Wait()
	crossChild, err := d.thread(cross.(harness.Object)["child_thread_id"].(string))
	if err != nil || crossChild.Harness != "opencode" || crossChild.Permission != "default" || crossChild.Model != "" || crossChild.Reasoning != "" || crossChild.Cwd != dir {
		t.Fatalf("cross-harness child: %+v %v", crossChild, err)
	}
	d.actors[root.ID].token = ""
	if _, err = call("test-token", "list_threads", harness.Object{}); err == nil {
		t.Fatal("revoked token accepted")
	}
}

func TestMCPListModels(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "pi")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
test "$1" = "--list-models" && test -f ./workspace || exit 1
echo 'provider model context max-out thinking images'
echo 'openai-codex gpt-6-luna 272K 128K yes yes'
`), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "workspace"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	d := newDaemon(t.Context(), nil)
	d.adapters["pi"] = harness.PiAdapter{Command: script}
	d.actors["parent"] = &SessionActor{thread: store.Thread{ID: "parent", Harness: "opencode", Cwd: dir}, token: "secret", run: "active", mcpNative: "native"}
	call := func(target, id string) (any, error) {
		data, _ := json.Marshal(harness.Object{"name": "list_models", "session_id": id, "token": "secret", "arguments": harness.Object{"harness": target}})
		return d.mcp(data)
	}
	if _, err := call("pi", "foreign"); err == nil {
		t.Fatal("allowed foreign session")
	}
	if _, err := call("unknown", "native"); err == nil {
		t.Fatal("allowed unknown harness")
	}
	out, err := call("pi", "native")
	if err != nil {
		t.Fatal(err)
	}
	models := out.(harness.Object)["models"].([]harness.ModelChoice)
	if len(models) != 1 || models[0].ID != "openai-codex/gpt-6-luna" || !models[0].SupportsReasoning {
		t.Fatalf("wrong catalog: %+v", out)
	}
}

func TestBridgeHandshakeAndUnavailableDaemon(t *testing.T) {
	t.Setenv("KASURI_MCP_TOKEN", "test-token")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_threads"}}
`)
	var out strings.Builder
	if err := mcpBridge(ctx, t.TempDir(), in, &out); err != nil {
		t.Fatal(err)
	}
	decode := json.NewDecoder(strings.NewReader(out.String()))
	for id := 1; id <= 3; id++ {
		var r harness.Object
		if err := decode.Decode(&r); err != nil {
			t.Fatal(err)
		}
		result := harness.ObjectAt(r, "result")
		if r["id"] != float64(id) || result == nil {
			t.Fatalf("reply: %+v", r)
		}
		if id == 3 && result["isError"] != true {
			t.Fatalf("missing tool error: %+v", r)
		}
	}
}

func TestPrivateDirectory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(p, 0755); err != nil {
		t.Fatal(err)
	}
	if err := privateDir(p); err == nil {
		t.Fatal(errors.New("accepted non-private socket directory"))
	}
}

func TestCodexMCPRequiresThreadSessionID(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(context.Background(), db)
	root := store.Thread{ID: "codex-thread", Harness: "codex"}
	actor := &SessionActor{thread: root, token: "correct-token", run: "active"}
	d.actors[root.ID] = actor
	call := func(token, session string) error {
		p, _ := json.Marshal(harness.Object{"token": token, "session_id": session, "name": "list_harnesses"})
		_, err := d.mcp(p)
		return err
	}
	for _, pair := range [][2]string{{"wrong", "codex-thread"}, {"correct-token", "foreign"}, {"correct-token", ""}} {
		if call(pair[0], pair[1]) == nil {
			t.Fatalf("allowed credential pair: %v", pair)
		}
	}
	if err = call("correct-token", "codex-thread"); err != nil {
		t.Fatal(err)
	}
	actor.token = ""
	if call("correct-token", "codex-thread") == nil {
		t.Fatal("accepted revoked token")
	}
}

func TestBridgeUsesCodexSessionEnv(t *testing.T) {
	dir := t.TempDir()
	socket := filepath.Join(dir, "kasuri.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	checked := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			checked <- err
			return
		}
		defer conn.Close()
		var req struct {
			Params struct {
				Token     string `json:"token"`
				SessionID string `json:"session_id"`
				Name      string `json:"name"`
			} `json:"params"`
		}
		if err = json.NewDecoder(conn).Decode(&req); err == nil {
			if req.Params.Token != "bridge-token" || req.Params.SessionID != "codex-thread" || req.Params.Name != "list_harnesses" {
				err = errors.New("unexpected bridge request")
			}
		}
		if err == nil {
			_, err = conn.Write([]byte("{\"result\":{\"ok\":true}}\n"))
		}
		checked <- err
	}()
	t.Setenv("KASURI_MCP_TOKEN", "bridge-token")
	t.Setenv("KASURI_MCP_SESSION_ID", "codex-thread")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	in := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"list_harnesses\",\"arguments\":{}}}\n")
	var out strings.Builder
	if err = mcpBridge(ctx, dir, in, &out); err != nil {
		t.Fatal(err)
	}
	if err = <-checked; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"isError":false`) {
		t.Fatalf("bridge output: %s", out.String())
	}
}
