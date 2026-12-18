package daemon

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kasuri/internal/harness"
	"kasuri/internal/store"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

//go:embed pi-mcp.mjs
var piMCP []byte

const maxActive = 8
const maxDepth = 2
const maxMessages = 4

func writeMCPFile(dir string) (string, error) {
	f, err := os.CreateTemp(dir, "pi-mcp-*.mjs")
	if err != nil {
		return "", err
	}
	_, err = f.Write(piMCP)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Input       harness.Object `json:"inputSchema"`
}

func schema(properties harness.Object, required ...string) harness.Object {
	s := harness.Object{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var str = harness.Object{"type": "string", "minLength": 1}
var mcpTools = []mcpTool{
	{"list_harnesses", "List available harnesses and capabilities.", schema(harness.Object{})},
	{"list_models", "List configured model IDs for a target harness in the current workspace. Use the exact id returned by list_models for delegate_task. Reasoning support is reported when available.", schema(harness.Object{"harness": str}, "harness")},
	{"list_threads", "List threads on this daemon.", schema(harness.Object{"include_archived": harness.Object{"type": "boolean"}})},
	{"delegate_task", "Start a subordinate session in the same directory. Inherits parent permissions across harnesses. Use read_only for inspection or no_tools for text only; never request broader permissions. Cross-harness model and reasoning are not inherited. Use list_models for exact model IDs.", schema(harness.Object{"harness": str, "prompt": str, "cwd": str, "model": str, "reasoning": harness.Object{"enum": codexReasoningLevels}, "permission_mode": harness.Object{"enum": []string{"default", "read_only", "no_tools"}}, "handoff": schema(harness.Object{"goal": str, "summary": str, "workspace_refs": harness.Object{"type": "array", "items": str}}, "goal", "summary")}, "prompt", "handoff")},
	{"send_message", "Send a bounded prompt to another thread. A different permission context needs user approval.", schema(harness.Object{"target_thread_id": str, "message": str}, "target_thread_id", "message")},
	{"wait_threads", "Wait for any or all listed threads, with cycle detection.", schema(harness.Object{"target_thread_ids": harness.Object{"type": "array", "items": str, "minItems": 1, "maxItems": maxActive}, "mode": harness.Object{"enum": []string{"all", "any"}}, "timeout_sec": harness.Object{"type": "integer", "minimum": 1, "maximum": 120}}, "target_thread_ids", "mode")},
	{"get_thread_result", "Read a thread outcome and archive completed direct children.", schema(harness.Object{"target_thread_id": str, "include_tail_items": harness.Object{"type": "boolean"}}, "target_thread_id")},
	{"stop_thread", "Stop and archive a descendant.", schema(harness.Object{"target_thread_id": str}, "target_thread_id")},
}

type mcpInput struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	Args      struct {
		Target          string   `json:"target_thread_id"`
		Targets         []string `json:"target_thread_ids"`
		Timeout         *int     `json:"timeout_sec"`
		IncludeTail     bool     `json:"include_tail_items"`
		IncludeArchived bool     `json:"include_archived"`
		Harness         string   `json:"harness"`
		Mode            string   `json:"mode"`
		Message         string   `json:"message"`
		Prompt          string   `json:"prompt"`
		Cwd             string   `json:"cwd"`
		Model           *string  `json:"model"`
		Reasoning       *string  `json:"reasoning"`
		Permission      *string  `json:"permission_mode"`
		Handoff         struct {
			Goal    string   `json:"goal"`
			Summary string   `json:"summary"`
			Refs    []string `json:"workspace_refs"`
		} `json:"handoff"`
	} `json:"arguments"`
}

func (d *Daemon) mcp(p json.RawMessage) (any, error) {
	var in mcpInput
	decoder := json.NewDecoder(bytes.NewReader(p))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		return nil, errors.New("invalid tool arguments")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var a *SessionActor
	for _, actor := range d.actors {
		if actor.token != "" && subtle.ConstantTimeCompare([]byte(in.Token), []byte(actor.token)) == 1 {
			a = actor
		}
	}
	if a == nil || a.closing || a.stopped || a.run == "" {
		return nil, errors.New("invalid or inactive session token")
	}
	switch a.thread.Harness {
	case "opencode":
		if a.mcpNative == "" || a.mcpNative != in.SessionID {
			return nil, errors.New("invalid or inactive session token")
		}
	case "codex":
		if in.SessionID == "" || in.SessionID != a.thread.ID {
			return nil, errors.New("invalid or inactive session token")
		}
	}
	caller := a.thread

	switch in.Name {
	case "list_harnesses":
		list := []harness.Object{}
		for _, adapter := range d.adapters {
			list = append(list, adapter.Capabilities())
		}
		return list, nil
	case "list_models":
		target := in.Args.Harness
		adapter := d.adapters[target]
		if adapter == nil {
			return nil, errors.New("unknown target harness")
		}
		run := a.run
		d.mu.Unlock()
		ctx, cancel := context.WithTimeout(d.ctx, 25*time.Second)
		choices, err := d.modelChoices(ctx, target, caller.Cwd)
		cancel()
		d.mu.Lock()
		if d.actors[caller.ID] != a || a.run != run || a.token != in.Token || a.closing || a.stopped {
			return nil, errors.New("model discovery caller no longer active")
		}
		if err != nil {
			return nil, err
		}
		return harness.Object{"harness": target, "models": choices, "permission_modes": adapter.Capabilities()["permission_modes"]}, nil
	case "list_threads":
		rows, err := d.db.Query(`SELECT `+store.Columns+` FROM threads WHERE archived=0 OR ? ORDER BY last_seq DESC,id`, in.Args.IncludeArchived)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		threads := []store.Thread{}
		for rows.Next() {
			t, err := store.ReadThread(rows)
			if err != nil {
				return nil, err
			}
			threads = append(threads, t)
		}
		return threads, rows.Err()
	case "delegate_task":
		target := in.Args.Harness
		if target == "" {
			target = caller.Harness
		}
		if d.adapters[target] == nil {
			return nil, errors.New("unknown target harness")
		}
		model, reasoning, permission := caller.Model, caller.Reasoning, caller.Permission
		if target != caller.Harness {
			// Model IDs and reasoning levels are provider-specific, permissions are not.
			model, reasoning = "", ""
		}
		if in.Args.Cwd != "" {
			requested := in.Args.Cwd
			if !filepath.IsAbs(requested) {
				requested = filepath.Join(caller.Cwd, requested)
			}
			if filepath.Clean(requested) != caller.Cwd {
				return nil, errors.New("delegation must remain in the caller's working directory")
			}
		}
		if permissionRank(permission) < 0 || (in.Args.Permission != nil && permissionRank(*in.Args.Permission) > permissionRank(permission)) {
			return nil, errors.New("requested delegation exceeds the permission ceiling")
		}
		settings := store.Thread{Harness: target, Model: model, Reasoning: reasoning, Permission: permission}
		if err := applySettings(&settings, in.Args.Model, in.Args.Reasoning, in.Args.Permission); err != nil {
			return nil, err
		}
		if caller.Depth >= maxDepth || len(d.actors) >= maxActive {
			return nil, errors.New("delegation limit reached")
		}
		if in.Args.Prompt == "" || in.Args.Handoff.Goal == "" || in.Args.Handoff.Summary == "" {
			return nil, errors.New("prompt, handoff goal and summary are required")
		}
		id := uuid.NewString()
		if _, err := d.db.Exec(`INSERT INTO threads(id,harness,cwd,title,parent_id,depth,model,reasoning,permission_mode) VALUES(?,?,?,?,?,?,?,?,?)`, id, target, caller.Cwd, "Delegated "+target, caller.ID, caller.Depth+1, settings.Model, settings.Reasoning, settings.Permission); err != nil {
			return nil, err
		}
		prompt := fmt.Sprintf("Goal: %s\nSummary: %s\nWorkspace references: %s\n\n%s", in.Args.Handoff.Goal, in.Args.Handoff.Summary, strings.Join(in.Args.Handoff.Refs, ", "), in.Args.Prompt)
		result, err := d.sendWithHopLocked(id, uuid.NewString(), prompt, a.hop)
		if err != nil {
			_, _ = d.db.Exec(`UPDATE threads SET archived=1 WHERE id=?`, id)
			return nil, err
		}
		result["child_thread_id"] = id
		result["permission_mode"] = settings.Permission
		return result, nil
	case "send_message":
		t, err := d.thread(in.Args.Target)
		if err != nil {
			return nil, err
		}
		if t.Archived || t.ID == caller.ID {
			return nil, errors.New("invalid message target")
		}
		if in.Args.Message == "" {
			return nil, errors.New("message required")
		}
		if a.hop >= maxMessageHops {
			return nil, errors.New("message hop limit reached")
		}
		if t.Permission == "no_tools" || (t.Parent == caller.ID && t.Harness == caller.Harness && t.Cwd == caller.Cwd && t.Permission == caller.Permission) {
			return d.deliverLocked(a, t, in.Args.Message)
		}
		return d.requestDeliveryLocked(a, t, in.Args.Message)
	case "wait_threads":
		duration := 2 * time.Minute
		if in.Args.Timeout != nil {
			if *in.Args.Timeout < 1 || *in.Args.Timeout > 120 {
				return nil, errors.New("timeout_sec must be between 1 and 120")
			}
			duration = time.Duration(*in.Args.Timeout) * time.Second
		}
		if len(in.Args.Targets) == 0 || len(in.Args.Targets) > maxActive || !(in.Args.Mode == "all" || in.Args.Mode == "any") {
			return nil, errors.New("invalid wait targets or mode")
		}
		seen := map[string]bool{}
		for _, id := range in.Args.Targets {
			if seen[id] {
				return nil, errors.New("duplicate wait target")
			}
			seen[id] = true
			if _, err := d.thread(id); err != nil {
				return nil, err
			}
			if d.closesWaitCycleLocked(caller.ID, id, map[string]bool{}) {
				return nil, errors.New("cyclic thread wait")
			}
		}
		if a.waits > 0 {
			return nil, errors.New("a wait is already active")
		}
		a.waits++
		a.waitTargets = in.Args.Targets
		if err := d.stateLocked(a, "waiting"); err != nil {
			a.waits--
			a.waitTargets = nil
			return nil, err
		}
		defer func() {
			a.waits--
			a.waitTargets = nil
			if !a.closing && !a.stopped && d.actors[caller.ID] == a {
				if a.run == "" {
					select {
					case a.recheck <- struct{}{}:
					default:
					}
				} else if len(a.interactions) == 0 {
					_ = d.stateLocked(a, "running")
				}
			}
		}()
		timeout := time.NewTimer(duration)
		defer timeout.Stop()
		for {
			if a.stopped || a.closing || a.token != in.Token || a.run == "" {
				return nil, errors.New("caller no longer active")
			}
			finished := []store.Thread{}
			for _, id := range in.Args.Targets {
				t, err := d.thread(id)
				if err != nil {
					return nil, err
				}
				if job := d.actors[id]; job == nil || (job.run == "" && job.thread.State != "waiting") {
					finished = append(finished, t)
				}
			}
			if len(finished) == len(in.Args.Targets) || (in.Args.Mode == "any" && len(finished) > 0) {
				return finished, nil
			}
			wait := d.changed
			d.mu.Unlock()
			var err error
			select {
			case <-wait:
			case <-timeout.C:
				err = errors.New("wait timed out")
			case <-d.ctx.Done():
				err = d.ctx.Err()
			}
			d.mu.Lock()
			if err != nil {
				return nil, err
			}
		}
	case "get_thread_result":
		t, err := d.thread(in.Args.Target)
		if err != nil {
			return nil, err
		}
		if job := d.actors[t.ID]; job != nil && (job.run != "" || job.thread.State == "waiting") {
			return nil, errors.New("child is still active")
		}
		var run string
		err = d.db.QueryRow(`SELECT run_id FROM timeline_items WHERE thread_id=? AND kind='user_message' ORDER BY seq DESC LIMIT 1`, t.ID).Scan(&run)
		if err != nil {
			return nil, err
		}
		out := harness.Object{"state": t.State, "run_id": run}
		for _, kind := range []string{"assistant_message", "status", "error"} {
			var raw string
			err = d.db.QueryRow(`SELECT payload_json FROM timeline_items WHERE thread_id=? AND run_id=? AND kind=? ORDER BY seq DESC LIMIT 1`, t.ID, run, kind).Scan(&raw)
			if err == nil {
				out[kind] = json.RawMessage(raw)
				if kind == "assistant_message" {
					out["final_output"] = assistantText(raw)
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if in.Args.IncludeTail {
			data, err := d.timelineLocked(t.ID, 0, nil, 10)
			if err != nil {
				return nil, err
			}
			out["tail_items"] = data["items"]
		}
		if t.Parent == caller.ID {
			if _, err = d.db.Exec(`UPDATE threads SET handoff_delivered=1,archived=1 WHERE id=?`, t.ID); err != nil {
				return nil, err
			}
			d.stopChildLocked(t.ID)
		}
		return out, nil
	case "stop_thread":
		t, err := d.thread(in.Args.Target)
		if err != nil {
			return nil, err
		}
		if !d.descendantLocked(caller.ID, t) {
			return nil, errors.New("target must be a descendant")
		}
		if _, err = d.db.Exec(`UPDATE threads SET archived=1 WHERE id=?`, t.ID); err != nil {
			return nil, err
		}
		d.stopChildLocked(t.ID)
		return harness.Object{"ok": true}, nil
	default:
		return nil, errors.New("unknown internal MCP tool")
	}
}
func assistantText(payload string) string {
	var data harness.Object
	if json.Unmarshal([]byte(payload), &data) != nil {
		return ""
	}
	if text := harness.StringAt(data, "text"); text != "" {
		return text
	}
	var result strings.Builder
	if blocks, ok := data["content"].([]any); ok {
		for _, block := range blocks {
			if item, ok := block.(map[string]any); ok && harness.StringAt(item, "type") == "text" {
				result.WriteString(harness.StringAt(item, "text"))
			}
		}
	}
	return result.String()
}
func (d *Daemon) closesWaitCycleLocked(caller, target string, visited map[string]bool) bool {
	if caller == target {
		return true
	}
	if visited[target] {
		return false
	}
	visited[target] = true
	if a := d.actors[target]; a != nil && !a.stopped && !a.closing {
		for _, next := range a.waitTargets {
			if d.closesWaitCycleLocked(caller, next, visited) {
				return true
			}
		}
	}
	return false
}
func (d *Daemon) descendantLocked(caller string, t store.Thread) bool {
	for i := 0; i < maxDepth && t.Parent != ""; i++ {
		if t.Parent == caller {
			return true
		}
		parent, err := d.thread(t.Parent)
		if err != nil {
			return false
		}
		t = parent
	}
	return false
}
func (d *Daemon) stopChildLocked(id string) {
	if a := d.actors[id]; a != nil && !a.stopped {
		a.stopped = true
		a.token = ""
		close(a.stop)
		_ = d.stateLocked(a, "quiescing")
	}
}

func mcpBridge(ctx context.Context, dir string, in io.Reader, out io.Writer) error {
	token := os.Getenv("KASURI_MCP_TOKEN")
	if token == "" {
		return errors.New("missing session token")
	}
	scan := harness.NDJSON(in)
	enc := json.NewEncoder(out)
	for scan.Scan() {
		var r struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(scan.Bytes(), &r) != nil {
			continue
		}
		if r.ID == nil {
			continue
		}
		reply := harness.Object{"jsonrpc": "2.0", "id": r.ID}
		switch r.Method {
		case "initialize":
			reply["result"] = harness.Object{"protocolVersion": "2025-03-26", "serverInfo": harness.Object{"name": "kasuri", "version": "0.1.0"}, "capabilities": harness.Object{"tools": harness.Object{}}}
		case "ping":
			reply["result"] = harness.Object{}
		case "tools/list":
			reply["result"] = harness.Object{"tools": mcpTools}
		case "tools/call":
			var req struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
				Meta      struct {
					SessionID string `json:"ai.opencode/sessionID"`
				} `json:"_meta"`
			}
			err := json.Unmarshal(r.Params, &req)
			var result json.RawMessage
			sessionID := req.Meta.SessionID
			if sessionID == "" {
				sessionID = os.Getenv("KASURI_MCP_SESSION_ID")
			}
			if err == nil {
				result, err = callMCP(ctx, dir, token, sessionID, req.Name, req.Arguments)
			}
			message := string(result)
			if err != nil {
				message = err.Error()
			}
			reply["result"] = harness.Object{"isError": err != nil, "content": []harness.Object{{"type": "text", "text": message}}}
		default:
			reply["error"] = harness.Object{"code": -32601, "message": "method not found"}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return scan.Err()
}
func callMCP(ctx context.Context, dir, token, sessionID, name string, args json.RawMessage) (json.RawMessage, error) {
	if name == "" {
		return nil, errors.New("tool name required")
	}
	var dial net.Dialer
	c, err := dial.DialContext(ctx, "unix", filepath.Join(dir, "kasuri.sock"))
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	_ = c.SetDeadline(time.Now().Add(130 * time.Second))
	if err = json.NewEncoder(c).Encode(harness.Object{"jsonrpc": "2.0", "id": 1, "method": "internal.mcp", "params": harness.Object{"token": token, "session_id": sessionID, "name": name, "arguments": args}}); err != nil {
		return nil, err
	}
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err = json.NewDecoder(io.LimitReader(c, harness.MaxFrame)).Decode(&reply); err != nil {
		return nil, err
	}
	if reply.Error != nil {
		return nil, errors.New(reply.Error.Message)
	}
	return reply.Result, nil
}
