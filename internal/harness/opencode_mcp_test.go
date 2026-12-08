package harness

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kasuri/internal/store"
)

func TestOpenCodeMCPRegistration(t *testing.T) {
	binary := os.Getenv("KASURI_TEST_MCP_BIN")
	if binary == "" {
		t.Skip("set KASURI_TEST_MCP_BIN to a built kasuri binary")
	}
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, filepath.Join(root, key))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := &OpenCodeAdapter{Command: "opencode"}
	server, err := a.acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.release()
	o := &openCodeSession{server: server, ctx: ctx}
	thread := store.Thread{ID: "smoke", Cwd: root, Token: "fixture-token", MCPDir: filepath.Join(root, "unused.mjs"), MCPNative: "ses_kasuri_smoke"}
	if err = o.registerMCPWithExecutable(ctx, thread, binary); err != nil {
		t.Fatal(err)
	}
	defer o.unregisterMCP()
	list := "/api/mcp?" + url.Values{"location[directory]": []string{root}}.Encode()
	hasRegistration := func(want bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
			var r struct {
				Data []struct {
					Name   string `json:"name"`
					Status Object `json:"status"`
				} `json:"data"`
			}
			if err := server.json(ctx, "GET", list, nil, &r); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, s := range r.Data {
				if s.Name == "kasuri-smoke" {
					found = true
					if want && StringAt(s.Status, "status") == "connected" {
						return
					}
				}
			}
			if !want && !found {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("registration not in expected state: want=%v", want)
	}
	hasRegistration(true)
	var response Object
	if err = server.json(ctx, "POST", "/api/session", Object{"id": thread.MCPNative, "location": Object{"directory": root}}, &response); err != nil {
		t.Fatal(err)
	}
	if StringAt(ObjectAt(response, "data"), "id") != thread.MCPNative {
		t.Fatalf("OpenCode did not retain the preassigned session ID")
	}
	o.unregisterMCP()
	hasRegistration(false)
}
