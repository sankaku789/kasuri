package daemon

import (
	"context"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPiUsageSmoke(t *testing.T) {
	if os.Getenv("KASURI_TEST_PI") != "1" {
		t.Skip("set KASURI_TEST_PI=1 to run installed Pi")
	}
	dir := t.TempDir()
	config := filepath.Join(dir, "pi")
	t.Setenv("PI_CODING_AGENT_DIR", config)
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	models := `{"providers":{"fixture":{"baseUrl":"http://127.0.0.1:1/v1","api":"openai-completions","apiKey":"fixture","models":[{"id":"coder","name":"fixture","reasoning":true,"contextWindow":32768,"maxTokens":8192}]}}}`
	if err := os.WriteFile(filepath.Join(config, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := store.Open(filepath.Join(dir, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := newDaemon(ctx, db)
	thread := store.Thread{ID: "test-pi", Harness: "pi", Cwd: dir, Permission: "no_tools", Model: "fixture/coder", Reasoning: "high"}
	if _, err = db.Exec(`INSERT INTO threads(id,harness,cwd,title,permission_mode) VALUES(?,?,?,?,?)`, thread.ID, thread.Harness, thread.Cwd, "smoke", thread.Permission); err != nil {
		t.Fatal(err)
	}
	h, err := d.adapters["pi"].OpenSession(ctx, thread)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	live, err := h.(*harness.PiSession).Query(ctx, "get_state")
	if err != nil || harness.StringAt(harness.ObjectAt(live, "model"), "id") != "coder" || live["thinkingLevel"] != "high" {
		t.Fatalf("Pi settings not applied: %+v %v", live, err)
	}
	d.actors[thread.ID] = &SessionActor{thread: thread, handle: h}
	stats, err := d.usage("pi", thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stats["scope"] != "session" || len(harness.ObjectAt(stats, "stats")) == 0 {
		t.Fatalf("unexpected Pi usage: %+v", stats)
	}
}
