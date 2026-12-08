package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

type testCancelHandle struct {
	harness.SessionHandle
	called chan string
	reply  chan error
}

func (h testCancelHandle) CancelTurn(run string) error {
	h.called <- run
	return <-h.reply
}

func TestCancelWaitsForHarnessReceipt(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(context.Background(), db)
	h := testCancelHandle{called: make(chan string, 1), reply: make(chan error, 1)}
	d.actors["active"] = &SessionActor{thread: store.Thread{ID: "active", State: "running"}, run: "run", handle: h}
	result := make(chan error, 1)
	go func() {
		_, err := d.dispatch(nil, "run.cancel", json.RawMessage(`{"thread_id":"active","run_id":"run"}`))
		result <- err
	}()
	select {
	case got := <-h.called:
		if got != "run" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel not passed to harness")
	}
	select {
	case <-result:
		t.Fatal("cancel returned before the harness responded")
	default:
	}
	denied := errors.New("abort rejected")
	h.reply <- denied
	select {
	case err = <-result:
		if !errors.Is(err, denied) {
			t.Fatalf("cancel error: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel response not propagated")
	}
}
