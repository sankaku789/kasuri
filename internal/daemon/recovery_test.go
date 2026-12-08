package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"kasuri/internal/store"
)

func TestMissingNativeHistoryIsNotRetriedAfterRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	d := newDaemon(context.Background(), db)
	if _, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title,native_session_id) VALUES('lost','pi',?,'fixture',?)`, dir, filepath.Join(dir, "missing.jsonl")); err != nil {
		t.Fatal(err)
	}
	receipt, err := d.send("lost", "first", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	d.workers.Wait()
	before, err := d.thread("lost")
	if err != nil || before.State != "failed" || before.Recoverable {
		t.Fatalf("missing history: %+v %v", before, err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	d = newDaemon(context.Background(), db)
	if _, err = d.send("lost", "retry", "fixture"); err == nil {
		t.Fatal("unrecoverable session was retried")
	}
	same, err := d.send("lost", "first", "fixture")
	if err != nil || same["run_id"] != receipt["run_id"] {
		t.Fatalf("duplicate receipt: %+v %v", same, err)
	}
	after, err := d.thread("lost")
	if err != nil || after.LastSeq != before.LastSeq || after.Recoverable {
		t.Fatalf("reopen changed failure: %+v %v", after, err)
	}
}
