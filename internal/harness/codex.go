package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"kasuri/internal/store"
)

// CodexAdapter launches one `codex app-server` process per thread.
type CodexAdapter struct {
	Command string
	Ledger  ProcessLedger
}

func CodexProfile(ledger ProcessLedger) *CodexAdapter {
	return &CodexAdapter{Command: "codex", Ledger: ledger}
}

func (a *CodexAdapter) Capabilities() Object {
	return Object{
		"name":                "codex",
		"protocol":            "app-server",
		"native_resume":       true,
		"permission_requests": true,
		"mcp_injection":       true,
		"model_selection":     true,
		"reasoning_selection": true,
		"permission_modes":    []string{"default"},
	}
}

type codexSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	input  io.WriteCloser
	done   chan struct{}
	events chan Event

	writeMu sync.Mutex
	mu      sync.Mutex
	pending map[string]chan codexReply

	native    string
	model     string
	reasoning string
	cwd       string

	run        string
	turnID     string
	turnReady  chan struct{}
	cancelling bool
	lastError  string
	approvals  map[string]codexApproval

	tools     map[string]Object
	texts     map[string]*strings.Builder
	textOrder []string
}

type codexReply struct {
	result Object
	err    error
}

type codexRPCError struct {
	Code    int
	Message string
}

func (e *codexRPCError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("Codex RPC error %d", e.Code)
	}
	return fmt.Sprintf("Codex RPC error %d: %s", e.Code, e.Message)
}

type codexFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  Object          `json:"params"`
	Result  Object          `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type codexApproval struct {
	requestID json.RawMessage
	method    string
	params    Object
}

func codexIDKey(raw json.RawMessage) string {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return "s:" + s
	}
	return "r:" + strings.TrimSpace(string(raw))
}

func codexAnyIDKey(v any) string {
	b, _ := json.Marshal(v)
	return codexIDKey(b)
}

func codexEnv(t store.Thread) ([]string, error) {
	env := make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "KASURI_HOME", "KASURI_MCP_TOKEN", "KASURI_MCP_SESSION_ID":
			continue
		}
		env = append(env, entry)
	}
	if t.Token == "" {
		return env, nil
	}
	if t.MCPDir == "" {
		return nil, errors.New("Codex MCP directory required")
	}
	return append(env,
		"KASURI_HOME="+filepath.Dir(t.MCPDir),
		"KASURI_MCP_TOKEN="+t.Token,
		"KASURI_MCP_SESSION_ID="+t.ID,
	), nil
}

func codexServerName(threadID string) string {
	var b strings.Builder
	b.WriteString("kasuri_")
	for _, r := range threadID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func codexMCPConfig(t store.Thread) (Object, error) {
	if t.MCPDir == "" {
		return nil, errors.New("Codex MCP directory required")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return Object{
		"mcp_servers": Object{
			codexServerName(t.ID): Object{
				"command":  exe,
				"args":     []string{"mcp-bridge"},
				"env_vars": []string{"KASURI_HOME", "KASURI_MCP_TOKEN", "KASURI_MCP_SESSION_ID"},
			},
		},
		// Keep the session token out of commands spawned by the model's shell tool.
		// The MCP server reads env_vars from the app-server environment before this policy applies.
		"shell_environment_policy": Object{"set": Object{"KASURI_MCP_TOKEN": ""}},
	}, nil
}

func (a *CodexAdapter) spawn(parent context.Context, cwd, owner string, env []string) (*codexSession, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	command := a.Command
	if command == "" {
		command = "codex"
	}
	cmd := exec.Command(command, "app-server")
	cmd.Dir = cwd
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		cancel()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		cancel()
		return nil, err
	}
	forget, err := a.Ledger.Register(owner, cmd)
	if err != nil {
		cancel()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		in.Close()
		out.Close()
		cmd.Wait()
		return nil, err
	}
	s := &codexSession{
		ctx: ctx, cancel: cancel, input: in, done: make(chan struct{}), events: make(chan Event, 32),
		pending: map[string]chan codexReply{}, approvals: map[string]codexApproval{},
		tools: map[string]Object{}, texts: map[string]*strings.Builder{}, cwd: cwd,
	}
	go func() {
		defer close(s.done)
		defer forget()
		defer close(s.events)
		killed := make(chan struct{})
		go func() {
			<-ctx.Done()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			in.Close()
			out.Close()
			close(killed)
		}()
		s.read(out)
		cancel()
		<-killed
		cmd.Wait()
	}()
	return s, nil
}

func (a *CodexAdapter) OpenSession(parent context.Context, t store.Thread) (SessionHandle, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if t.Permission != "" && t.Permission != "default" {
		return nil, fmt.Errorf("Codex cannot enforce permission mode %q", t.Permission)
	}
	env, err := codexEnv(t)
	if err != nil {
		return nil, err
	}
	s, err := a.spawn(parent, t.Cwd, "thread:"+t.ID, env)
	if err != nil {
		return nil, err
	}
	s.model, s.reasoning = t.Model, t.Reasoning
	startup, stop := context.WithTimeout(s.ctx, 15*time.Second)
	defer stop()
	if err = s.handshake(startup); err != nil {
		s.Close()
		return nil, err
	}
	if err = s.startThread(startup, t); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *codexSession) handshake(ctx context.Context) error {
	init, err := s.call(ctx, "initialize", Object{"clientInfo": Object{"name": "kasuri", "version": "0.1.0"}})
	if err != nil {
		return fmt.Errorf("Codex initialize failed: %w", err)
	}
	if len(init) == 0 || StringAt(init, "codexHome") == "" {
		return errors.New("invalid Codex initialize response")
	}
	if err = s.write(Object{"method": "initialized"}); err != nil {
		return err
	}
	return nil
}

func (s *codexSession) startThread(ctx context.Context, t store.Thread) error {
	params := Object{"cwd": t.Cwd, "approvalsReviewer": "user"}
	if t.Model != "" {
		params["model"] = t.Model
	}
	if t.Token != "" {
		config, err := codexMCPConfig(t)
		if err != nil {
			return err
		}
		params["config"] = config
	}
	method := "thread/start"
	if t.Native != "" {
		method = "thread/resume"
		params["threadId"] = t.Native
		params["excludeTurns"] = true
	}
	result, err := s.call(ctx, method, params)
	if err != nil {
		if method == "thread/resume" {
			var rpc *codexRPCError
			if errors.As(err, &rpc) && codexMissingThread(rpc) {
				return fmt.Errorf("%w: %s", ErrUnrecoverableResume, rpc.Message)
			}
		}
		return fmt.Errorf("Codex %s failed: %w", method, err)
	}
	id := StringAt(ObjectAt(result, "thread"), "id")
	if id == "" || (t.Native != "" && id != t.Native) {
		return errors.New("invalid Codex thread ID")
	}
	s.mu.Lock()
	s.native = id
	s.mu.Unlock()
	return nil
}

func codexMissingThread(err *codexRPCError) bool {
	if err.Code == -32601 {
		return true
	}
	message := strings.ToLower(err.Message)
	for _, marker := range []string{"no rollout found", "thread not found", "session not found", "no such thread", "unknown thread", "thread does not exist", "could not find thread", "failed to load thread"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func (a *CodexAdapter) Models(ctx context.Context, cwd string) ([]ModelChoice, error) {
	env, err := codexEnv(store.Thread{})
	if err != nil {
		return nil, err
	}
	s, err := a.spawn(ctx, cwd, "models:"+uuid.NewString(), env)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	startup, stop := context.WithTimeout(ctx, 15*time.Second)
	err = s.handshake(startup)
	stop()
	if err != nil {
		return nil, err
	}
	choices := []ModelChoice{}
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < 20; page++ {
		params := Object{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		result, err := s.call(ctx, "model/list", params)
		if err != nil {
			return nil, fmt.Errorf("Codex model/list failed: %w", err)
		}
		data, _ := result["data"].([]any)
		for _, v := range data {
			m, _ := v.(Object)
			if m == nil || m["hidden"] == true {
				continue
			}
			id := StringAt(m, "id")
			if id == "" {
				id = StringAt(m, "model")
			}
			if id == "" {
				continue
			}
			name := StringAt(m, "displayName")
			if name == "" {
				name = id
			}
			choice := ModelChoice{ID: id, Name: name}
			if efforts, ok := m["supportedReasoningEfforts"].([]any); ok {
				for _, raw := range efforts {
					option, _ := raw.(Object)
					if effort := StringAt(option, "reasoningEffort"); effort != "" {
						choice.Reasoning = append(choice.Reasoning, effort)
					}
				}
			}
			choice.SupportsReasoning = len(choice.Reasoning) > 0
			choices = append(choices, choice)
		}
		next := StringAt(result, "nextCursor")
		if next == "" {
			return choices, nil
		}
		if next == cursor || seen[next] {
			return nil, errors.New("Codex model/list repeated cursor")
		}
		seen[next] = true
		cursor = next
	}
	return nil, errors.New("Codex model/list exceeded page limit")
}

func (s *codexSession) write(m Object) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, ok := m["jsonrpc"]; !ok {
		m["jsonrpc"] = "2.0"
	}
	return json.NewEncoder(s.input).Encode(m)
}

func (s *codexSession) call(ctx context.Context, method string, params Object) (Object, error) {
	id := uuid.NewString()
	key := "s:" + id
	ch := make(chan codexReply, 1)
	s.mu.Lock()
	s.pending[key] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.pending[key] == ch {
			delete(s.pending, key)
		}
		s.mu.Unlock()
	}()
	if err := s.write(Object{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case reply := <-ch:
		if reply.err != nil {
			return nil, reply.err
		}
		if reply.result == nil {
			return Object{}, nil
		}
		return reply.result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, errors.New("Codex disconnected")
	}
}

func (s *codexSession) NativeSessionID() string { return s.native }
func (s *codexSession) Events() <-chan Event    { return s.events }

func (s *codexSession) Close() {
	s.cancel()
	<-s.done
}

func (s *codexSession) SendTurn(run, prompt string) error {
	s.mu.Lock()
	if s.native == "" {
		s.mu.Unlock()
		return errors.New("Codex thread is not ready")
	}
	if s.run != "" {
		s.mu.Unlock()
		return errors.New("Codex turn already active")
	}
	ready := make(chan struct{})
	s.run = run
	s.turnID = ""
	s.cancelling = false
	s.lastError = ""
	s.turnReady = ready
	s.tools = map[string]Object{}
	s.texts = map[string]*strings.Builder{}
	s.textOrder = nil
	model, reasoning, native := s.model, s.reasoning, s.native
	s.mu.Unlock()
	params := Object{
		"threadId":            native,
		"input":               []Object{{"type": "text", "text": prompt}},
		"clientUserMessageId": run,
	}
	if model != "" {
		params["model"] = model
	}
	if reasoning != "" {
		params["effort"] = reasoning
	}
	result, err := s.call(s.ctx, "turn/start", params)
	if err != nil {
		s.mu.Lock()
		if s.run == run {
			s.run, s.turnID, s.cancelling, s.lastError = "", "", false, ""
		}
		if s.turnReady == ready {
			close(s.turnReady)
			s.turnReady = nil
		}
		s.mu.Unlock()
		return err
	}
	id := StringAt(ObjectAt(result, "turn"), "id")
	if id == "" {
		s.mu.Lock()
		if s.run == run {
			s.run, s.turnID, s.cancelling = "", "", false
		}
		if s.turnReady == ready {
			close(s.turnReady)
			s.turnReady = nil
		}
		s.mu.Unlock()
		return errors.New("Codex turn/start returned no turn ID")
	}
	s.mu.Lock()
	if s.run == run {
		if s.turnID == "" {
			s.turnID = id
		}
		if s.turnReady == ready {
			close(s.turnReady)
			s.turnReady = nil
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *codexSession) CancelTurn(run string) error {
	s.mu.Lock()
	if s.run == "" || s.run != run {
		s.mu.Unlock()
		return errors.New("Codex turn not active")
	}
	ready := s.turnReady
	s.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-s.ctx.Done():
			return errors.New("Codex disconnected")
		}
	}
	s.mu.Lock()
	if s.run != run {
		s.mu.Unlock()
		return errors.New("Codex turn not active")
	}
	turnID := s.turnID
	s.cancelling = true
	s.mu.Unlock()
	s.denyAllApprovals(true, "cancelled")
	if turnID == "" {
		s.mu.Lock()
		if s.run == run {
			s.cancelling = false
		}
		s.mu.Unlock()
		return errors.New("Codex turn has no active ID")
	}
	if _, err := s.call(s.ctx, "turn/interrupt", Object{"threadId": s.native, "turnId": turnID}); err != nil {
		s.mu.Lock()
		if s.run == run {
			s.cancelling = false
		}
		s.mu.Unlock()
		return fmt.Errorf("Codex turn/interrupt failed: %w", err)
	}
	return nil
}
