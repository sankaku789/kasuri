package daemon

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"kasuri/internal/harness"
	"kasuri/internal/store"
)

const maxMessageHops = 4

type pendingDelivery struct {
	id, run, token, message string
	target                  store.Thread
	result                  chan deliveryResult
}
type deliveryResult struct {
	value harness.Object
	err   error
}

// Called with d.mu held. Only deliveryLocked may schedule the target run.
func (d *Daemon) requestDeliveryLocked(a *SessionActor, t store.Thread, message string) (harness.Object, error) {
	if a.delivery != nil {
		return nil, errors.New("another approval is pending")
	}
	gate := &pendingDelivery{id: uuid.NewString(), run: a.run, token: a.token, message: message, target: t, result: make(chan deliveryResult, 1)}
	request := harness.Object{"id": gate.id, "kind": "approval", "method": "confirm", "isSafetyCritical": true,
		"title": "Approve message to another permission context?", "message": message, "target_thread_id": t.ID,
		"target_title": t.Title, "target_cwd": t.Cwd, "target_harness": t.Harness, "target_permission": t.Permission}
	if _, err := d.appendLocked(a.thread.ID, a.run, nil, "interaction", request, "waiting"); err != nil {
		return nil, err
	}
	if err := d.stateLocked(a, "waiting"); err != nil {
		return nil, err
	}
	if a.interactions == nil {
		a.interactions = map[string]harness.Object{}
	}
	a.interactions[gate.id] = request
	a.delivery = gate
	d.emitLocked(a.thread.ID, "event.interaction", harness.Object{"thread_id": a.thread.ID, "data": request})
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	for {
		change := d.changed
		d.mu.Unlock()
		var result deliveryResult
		select {
		case result = <-gate.result:
		case <-timer.C:
			result.err = errors.New("delivery approval timed out")
		case <-d.ctx.Done():
			result.err = d.ctx.Err()
		case <-change:
		}
		d.mu.Lock()
		if result.value != nil || result.err != nil {
			// The response and expiry can race. Prefer a decision already applied under this lock.
			select {
			case applied := <-gate.result:
				return applied.value, applied.err
			default:
			}
			if a.delivery == gate {
				_, _ = d.resolveDeliveryLocked(a, gate, false, "expired")
			}
			return result.value, result.err
		}
		if d.actors[a.thread.ID] != a || a.stopped || a.closing || a.run != gate.run || a.token != gate.token {
			if a.delivery == gate {
				_, _ = d.resolveDeliveryLocked(a, gate, false, "caller_inactive")
			}
			return nil, errors.New("delivery caller no longer active")
		}
	}
}

func (d *Daemon) respondDeliveryLocked(a *SessionActor, input harness.Object) (harness.Object, error) {
	gate := a.delivery
	allowed, ok := input["confirmed"].(bool)
	if input["cancelled"] == true {
		allowed = false
		ok = true
	}
	if !ok {
		return nil, errors.New("confirmed boolean required")
	}
	if a.run != gate.run || a.token != gate.token || a.closing || a.stopped {
		return nil, errors.New("delivery caller no longer active")
	}
	i, err := d.resolveDeliveryLocked(a, gate, allowed, "user_decision")
	return harness.Object{"ok": err == nil, "seq": i.Seq}, err
}
func (d *Daemon) resolveDeliveryLocked(a *SessionActor, gate *pendingDelivery, allowed bool, reason string) (store.Item, error) {
	i, err := d.appendLocked(a.thread.ID, gate.run, nil, "interaction", harness.Object{"id": gate.id, "resolved": true, "approved": allowed, "reason": reason}, "")
	if err != nil {
		return i, err
	}
	a.delivery = nil
	delete(a.interactions, gate.id)
	if d.actors[a.thread.ID] == a && !a.stopped && !a.closing {
		if a.run != "" && len(a.interactions) == 0 && a.waits == 0 {
			_ = d.stateLocked(a, "running")
		}
		if a.run == "" {
			select {
			case a.recheck <- struct{}{}:
			default:
			}
		}
	}
	result := deliveryResult{err: errors.New("delivery denied")}
	if allowed {
		t, e := d.thread(gate.target.ID)
		if e != nil || t.Archived || t.Harness != gate.target.Harness || t.Permission != gate.target.Permission || t.Cwd != gate.target.Cwd || t.Model != gate.target.Model || t.Reasoning != gate.target.Reasoning || t.LastSeq != gate.target.LastSeq {
			result.err = errors.New("delivery target changed after approval was requested")
		} else {
			result.value, result.err = d.deliverLocked(a, t, gate.message)
		}
	}
	gate.result <- result
	if allowed && result.err != nil {
		return i, result.err
	}
	return i, nil
}
func (d *Daemon) deliverLocked(a *SessionActor, t store.Thread, message string) (harness.Object, error) {
	if a.hop >= maxMessageHops {
		return nil, errors.New("message hop limit reached")
	}
	var count int
	if err := d.db.QueryRow(`SELECT count(*) FROM timeline_items WHERE thread_id=? AND client_msg_id LIKE 'mcp-message:%'`, t.ID).Scan(&count); err != nil {
		return nil, err
	}
	if count >= maxMessages {
		return nil, errors.New("thread message limit reached")
	}
	result, err := d.sendWithHopLocked(t.ID, "mcp-message:"+uuid.NewString(), message, a.hop+1)
	if err != nil {
		return nil, err
	}
	result["delivered"] = true
	return result, nil
}
