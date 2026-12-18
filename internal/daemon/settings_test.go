package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"kasuri/internal/store"
	"path/filepath"
	"testing"
)

func TestThreadSettingsMigrationPreservesHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE threads(id TEXT PRIMARY KEY,harness TEXT NOT NULL,cwd TEXT NOT NULL,title TEXT NOT NULL,
 native_session_id TEXT NOT NULL DEFAULT '',state TEXT NOT NULL DEFAULT 'dormant',archived INTEGER NOT NULL DEFAULT 0,last_seq INTEGER NOT NULL DEFAULT 0,
 parent_id TEXT NOT NULL DEFAULT '',depth INTEGER NOT NULL DEFAULT 0,handoff_delivered INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE timeline_items(seq INTEGER PRIMARY KEY AUTOINCREMENT,thread_id TEXT NOT NULL REFERENCES threads(id),run_id TEXT NOT NULL,
 client_msg_id TEXT,kind TEXT NOT NULL,payload_json TEXT NOT NULL,created_at INTEGER NOT NULL, UNIQUE(thread_id,client_msg_id));
 INSERT INTO threads(id,harness,cwd,title,last_seq) VALUES('legacy','pi','/tmp','Legacy thread',1);
 INSERT INTO timeline_items VALUES(1,'legacy','run','key','user_message','{"text":"preserve"}',123);`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	d := newDaemon(context.Background(), db)
	before, err := d.thread("legacy")
	if err != nil || before.Permission != "default" || before.Model != "" || before.LastSeq != 1 {
		t.Fatalf("legacy settings: %+v %v", before, err)
	}
	get, err := d.timeline("legacy", 0, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	items := get["items"].([]store.Item)
	if len(items) != 1 || string(items[0].Payload) != `{"text":"preserve"}` {
		t.Fatalf("history altered: %+v", items)
	}
	args := json.RawMessage(`{"thread_id":"legacy","model":"anthropic/example","reasoning":"high","permission_mode":"no_tools"}`)
	if _, err = d.dispatch(nil, "thread.update", args); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	d = newDaemon(context.Background(), db)
	after, err := d.thread("legacy")
	if err != nil || after.Model != "anthropic/example" || after.Reasoning != "high" || after.Permission != "no_tools" || after.LastSeq != 1 {
		t.Fatalf("persisted thread: %+v %v", after, err)
	}
}

func TestOpenCodeDenyAllCannotBeStrippedFromNativeSession(t *testing.T) {
	defaultMode := "default"
	thread := store.Thread{Harness: "opencode", Native: "ses_test", Permission: "no_tools"}
	if err := applySettings(&thread, nil, nil, &defaultMode); err == nil {
		t.Fatal("deny-all mode was silently removed")
	}
}

func TestCodexSettingsAndRestrictions(t *testing.T) {
	ultra, bad := "ultra", "bad level"
	thread := store.Thread{Harness: "codex"}
	if err := applySettings(&thread, nil, &ultra, nil); err != nil || thread.Reasoning != "ultra" {
		t.Fatalf("codex reasoning: %+v %v", thread, err)
	}
	if err := applySettings(&thread, nil, &bad, nil); err == nil {
		t.Fatal("accepted invalid codex reasoning")
	}
	pi := store.Thread{Harness: "pi"}
	if err := applySettings(&pi, nil, &ultra, nil); err == nil {
		t.Fatal("expanded Pi reasoning levels")
	}
	for _, mode := range []string{"read_only", "no_tools"} {
		if err := applySettings(&thread, nil, nil, &mode); err == nil {
			t.Fatalf("Codex accepted %s", mode)
		}
	}
}
