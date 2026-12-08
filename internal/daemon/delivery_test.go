package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestDeliveryApprovalGuardsTarget(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["pi"] = harness.PiAdapter{Command: "/nonexistent"}
	defer func() { cancel(); d.workers.Wait() }()
	if _, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title) VALUES('source','pi',?,'source'),('target','pi',?,'target')`, dir, dir); err != nil {
		t.Fatal(err)
	}
	source, err := d.thread("source")
	if err != nil {
		t.Fatal(err)
	}
	a := &SessionActor{thread: source, run: "source-run", token: "test-token"}
	d.actors[source.ID] = a
	call := func(method string, params harness.Object) (any, error) {
		t.Helper()
		b, _ := json.Marshal(params)
		return d.dispatch(nil, method, b)
	}
	requested := func() (string, <-chan error) {
		t.Helper()
		out := make(chan error, 1)
		go func() {
			_, err := call("internal.mcp", harness.Object{"token": "test-token", "name": "send_message", "arguments": harness.Object{"target_thread_id": "target", "message": "user must approve"}})
			out <- err
		}()
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			r, err := call("interaction.list", harness.Object{"thread_id": "source"})
			if err != nil {
				t.Fatal(err)
			}
			pending := r.([]harness.Object)
			if len(pending) == 1 {
				if pending[0]["isSafetyCritical"] != true {
					t.Fatal("approval not safety-critical")
				}
				return pending[0]["id"].(string), out
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("no approval request")
		return "", nil
	}
	count := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM timeline_items WHERE thread_id='target' AND kind='user_message'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	respond := func(id string, allow bool) error {
		_, err := call("interaction.respond", harness.Object{"thread_id": "source", "interaction_id": id, "input": harness.Object{"confirmed": allow}})
		return err
	}
	wait := func(out <-chan error) error {
		t.Helper()
		select {
		case e := <-out:
			return e
		case <-time.After(time.Second):
			t.Fatal("approval did not resolve")
			return nil
		}
	}
	id, out := requested()
	if count() != 0 {
		t.Fatal("unapproved delivery scheduled")
	}
	if err = respond(id, false); err != nil {
		t.Fatal(err)
	}
	if wait(out) == nil || count() != 0 {
		t.Fatal("denial delivered the message")
	}
	id, out = requested()
	if _, err = call("thread.update", harness.Object{"thread_id": "target", "model": "override"}); err != nil {
		t.Fatal(err)
	}
	if err = respond(id, true); err == nil || wait(out) == nil || count() != 0 {
		t.Fatal("stale approval delivered the message")
	}
	id, out = requested()
	if err = respond(id, true); err != nil {
		t.Fatal(err)
	}
	if err = wait(out); err != nil || count() != 1 {
		t.Fatalf("approved delivery: %v", err)
	}
	if err = respond(id, true); err == nil || count() != 1 {
		t.Fatal("duplicate approval delivered twice")
	}
}
