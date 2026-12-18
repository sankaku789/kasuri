package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const idleResume = 2 * time.Minute
const idleNoResume = 30 * time.Minute

type Daemon struct {
	db       *sql.DB
	ctx      context.Context
	mu       sync.Mutex
	actors   map[string]*SessionActor
	clients  map[*client]map[string]bool
	adapters map[string]harness.ProviderAdapter
	workers  sync.WaitGroup
	idle     time.Duration
	mcpDir   string
	changed  chan struct{}
}
type SessionActor struct {
	thread       store.Thread
	handle       harness.SessionHandle
	run          string
	prompt       string
	command      *harness.RunCommand
	wake         chan struct{}
	stop         chan struct{}
	stopped      bool
	closing      bool
	interactions map[string]harness.Object
	token        string
	mcpNative    string
	hop          int
	canceling    bool
	delivery     *pendingDelivery
	waits        int
	waitTargets  []string
	done         chan struct{}
	recheck      chan struct{}
	idleAt       time.Time
	evicting     bool
}

func newDaemon(ctx context.Context, db *sql.DB) *Daemon {
	return &Daemon{ctx: ctx, db: db, changed: make(chan struct{}), actors: map[string]*SessionActor{}, clients: map[*client]map[string]bool{}, adapters: map[string]harness.ProviderAdapter{"pi": harness.PiAdapter{Command: "pi", Ledger: harness.NewProcessLedger(db)}, "opencode": harness.OpenCodeProfile(harness.NewProcessLedger(db)), "codex": harness.CodexProfile(harness.NewProcessLedger(db))}}
}
func (d *Daemon) emitLocked(thread, method string, payload any) {
	m := harness.Object{"jsonrpc": "2.0", "method": method, "params": payload}
	for c, filter := range d.clients {
		if filter == nil || filter[thread] {
			if !c.enqueue(m, method == "event.delta") {
				delete(d.clients, c)
			}
		}
	}
}
func (d *Daemon) stateLocked(a *SessionActor, state string) error {
	if _, err := d.db.Exec(`UPDATE threads SET state=? WHERE id=?`, state, a.thread.ID); err != nil {
		return err
	}
	a.thread.State = state
	if state == "idle" {
		a.idleAt = time.Now()
	}
	close(d.changed)
	d.changed = make(chan struct{})
	d.emitLocked(a.thread.ID, "event.thread_state", harness.Object{"thread_id": a.thread.ID, "state": state})
	return nil
}
func (d *Daemon) send(thread, key, prompt string) (harness.Object, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.acceptLocked(thread, key, prompt, 0, nil)
}
func (d *Daemon) sendCommand(thread, key, prompt string, command *harness.RunCommand) (harness.Object, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.acceptLocked(thread, key, prompt, 0, command)
}
func (d *Daemon) sendLocked(thread, key, prompt string) (harness.Object, error) {
	return d.acceptLocked(thread, key, prompt, 0, nil)
}
func (d *Daemon) sendWithHopLocked(thread, key, prompt string, hop int) (harness.Object, error) {
	return d.acceptLocked(thread, key, prompt, hop, nil)
}
func (d *Daemon) acceptLocked(thread, key, prompt string, hop int, command *harness.RunCommand) (harness.Object, error) {
	if d.ctx.Err() != nil {
		return nil, d.ctx.Err()
	}
	var seq int64
	var run string
	var original string
	err := d.db.QueryRow(`SELECT seq,run_id,payload_json FROM timeline_items WHERE thread_id=? AND client_msg_id=?`, thread, key).Scan(&seq, &run, &original)
	if err == nil {
		var v harness.Object
		_ = json.Unmarshal([]byte(original), &v)
		if harness.StringAt(v, "text") != prompt || (v["explicit_command"] == true) != (command != nil) {
			return nil, errors.New("client_msg_id already used for a different prompt")
		}
		t, e := d.thread(thread)
		return harness.Object{"run_id": run, "seq": seq, "state": t.State}, e
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	t, err := d.thread(thread)
	if err != nil {
		return nil, err
	}
	if d.adapters[t.Harness] == nil {
		return nil, errors.New("harness profile is not configured")
	}
	if command != nil && !commandSupported(d.adapters[t.Harness], command.Kind) {
		return nil, commandUnsupportedError(command.Kind, t.Harness)
	}
	if t.Archived {
		return nil, errors.New("thread is archived")
	}
	if t.State == "failed" && !t.Recoverable {
		return nil, errors.New("native session cannot be resumed; create a new thread")
	}
	a := d.actors[thread]
	state := "starting"
	var evict *SessionActor
	if a == nil {
		count := 0
		for _, candidate := range d.actors {
			if candidate.evicting {
				continue
			}
			count++
			if candidate.thread.State == "idle" && !candidate.canceling && !candidate.stopped && !candidate.closing && candidate.run == "" && candidate.waits == 0 && (evict == nil || candidate.idleAt.Before(evict.idleAt)) {
				evict = candidate
			}
		}
		if count < maxActive {
			evict = nil
		} else if evict == nil {
			return nil, errors.New("active session limit reached")
		}
	}
	if a != nil {
		if a.stopped || a.canceling || a.run != "" {
			return nil, errors.New("thread is busy")
		}
		state = "running"
		if a.closing {
			state = "quiescing"
		}
	}
	run = uuid.NewString()
	payload := harness.Object{"text": prompt}
	if command != nil {
		payload["explicit_command"] = true
	}
	item, err := d.appendLocked(thread, run, key, "user_message", payload, state)
	if err != nil {
		return nil, err
	}
	if a == nil {
		t.State = state
		a = &SessionActor{thread: t, run: run, prompt: prompt, command: command, hop: hop, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), recheck: make(chan struct{}, 1), interactions: map[string]harness.Object{}}
		var released <-chan struct{}
		if evict != nil {
			evict.evicting = true
			d.stopChildLocked(evict.thread.ID)
			released = evict.done
		}
		d.actors[thread] = a
		d.workers.Go(func() {
			defer close(a.done)
			if released != nil {
				<-released
			}
			d.runActor(a)
		})
	} else {
		a.run, a.prompt, a.command, a.hop = run, prompt, command, hop
		a.thread.State = state
		a.wake <- struct{}{}
	}
	d.emitLocked(thread, "event.thread_state", harness.Object{"thread_id": thread, "state": state})
	return harness.Object{"run_id": run, "seq": item.Seq, "state": state}, nil
}
func (d *Daemon) runActor(a *SessionActor) {
	id := a.thread.ID
	fail := func(err error) {
		d.mu.Lock()
		defer d.mu.Unlock()
		_, _ = d.appendLocked(id, a.run, nil, "error", harness.Object{"error": err.Error(), "recoverable": !errors.Is(err, harness.ErrUnrecoverableResume)}, "failed")
		_ = d.stateLocked(a, "failed")
		delete(d.actors, id)
	}
	for {
		d.mu.Lock()
		if a.stopped || d.ctx.Err() != nil {
			_, _ = d.appendLocked(id, a.run, nil, "status", harness.Object{"status": "interrupted"}, "dormant")
			_ = d.stateLocked(a, "dormant")
			delete(d.actors, id)
			d.mu.Unlock()
			return
		}
		thread := a.thread
		if d.mcpDir != "" && thread.Permission == "default" && d.adapters[thread.Harness].Capabilities()["mcp_injection"] == true {
			a.token = uuid.NewString() + uuid.NewString()
			thread.Token = a.token
			thread.MCPDir = d.mcpDir
			a.mcpNative = ""
		}
		d.mu.Unlock()
		adapter := d.adapters[thread.Harness]
		h, err := adapter.OpenSession(d.ctx, thread)
		if err != nil {
			fail(err)
			return
		}
		d.mu.Lock()
		a.handle = h
		a.thread.Native = h.NativeSessionID()
		a.mcpNative = a.thread.Native
		_, err = d.db.Exec(`UPDATE threads SET native_session_id=? WHERE id=?`, a.thread.Native, id)
		if err == nil && !a.stopped {
			err = d.stateLocked(a, "running")
		}
		d.mu.Unlock()
		if err != nil {
			h.Close()
			fail(err)
			return
		}
		duration := d.idle
		if duration == 0 {
			duration = idleNoResume
			if adapter.Capabilities()["native_resume"] == true {
				duration = idleResume
			}
		}
		timer := time.NewTimer(duration)
		timer.Stop()
		var idle <-chan time.Time
		// Tools can outlive the turn that launched them. Keep the owning run ID
		// until the matching terminal tool event so the result stays associated.
		tools := map[string]string{}
		nativeBackground := 0
		settle := func() error {
			if a.run != "" {
				return nil
			}
			if len(tools) > 0 || nativeBackground > 0 || len(a.interactions) > 0 || a.waits > 0 {
				timer.Stop()
				idle = nil
				return d.stateLocked(a, "waiting")
			}
			if idle == nil {
				timer.Reset(duration)
				idle = timer.C
			}
			return d.stateLocked(a, "idle")
		}
		sendCurrent := func() error {
			d.mu.Lock()
			run, prompt, stop, command := a.run, a.prompt, a.stopped, a.command
			d.mu.Unlock()
			if stop {
				return nil
			}
			if command != nil {
				sender, ok := h.(harness.CommandSession)
				if !ok {
					return fmt.Errorf("%s does not support explicit commands", thread.Harness)
				}
				return sender.SendCommand(d.ctx, run, *command)
			}
			return h.SendTurn(run, prompt)
		}
		if err = sendCurrent(); err != nil {
			h.Close()
			fail(err)
			return
		}
		active := true
		for active {
			select {
			case <-d.ctx.Done():
				active = false
			case <-a.stop:
				active = false
			case <-a.recheck:
				d.mu.Lock()
				err = settle()
				d.mu.Unlock()
				if err != nil {
					timer.Stop()
					h.Close()
					fail(err)
					return
				}
			case <-a.wake:
				timer.Stop()
				idle = nil
				if err = sendCurrent(); err != nil {
					h.Close()
					fail(err)
					return
				}
			case <-idle:
				idle = nil
				d.mu.Lock()
				if a.run == "" && !a.canceling && len(tools) == 0 && nativeBackground == 0 && len(a.interactions) == 0 && a.waits == 0 {
					a.closing = true
					_ = d.stateLocked(a, "quiescing")
					active = false
				}
				d.mu.Unlock()
			case event, ok := <-h.Events():
				if !ok {
					h.Close()
					fail(errors.New("harness disconnected"))
					return
				}
				d.mu.Lock()
				switch event.Kind {
				case "delta", "notice":
					d.emitLocked(id, "event.delta", harness.Object{"thread_id": id, "run_id": a.run, "data": event.Data})
				case "cancel_ack":
					d.emitLocked(id, "event.delta", harness.Object{"thread_id": id, "data": event.Data})
				case "unsupported_interaction":
					key := harness.StringAt(event.Data, "id")
					if key == "" {
						err = errors.New("unsupported safety-critical interaction without an ID")
						break
					}
					err = h.RespondInteraction(key, harness.Object{"cancelled": true})
					if err == nil {
						_, err = d.appendLocked(id, a.run, nil, "interaction", harness.Object{"id": key, "resolved": true, "approved": false, "reason": "unsupported_safety_critical_interaction"}, "")
					}
				case "interaction":
					timer.Stop()
					idle = nil
					a.interactions[harness.StringAt(event.Data, "id")] = event.Data
					_, err = d.appendLocked(id, a.run, nil, "interaction", event.Data, "waiting")
					if err == nil {
						err = d.stateLocked(a, "waiting")
						d.emitLocked(id, "event.interaction", harness.Object{"thread_id": id, "data": event.Data})
					}
				case "interaction_resolved":
					key := harness.StringAt(event.Data, "id")
					if _, ok := a.interactions[key]; ok {
						delete(a.interactions, key)
						state := "waiting"
						if len(a.interactions) == 0 && a.waits == 0 {
							state = "running"
						}
						_, err = d.appendLocked(id, a.run, nil, "interaction", harness.Object{"id": key, "resolved": true}, state)
						if err == nil {
							if a.run == "" {
								err = settle()
							} else {
								err = d.stateLocked(a, state)
							}
						}
					}
				case "background":
					if count, ok := event.Data["count"].(int); ok && count >= 0 {
						nativeBackground = count
						err = settle()
					}
				case "tool_call", "tool_result":
					key := harness.StringAt(event.Data, "toolCallId")
					if key == "" {
						key = harness.StringAt(event.Data, "id")
					}
					run := a.run
					if key != "" {
						if event.Kind == "tool_call" {
							tools[key] = run
						} else if owner, ok := tools[key]; ok {
							run = owner
							delete(tools, key)
						}
					}
					_, err = d.appendLocked(id, run, nil, event.Kind, event.Data, "")
					if err == nil {
						err = settle()
					}
				case "turn_completed", "turn_failed":
					if a.run != "" {
						event.Data["status"] = event.Kind
						_, err = d.appendLocked(id, a.run, nil, "status", event.Data, "")
						if err == nil {
							a.run, a.prompt, a.command = "", "", nil
							err = settle()
						}
					}
				default:
					_, err = d.appendLocked(id, a.run, nil, event.Kind, event.Data, "")
				}
				d.mu.Unlock()
				if err != nil {
					timer.Stop()
					h.Close()
					fail(err)
					return
				}
			}
		}
		timer.Stop()
		d.mu.Lock()
		a.closing = true
		a.handle = nil
		a.token = ""
		run, stopping := a.run, a.stopped || d.ctx.Err() != nil
		_ = d.stateLocked(a, "quiescing")
		d.mu.Unlock()
		if stopping && (run != "" || len(tools) > 0 || nativeBackground > 0) {
			_ = h.CancelTurn(run)
		}
		h.Close()
		d.mu.Lock()
		select {
		case <-a.wake:
		default:
		}
		if a.run != "" && !a.stopped && d.ctx.Err() == nil {
			a.closing = false
			_ = d.stateLocked(a, "starting")
			d.mu.Unlock()
			continue
		}
		if a.run != "" {
			_, _ = d.appendLocked(id, a.run, nil, "status", harness.Object{"status": "interrupted"}, "dormant")
		}
		_ = d.stateLocked(a, "dormant")
		delete(d.actors, id)
		d.mu.Unlock()
		return
	}
}

