package harness

import (
	"context"
	"kasuri/internal/store"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// This smoke test creates isolated local harness sessions; no model prompt is sent.
func TestOpenCodeV2Smoke(t *testing.T) {
	if os.Getenv("KASURI_TEST_OPENCODE") != "1" {
		t.Skip("set KASURI_TEST_OPENCODE=1 to run the installed OpenCode v2")
	}
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, filepath.Join(root, key))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := &OpenCodeAdapter{Command: "opencode"}
	one, err := a.OpenSession(ctx, store.Thread{Cwd: root, Title: "Kasuri smoke 1"})
	if err != nil {
		t.Fatal(err)
	}
	defer one.Close()
	two, err := a.OpenSession(ctx, store.Thread{Cwd: root, Title: "Kasuri smoke 2"})
	if err != nil {
		t.Fatal(err)
	}
	defer two.Close()
	if a.refs != 2 || one.NativeSessionID() == two.NativeSessionID() {
		t.Fatal("sessions should share only the server, not identity")
	}
	if models, err := a.Models(ctx, root); err != nil || models == nil {
		t.Fatalf("model discovery: %v, %v", models, err)
	}
	if a.refs != 2 {
		t.Fatal("model listing leaked a shared-server lease")
	}
	id := one.NativeSessionID()
	one.Close()
	two.Close()
	if a.server != nil {
		t.Fatal("server still running after last lease")
	}
	resumed, err := a.OpenSession(ctx, store.Thread{Cwd: root, Native: id})
	if err != nil {
		t.Fatal(err)
	}
	defer resumed.Close()
	if resumed.NativeSessionID() != id {
		t.Fatal("session identity changed on resume")
	}
}
