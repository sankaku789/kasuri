package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

type quiescingAdapter struct {
	opens   chan store.Thread
	handles chan *quiescingHandle
}

func (a quiescingAdapter) Capabilities() harness.Object {
	return harness.Object{"name": "fixture", "native_resume": true}
}
func (a quiescingAdapter) OpenSession(_ context.Context, thread store.Thread) (harness.SessionHandle, error) {
	a.opens <- thread
	return <-a.handles, nil
}

type quiescingHandle struct {
	harness.SessionHandle
	events  chan harness.Event
	sent    chan string
	closing chan struct{}
	release <-chan struct{}
}

func fixtureHandle(release <-chan struct{}) *quiescingHandle {
	return &quiescingHandle{events: make(chan harness.Event, 2), sent: make(chan string, 1), closing: make(chan struct{}), release: release}
}
func (h *quiescingHandle) NativeSessionID() string      { return "native-fixture" }
func (h *quiescingHandle) Events() <-chan harness.Event { return h.events }
func (h *quiescingHandle) SendTurn(run, _ string) error { h.sent <- run; return nil }
func (h *quiescingHandle) CancelTurn(string) error      { return nil }
func (h *quiescingHandle) Close() {
	close(h.closing)
	if h.release != nil {
		<-h.release
	}
}

func waitEvent[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for test event")
		var zero T
		return zero
	}
}
func TestQuiescingQueuesExactlyOneWakeUntilLeaseRelease(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.idle = 15 * time.Millisecond
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer func() { unblock(); cancel(); d.workers.Wait() }()
	a := quiescingAdapter{opens: make(chan store.Thread, 4), handles: make(chan *quiescingHandle, 2)}
	d.adapters["fixture"] = a
	one, two := fixtureHandle(release), fixtureHandle(nil)
	a.handles <- one
	a.handles <- two
	args, _ := json.Marshal(harness.Object{"harness": "fixture", "cwd": dir})
	result, err := d.dispatch(nil, "thread.create", args)
	if err != nil {
		t.Fatal(err)
	}
	thread := result.(store.Thread).ID
	first, err := d.send(thread, "first", "one")
	if err != nil {
		t.Fatal(err)
	}
	if opened := waitEvent(t, a.opens); opened.Native != "" {
		t.Fatalf("unexpected native binding: %+v", opened)
	}
	if sent := waitEvent(t, one.sent); sent != first["run_id"] {
		t.Fatal("wrong first run")
	}
	one.events <- harness.Event{Kind: "turn_completed", Data: harness.Object{}}
	waitEvent(t, one.closing)
	next, err := d.send(thread, "next", "two")
	if err != nil || next["state"] != "quiescing" {
		t.Fatalf("pending wake: %v %v", next, err)
	}
	if _, err = d.send(thread, "third", "busy"); err == nil {
		t.Fatal("an extra pending wake was accepted")
	}
	select {
	case <-a.opens:
		t.Fatal("old and new leases overlapped")
	default:
	}
	unblock()
	if opened := waitEvent(t, a.opens); opened.Native != "native-fixture" {
		t.Fatalf("resume binding missing: %+v", opened)
	}
	if sent := waitEvent(t, two.sent); sent != next["run_id"] {
		t.Fatal("pending wake not sent exactly once")
	}
	select {
	case <-two.sent:
		t.Fatal("duplicate turn on pending wake")
	default:
	}
}