func (d *Daemon) dispatch(c *client, method string, p json.RawMessage) (any, error) {
	text := func(s string) error { return errors.New(s) }
	if method == "run.command" {
		var in struct {
			ID          string `json:"thread_id"`
			ClientMsgID string `json:"client_msg_id"`
			Prompt      string `json:"prompt"`
			Command     string `json:"command"`
			Input       string `json:"input"`
			Name        string `json:"name"`
			Args        string `json:"args"`
		}
		if len(p) > 0 {
			if err := json.Unmarshal(p, &in); err != nil {
				return nil, err
			}
		}
		input := in.Input
		if input == "" && in.Prompt != "" {
			input = in.Prompt
		}
		prompt, command, err := parseRunCommand(in.Command, input, in.Name, in.Args)
		if err != nil {
			return nil, err
		}
		if in.ID == "" || in.ClientMsgID == "" || prompt == "" {
			return nil, text("thread_id, client_msg_id and command required")
		}
		return d.sendCommand(in.ID, in.ClientMsgID, prompt, command)
	}
	var in struct {
		ID              string          `json:"thread_id"`
		ClientVersion   string          `json:"client_version"`
		Harness         string          `json:"harness"`
		Cwd             string          `json:"cwd"`
		Title           *string         `json:"title"`
		Archived        *bool           `json:"archived"`
		IncludeArchived bool            `json:"include_archived"`
		ClientMsgID     string          `json:"client_msg_id"`
		Prompt          string          `json:"prompt"`
		Run             string          `json:"run_id"`
		Interaction     string          `json:"interaction_id"`
		Input           harness.Object  `json:"input"`
		Before          int64           `json:"before_seq"`
		After           *int64          `json:"after_seq"`
		Limit           int             `json:"limit"`
		Threads         json.RawMessage `json:"threads"`
		Model           *string         `json:"model"`
		Reasoning       *string         `json:"reasoning"`
		Permission      *string         `json:"permission_mode"`
		Command         string          `json:"command"`
	}
	if len(p) > 0 {
		if err := json.Unmarshal(p, &in); err != nil {
			return nil, err
		}
	}
	if (in.Model != nil || in.Reasoning != nil || in.Permission != nil) && method != "thread.create" && method != "thread.update" {
		return nil, text("execution settings are thread settings")
	}
	switch method {
	case "daemon.hello":
		if in.ClientVersion != "" {
			major, rest, ok := strings.Cut(in.ClientVersion, ".")
			if !ok || major != "0" || rest == "" {
				return nil, text("incompatible client version")
			}
		}
		adapters := []harness.Object{}
		for _, a := range d.adapters {
			adapters = append(adapters, a.Capabilities())
		}
		return harness.Object{"daemon_version": "0.1.0", "adapters": adapters}, nil
	case "internal.mcp":
		return d.mcp(p)
	case "usage.get":
		return d.usage(in.Harness, in.ID)
	case "models.list":
		return d.models(in.ID)
	case "thread.create":
		if d.adapters[in.Harness] == nil {
			return nil, text("unknown harness")
		}
		if in.Cwd == "" {
			return nil, text("cwd required")
		}
		cwd := in.Cwd
		if cwd == "~" || strings.HasPrefix(cwd, "~/") {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, err
			}
			cwd = filepath.Join(home, strings.TrimPrefix(cwd, "~"))
		}
		path, err := filepath.Abs(cwd)
		if err != nil {
			return nil, err
		}
		s, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !s.IsDir() {
			return nil, text("cwd must be a directory")
		}
		title := filepath.Base(path)
		if in.Title != nil {
			title = *in.Title
		}
		t := store.Thread{ID: uuid.NewString(), Harness: in.Harness, Cwd: path, Title: title, State: "dormant", Recoverable: true, Permission: "default"}
		if err := applySettings(&t, in.Model, in.Reasoning, in.Permission); err != nil {
			return nil, err
		}
		_, err = d.db.Exec(`INSERT INTO threads(id,harness,cwd,title,model,reasoning,permission_mode) VALUES(?,?,?,?,?,?,?)`, t.ID, t.Harness, t.Cwd, t.Title, t.Model, t.Reasoning, t.Permission)
		return t, err
	case "thread.list":
		d.mu.Lock()
		defer d.mu.Unlock()
		rows, err := d.db.Query(`SELECT `+store.Columns+` FROM threads WHERE archived=0 OR ? ORDER BY last_seq DESC,id`, in.IncludeArchived)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		ts := []store.Thread{}
		for rows.Next() {
			t, err := store.ReadThread(rows)
			if err != nil {
				return nil, err
			}
			if a := d.actors[t.ID]; a != nil {
				t.PendingInteractions = len(a.interactions)
			}
			ts = append(ts, t)
		}
		return ts, rows.Err()
	case "thread.update":
		d.mu.Lock()
		defer d.mu.Unlock()
		t, err := d.thread(in.ID)
		if err != nil {
			return nil, err
		}
		if in.Model != nil || in.Reasoning != nil || in.Permission != nil {
			if a := d.actors[in.ID]; a != nil && (a.run != "" || a.canceling || a.closing || a.stopped || a.thread.State == "waiting") {
				return nil, text("thread is busy")
			}
			if err = applySettings(&t, in.Model, in.Reasoning, in.Permission); err != nil {
				return nil, err
			}
		}
		if _, err := d.db.Exec(`UPDATE threads SET title=COALESCE(?,title),archived=COALESCE(?,archived),model=?,reasoning=?,permission_mode=? WHERE id=?`, in.Title, in.Archived, t.Model, t.Reasoning, t.Permission, in.ID); err != nil {
			return nil, err
		}
		if a := d.actors[in.ID]; a != nil && !a.stopped && ((in.Archived != nil && *in.Archived) || in.Model != nil || in.Reasoning != nil || in.Permission != nil) {
			a.stopped = true
			close(a.stop)
			_ = d.stateLocked(a, "quiescing")
		}
		return d.thread(in.ID)
	case "thread.timeline":
		return d.timeline(in.ID, in.Before, in.After, in.Limit)
	case "run.send":
		if in.ID == "" || in.ClientMsgID == "" || in.Prompt == "" {
			return nil, text("thread_id, client_msg_id and prompt required")
		}
		return d.send(in.ID, in.ClientMsgID, in.Prompt)
	case "interaction.list":
		d.mu.Lock()
		defer d.mu.Unlock()
		pending := []harness.Object{}
		if a := d.actors[in.ID]; a != nil {
			for _, interaction := range a.interactions {
				pending = append(pending, interaction)
			}
		}
		return pending, nil
	case "run.cancel", "interaction.respond":
		d.mu.Lock()
		defer d.mu.Unlock()
		a := d.actors[in.ID]
		if a == nil || a.stopped || (method == "run.cancel" && a.run == "") {
			return nil, text("no active run")
		}
		if method == "run.cancel" {
			if a.run != in.Run {
				return nil, text("run not active")
			}
			if a.handle == nil {
				d.stopChildLocked(in.ID)
				return harness.Object{"accepted": true, "state": a.thread.State}, nil
			}
			if a.canceling {
				return nil, text("cancellation already pending")
			}
			a.canceling = true
			handle := a.handle
			d.mu.Unlock()
			err := handle.CancelTurn(in.Run)
			d.mu.Lock()
			a.canceling = false
			if a.run == "" {
				select {
				case a.recheck <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return nil, err
			}
			return harness.Object{"accepted": true, "state": a.thread.State}, nil
		}
		if a.delivery != nil && a.delivery.id == in.Interaction {
			return d.respondDeliveryLocked(a, in.Input)
		}
		if a.handle == nil {
			return nil, text("session is not ready")
		}
		interaction, ok := a.interactions[in.Interaction]
		if !ok {
			return nil, text("interaction not pending")
		}
		if in.Input["cancelled"] != true {
			switch harness.StringAt(interaction, "method") {
			case "confirm":
				if _, ok = in.Input["confirmed"].(bool); !ok {
					return nil, text("confirmed boolean required")
				}
			case "form":
				if _, ok = in.Input["answer"].(map[string]any); !ok {
					return nil, text("form answer object required")
				}
			default:
				if _, ok = in.Input["value"].(string); !ok {
					return nil, text("value string required")
				}
			}
		}
		if err := a.handle.RespondInteraction(in.Interaction, in.Input); err != nil {
			return nil, err
		}
		delete(a.interactions, in.Interaction)
		state := "waiting"
		if a.run != "" && len(a.interactions) == 0 && a.waits == 0 {
			state = "running"
		}
		item, err := d.appendLocked(in.ID, a.run, nil, "interaction", harness.Object{"id": in.Interaction, "resolved": true}, state)
		if err == nil {
			err = d.stateLocked(a, state)
		}
		if err == nil && a.run == "" {
			select {
			case a.recheck <- struct{}{}:
			default:
			}
		}
		return harness.Object{"ok": err == nil, "seq": item.Seq}, err
	case "stream.subscribe":
		if c == nil {
			return nil, text("subscription requires a client")
		}
		var filter map[string]bool
		var ids []struct {
			ID    string `json:"thread_id"`
			After *int64 `json:"after_seq"`
		}
		if string(in.Threads) != `"all"` {
			if err := json.Unmarshal(in.Threads, &ids); err != nil {
				return nil, err
			}
			filter = map[string]bool{}
			for _, i := range ids {
				if i.ID == "" || filter[i.ID] || (i.After != nil && *i.After < 0) {
					return nil, text("invalid subscription cursor")
				}
				filter[i.ID] = true
			}
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		replay := []store.Item{}
		more := false
		for _, i := range ids {
			if i.After == nil {
				continue
			}
			page, err := d.timelineLocked(i.ID, 0, i.After, 100)
			if err != nil {
				return nil, err
			}
			items := page["items"].([]store.Item)
			if page["has_more"] == true || len(replay)+len(items) > 100 {
				more = true
				break
			}
			replay = append(replay, items...)
		}
		d.clients[c] = filter
		if more {
			replay = nil
		}
		return harness.Object{"ok": true, "items": replay, "resync_required": more}, nil
	case "diff.get":
		t, err := d.thread(in.ID)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", "-C", t.Cwd, "--no-pager", "diff", "--no-ext-diff", "--no-textconv", "HEAD", "--")
		b, err := cmd.Output()
		if err != nil {
			return nil, err
		}
		names, err := exec.CommandContext(ctx, "git", "-C", t.Cwd, "--no-pager", "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "HEAD", "--").Output()
		if err != nil {
			return nil, err
		}
		paths := []string{}
		if len(names) > 0 {
			paths = strings.Split(strings.TrimSuffix(string(names), "\x00"), "\x00")
		}
		return harness.Object{"diff": string(b), "files": paths}, nil
	case "shell.exec":
		command := strings.TrimSpace(in.Command)
		if command == "" {
			return nil, text("command required")
		}
		cwd := in.Cwd
		if in.ID != "" {
			t, err := d.thread(in.ID)
			if err != nil {
				return nil, err
			}
			cwd = t.Cwd
		}
		if cwd == "" {
			var err error
			if cwd, err = os.Getwd(); err != nil {
				return nil, err
			}
		}
		shell := os.Getenv("SHELL")
		if shell == "" {
			shell = "/bin/sh"
		}
		ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, shell, "-c", command)
		cmd.Dir = cwd
		out, err := cmd.CombinedOutput()
		const maxOut = 64 * 1024
		truncated := false
		if len(out) > maxOut {
			out = out[:maxOut]
			truncated = true
		}
		exitCode := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}
		return harness.Object{
			"command":   command,
			"cwd":       cwd,
			"output":    string(out),
			"exit_code": exitCode,
			"truncated": truncated,
			"timed_out": errors.Is(ctx.Err(), context.DeadlineExceeded),
		}, nil
	default:
		return nil, fmt.Errorf("unknown method %q", method)
	}
}
func (d *Daemon) timeline(id string, before int64, after *int64, limit int) (harness.Object, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.timelineLocked(id, before, after, limit)
}
func (d *Daemon) timelineLocked(id string, before int64, after *int64, limit int) (harness.Object, error) {
	t, err := d.thread(id)
	if err != nil {
		return nil, err
	}
	if before < 0 || (after != nil && (*after < 0 || before != 0)) {
		return nil, errors.New("invalid timeline cursor")
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	q := `SELECT seq,thread_id,run_id,kind,payload_json,created_at FROM timeline_items WHERE thread_id=?`
	args := []any{id}
	switch {
	case after != nil:
		q += " AND seq>? ORDER BY seq ASC"
		args = append(args, *after)
	case before != 0:
		q += " AND seq<? ORDER BY seq DESC"
		args = append(args, before)
	default:
		q += " ORDER BY seq DESC"
	}
	rows, err := d.db.Query(q+" LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []store.Item{}
	for rows.Next() {
		var i store.Item
		var payload string
		if err = rows.Scan(&i.Seq, &i.Thread, &i.Run, &i.Kind, &payload, &i.Created); err != nil {
			return nil, err
		}
		i.Payload = json.RawMessage(payload)
		items = append(items, i)
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	return harness.Object{"items": items, "has_more": more, "latest_seq": t.LastSeq}, rows.Err()
}
