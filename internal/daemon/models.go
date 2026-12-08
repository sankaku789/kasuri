package daemon

import (
	"context"
	"errors"
	"time"

	"kasuri/internal/harness"
)

func (d *Daemon) models(id string) (harness.Object, error) {
	t, err := d.thread(id)
	if err != nil {
		return nil, err
	}
	provider, ok := d.adapters[t.Harness].(interface {
		Models(context.Context, string) ([]harness.ModelChoice, error)
	})
	if !ok {
		return nil, errors.New("model discovery unavailable")
	}
	ctx, cancel := context.WithTimeout(d.ctx, 25*time.Second)
	defer cancel()
	choices, err := provider.Models(ctx, t.Cwd)
	if err != nil {
		return nil, err
	}
	result := harness.Object{"models": choices, "selected_model": t.Model}
	d.mu.Lock()
	a := d.actors[id]
	var pi *harness.PiSession
	if a != nil {
		pi, _ = a.handle.(*harness.PiSession)
	}
	d.mu.Unlock()
	if pi != nil {
		data, err := pi.Query(ctx, "get_available_thinking_levels")
		if err == nil {
			result["current_reasoning_levels"] = data["levels"]
		}
	}
	return result, nil
}
