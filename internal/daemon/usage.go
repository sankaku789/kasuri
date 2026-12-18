package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kasuri/internal/harness"
	"os/exec"
	"time"
)

func (d *Daemon) usage(harnessName, id string) (harness.Object, error) {
	ctx, cancel := context.WithTimeout(d.ctx, 10*time.Second)
	defer cancel()
	if id != "" {
		t, err := d.thread(id)
		if err != nil {
			return nil, err
		}
		if harnessName != "" && harnessName != t.Harness {
			return nil, errors.New("thread harness does not match")
		}
		harnessName = t.Harness
	}
	switch a := d.adapters[harnessName].(type) {
	case harness.PiAdapter:
		d.mu.Lock()
		var p *harness.PiSession
		if actor := d.actors[id]; actor != nil {
			p, _ = actor.handle.(*harness.PiSession)
		}
		d.mu.Unlock()
		if p == nil {
			return nil, errors.New("Pi usage requires a live thread; no session was started")
		}
		stats, err := p.Query(ctx, "get_session_stats")
		if err != nil {
			return nil, err
		}
		return harness.Object{"scope": "session", "source": "pi.get_session_stats", "stats": stats}, nil
	case *harness.ACPAdapter:
		if a.Name != "opencode" {
			return nil, errors.New("usage unsupported")
		}
		data, err := exec.CommandContext(ctx, a.Command, "stats", "--days", "0", "--cost", "--json").Output()
		if err != nil {
			return nil, fmt.Errorf("OpenCode stats: %w", err)
		}
		if !json.Valid(data) {
			return nil, errors.New("OpenCode returned invalid usage JSON")
		}
		return harness.Object{"scope": "host_today", "source": "opencode stats", "stats": json.RawMessage(data)}, nil
	default:
		return nil, errors.New("usage unsupported")
	}
}
