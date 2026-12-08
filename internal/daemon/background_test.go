package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestBackgroundToolKeepsSessionAwake(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-pi")
	body := `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
 *get_state*) printf '%s\n' '{"id":"kasuri-init","type":"response","success":true,"data":{"sessionFile":"'"$PWD"'/native.jsonl"}}' ;;
 *prompt*)
  printf '%s\n' '{"type":"tool_execution_start","toolCallId":"late"}' '{"type":"extension_ui_request","method":"setStatus","statusKey":"kasuri-background","statusText":"1"}' '{"type":"agent_end"}'
  while test ! -f "$PWD/finish"; do sleep .01; done
  printf '%s\n' '{"type":"tool_execution_end","toolCallId":"late"}'
  while test ! -f "$PWD/native-finish"; do sleep .01; done
  printf '%s\n' '{"type":"extension_ui_request","method":"setStatus","statusKey":"kasuri-background","statusText":"0"}' ;;
 esac
done
`
	if err := os.WriteFile(script, []byte(body), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(ctx, db)
	d.adapters["pi"] = harness.PiAdapter{Command: script}
	d.idle = 20 * time.Millisecond
	defer func() { cancel(); d.workers.Wait() }()
	p, _ := json.Marshal(harness.Object{"harness": "pi", "cwd": dir})
	result, err := d.dispatch(nil, "thread.create", p)
	if err != nil {
		t.Fatal(err)
	}
	id := result.(store.Thread).ID
	receipt, err := d.send(id, "background", "start test")
	if err != nil {
		t.Fatal(err)
	}
	wait := func(want string) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			s, err := d.thread(id)
			if err != nil {
				t.Fatal(err)
			}
			if s.State == want {
				return
			}
			time.Sleep(time.Millisecond)
		}
		s, _ := d.thread(id)
		t.Fatalf("state %s, want %s", s.State, want)
	}
	wait("waiting")
	time.Sleep(5 * d.idle)
	state, err := d.thread(id)
	if err != nil || state.State != "waiting" {
		t.Fatalf("background tool was not protected: %+v, %v", state, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * d.idle)
	state, err = d.thread(id)
	if err != nil || state.State != "waiting" {
		t.Fatalf("native background work not protected: %+v, %v", state, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "native-finish"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	wait("dormant")
	data, err := d.timeline(id, 0, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range data["items"].([]store.Item) {
		if item.Kind == "tool_result" && item.Run == receipt["run_id"] {
			return
		}
	}
	t.Fatal("late tool result was not linked to its original run")
}
