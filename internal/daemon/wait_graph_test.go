package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestWaitThreadsRejectsTransitiveCycle(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := newDaemon(ctx, db)
	for _, id := range []string{"a", "b", "c"} {
		if _, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title) VALUES(?,'pi','/tmp',?)`, id, id); err != nil {
			t.Fatal(err)
		}
		thread, err := d.thread(id)
		if err != nil {
			t.Fatal(err)
		}
		d.actors[id] = &SessionActor{thread: thread, run: "run-" + id, token: "token-" + id}
	}
	call := func(from, to string) error {
		p, _ := json.Marshal(harness.Object{"token": "token-" + from, "name": "wait_threads", "arguments": harness.Object{"mode": "all", "target_thread_ids": []string{to}}})
		_, err := d.mcp(p)
		return err
	}
	pending := func(from, to string) <-chan error {
		t.Helper()
		end := make(chan error, 1)
		go func() { end <- call(from, to) }()
		for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
			d.mu.Lock()
			edges := d.actors[from].waitTargets
			d.mu.Unlock()
			if len(edges) == 1 && edges[0] == to {
				return end
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("missing edge %s → %s", from, to)
		return end
	}
	ab := pending("a", "b")
	bc := pending("b", "c")
	if err := call("c", "a"); err == nil || !strings.Contains(err.Error(), "cyclic") {
		t.Fatalf("cycle result: %v", err)
	}
	cancel()
	for _, end := range []<-chan error{ab, bc} {
		select {
		case <-end:
		case <-time.After(time.Second):
			t.Fatal("wait did not cancel")
		}
	}
}
