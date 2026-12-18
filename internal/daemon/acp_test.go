package daemon

import (
	"testing"

	"kasuri/internal/harness"
	"kasuri/internal/store"
)

func TestACPProfiles(t *testing.T) {
	d := newDaemon(t.Context(), nil)
	if err := d.addACPProfiles(`{"local":{"command":"agent","args":["acp"]}}`); err != nil {
		t.Fatal(err)
	}
	a := d.adapters["local"].(*harness.ACPAdapter)
	if a.Command != "agent" || len(a.Args) != 1 || a.Args[0] != "acp" || a.MCP {
		t.Fatalf("profile: %+v", a)
	}
	for _, name := range []string{"opencode", "local"} {
		caps := d.adapters[name].Capabilities()
		if caps["protocol"] != "acp" || caps["name"] != name {
			t.Fatalf("capabilities: %v", caps)
		}
	}
	for _, invalid := range []string{`{"pi":{"command":"override"}}`, `{"opencode":{"command":"override"}}`, `{"codex":{"command":"override"}}`, `{"missing":{}}`, `not json`} {
		if d.addACPProfiles(invalid) == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
	if applySettings(&store.Thread{Harness: "local", Permission: "no_tools"}, nil, nil, nil) == nil {
		t.Fatal("cannot guarantee no_tools for an arbitrary agent")
	}
	caps := d.adapters["codex"].Capabilities()
	if caps["name"] != "codex" || caps["protocol"] != "app-server" {
		t.Fatalf("Codex capabilities: %v", caps)
	}
}
