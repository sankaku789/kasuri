package harness

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/store"
)

func TestOpenCodePermissionDenialSmoke(t *testing.T) {
	if os.Getenv("KASURI_TEST_OPENCODE") != "1" {
		t.Skip("requires installed OpenCode v2")
	}
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, filepath.Join(root, key))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := &OpenCodeAdapter{Command: "opencode"}
	first, err := a.OpenSession(ctx, store.Thread{Cwd: root, Permission: "no_tools"})
	if err != nil {
		t.Fatal(err)
	}
	id := first.NativeSessionID()
	first.Close()
	resumed, err := a.OpenSession(ctx, store.Thread{Cwd: root, Native: id, Permission: "no_tools"})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	server := resumed.(*openCodeSession).server
	// These requests only ask the permission evaluator. No tool is executed.
	for _, action := range []string{"shell", "read", "edit", "subagent", "kasuri-smoke_list_threads"} {
		var r Object
		err = server.json(ctx, "POST", "/api/session/"+id+"/permission", Object{"action": action, "resources": []string{"probe"}, "agent": "build"}, &r)
		if err != nil {
			t.Fatal(err)
		}
		if effect := StringAt(ObjectAt(r, "data"), "effect"); effect != "deny" {
			t.Fatalf("%s bypassed wildcard deny: %s", action, effect)
		}
	}
}
