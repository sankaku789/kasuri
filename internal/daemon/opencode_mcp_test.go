package daemon

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestOpenCodeMCPRequiresTokenAndMatchingNativeSession(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(context.Background(), db)
	root := store.Thread{ID: "a", Harness: "opencode"}
	actor := &SessionActor{thread: root, token: "correct-token", mcpNative: "ses_a", run: "active"}
	d.actors[root.ID] = actor
	call := func(token, session string) error {
		p, _ := json.Marshal(harness.Object{"token": token, "session_id": session, "name": "list_harnesses"})
		_, err := d.mcp(p)
		return err
	}
	for _, case_ := range [][2]string{{"wrong", "ses_a"}, {"correct-token", "ses_other"}, {"correct-token", ""}, {"", "ses_a"}} {
		if call(case_[0], case_[1]) == nil {
			t.Fatalf("allowed incorrect credential pair: %v", case_)
		}
	}
	if err = call("correct-token", "ses_a"); err != nil {
		t.Fatal(err)
	}
	actor.token = ""
	if call("correct-token", "ses_a") == nil {
		t.Fatal("accepted revoked token")
	}
}
