package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"kasuri/internal/harness"
	"kasuri/internal/store"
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
	over := harness.Object{"harness": "opencode", "permission_mode": "default", "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}}
	if _, err = call("test-token", "delegate_task", over); err == nil {
		t.Fatal("cross-harness delegation raised the permission ceiling")
	}
	cross, err := call("test-token", "delegate_task", harness.Object{"harness": "opencode", "prompt": "test", "handoff": harness.Object{"goal": "g", "summary": "s"}})
	if err != nil {
		t.Fatal(err)
	}
	d.workers.Wait()
	crossChild, err := d.thread(cross.(harness.Object)["child_thread_id"].(string))
	if err != nil || crossChild.Harness != "opencode" || crossChild.Permission != "no_tools" || crossChild.Cwd != dir {
		t.Fatalf("cross-harness child: %+v %v", crossChild, err)
	}
	d.actors[root.ID].token = ""
	if _, err = call("test-token", "list_threads", harness.Object{}); err == nil {
		t.Fatal("revoked token accepted")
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
