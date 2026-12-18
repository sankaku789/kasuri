package daemon

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"kasuri/internal/harness"
)

// Only the daemon owner can configure commands. RPC clients select by name.
func (d *Daemon) addACPProfiles(raw string) error {
	if raw == "" {
		return nil
	}
	var profiles map[string]struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		MCP     bool     `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(raw), &profiles); err != nil {
		return errors.New("invalid KASURI_ACP_PROFILES JSON")
	}
	valid := regexp.MustCompile("^[a-zA-Z0-9_-]+$")
	for name, p := range profiles {
		if !valid.MatchString(name) || d.adapters[name] != nil || strings.TrimSpace(p.Command) == "" {
			return errors.New("invalid or reserved ACP profile name or missing command")
		}
		d.adapters[name] = &harness.ACPAdapter{Name: name, Command: p.Command, Args: p.Args, MCP: p.MCP, Ledger: harness.NewProcessLedger(d.db)}
	}
	return nil
}
