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
	ctx, cancel := context.WithTimeout(d.ctx, 25*time.Second)
	defer cancel()
	choices, err := d.modelChoices(ctx, t.Harness, t.Cwd)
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

// Discovery may start a process. Never hold the daemon lock while waiting for it.
func (d *Daemon) modelChoices(ctx context.Context, name, cwd string) ([]harness.ModelChoice, error) {
	provider, ok := d.adapters[name].(interface {
		Models(context.Context, string) ([]harness.ModelChoice, error)
	})
	if !ok {
		return nil, errors.New("model discovery unavailable")
	}
	return provider.Models(ctx, cwd)
}
