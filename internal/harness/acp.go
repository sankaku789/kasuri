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

// ACPAdapter is a launch profile. No process or credentials are shared between sessions.
type ACPAdapter struct {
	Name, Command string
	Args          []string
	MCP           bool
	Ledger        ProcessLedger
}

func OpenCodeProfile(ledger ProcessLedger) *ACPAdapter {
	return &ACPAdapter{Name: "opencode", Command: "opencode", Args: []string{"acp"}, MCP: true, Ledger: ledger}
}

func (a *ACPAdapter) Capabilities() Object {
	modes := []string{"default"}
	if a.Name == "opencode" {
		modes = append(modes, "read_only", "no_tools")
	}
	return Object{"name": a.Name, "protocol": "acp", "native_resume": true, "permission_requests": true, "mcp_injection": a.MCP, "model_selection": true, "reasoning_selection": true, "permission_modes": modes}
}

type acpSession struct {
	ctx           context.Context
	cancel        context.CancelFunc
	input         io.WriteCloser
	done          chan struct{}
	events        chan Event
	replies       chan acpFrame
	writeMu       sync.Mutex
	native        string
	options       Object
	restricted    bool
	mu            sync.Mutex
	run, promptID string
	startupID     string
	cancelling    bool
	permissions   map[string]acpPermission
	// Only the reader touches streamed content.
	text  strings.Builder
	tools map[string]Object
}

type acpFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  Object          `json:"params"`
	Result  Object          `json:"result"`
	Error   *struct {
		Code    int
		Message string
	} `json:"error"`
}

func (a *ACPAdapter) OpenSession(parent context.Context, t store.Thread) (SessionHandle, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.Command(a.Command, a.Args...)
	cmd.Dir = t.Cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	restricted := t.Permission == "no_tools" || t.Permission == "read_only"
	if restricted {
		if a.Name != "opencode" || t.Token != "" {
			cancel()
			return nil, errors.New("ACP profile cannot enforce restricted permissions")
		}
		rules := []Object{{"action": "*", "resource": "*", "effect": "deny"}}
		if t.Permission == "read_only" {
			for _, action := range []string{"read", "grep", "glob"} {
				rules = append(rules, Object{"action": action, "resource": "*", "effect": "allow"})
			}
		}
		config, err := json.Marshal(Object{"permissions": rules})
		if err != nil {
			cancel()
			return nil, err
		}
		cmd.Env = append(os.Environ(), "OPENCODE_CONFIG_CONTENT="+string(config))
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		in.Close()
		out.Close()
		return nil, err
	}
	forget, err := a.Ledger.Register("thread:"+t.ID, cmd)
	if err != nil {
		cancel()
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
		return nil, err
	}
	s := &acpSession{ctx: ctx, cancel: cancel, input: in, done: make(chan struct{}), events: make(chan Event, 32), replies: make(chan acpFrame, 1), permissions: map[string]acpPermission{}, tools: map[string]Object{}, restricted: restricted}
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
	startup, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	if err = s.initialize(startup, t, a); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *acpSession) write(m Object) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	m["jsonrpc"] = "2.0"
	return json.NewEncoder(s.input).Encode(m)
}

// Startup requests are sequential. session/load replay is consumed by read, not
// forwarded to the actor: the durable timeline already contains that history.
func (s *acpSession) call(ctx context.Context, method string, params Object) (Object, error) {
	id := uuid.NewString()
	s.mu.Lock()
	s.startupID = id
	s.mu.Unlock()
	if err := s.write(Object{"id": id, "method": method, "params": params}); err != nil {
		return nil, err
	}
	select {
	case r := <-s.replies:
		if r.Error != nil {
			if method == "session/load" && (r.Error.Code == -32601 || strings.Contains(strings.ToLower(r.Error.Message), "session not found")) {
				return nil, ErrUnrecoverableResume
			}
			// Never persist a server error that might echo MCP credentials.
			return nil, fmt.Errorf("ACP %s failed (%d)", method, r.Error.Code)
		}
		if r.Result == nil {
			return nil, fmt.Errorf("invalid ACP %s response", method)
		}
		return r.Result, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("ACP %s: %w", method, ctx.Err())
	}
}

func (s *acpSession) initialize(ctx context.Context, t store.Thread, profile *ACPAdapter) error {
	init, err := s.call(ctx, "initialize", Object{"protocolVersion": 1, "clientCapabilities": Object{}, "clientInfo": Object{"name": "kasuri", "version": "0.1.0"}})
	if err != nil {
		return err
	}
	if init["protocolVersion"] != float64(1) {
		return errors.New("unsupported ACP protocol version")
	}
	servers := []Object{}
	if profile.Name == "opencode" && !strings.HasPrefix(StringAt(ObjectAt(init, "agentInfo"), "version"), "2.") {
		return errors.New("OpenCode v2 is required")
	}
	if profile.MCP && t.Token != "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		servers = append(servers, Object{"name": "kasuri-" + t.ID, "command": exe, "args": []string{"mcp-bridge"}, "env": []Object{{"name": "KASURI_HOME", "value": filepath.Dir(t.MCPDir)}, {"name": "KASURI_MCP_TOKEN", "value": t.Token}}})
	}
	params := Object{"cwd": t.Cwd, "mcpServers": servers}
	method := "session/new"
	if t.Native != "" {
		if ObjectAt(init, "agentCapabilities")["loadSession"] != true {
			return ErrUnrecoverableResume
		}
		method = "session/load"
		params["sessionId"] = t.Native
	}
	opts, err := s.call(ctx, method, params)
	if err != nil {
		return err
	}
	id := StringAt(opts, "sessionId")
	if t.Native != "" && id == "" {
		id = t.Native
	}
	if id == "" || (t.Native != "" && id != t.Native) {
		return errors.New("invalid ACP session ID")
	}
	s.mu.Lock()
	s.native = id
	s.mu.Unlock()
	s.options = opts
	for _, setting := range []struct{ category, value string }{{"model", t.Model}, {"thought_level", t.Reasoning}} {
		if setting.value == "" {
			continue
		}
		option := configOption(s.options, setting.category)
		if option == nil && setting.category == "model" && ObjectAt(opts, "models") != nil {
			if _, err = s.call(ctx, "session/set_model", Object{"sessionId": id, "modelId": setting.value}); err != nil {
				return err
			}
			continue
		}
		if option == nil {
			return fmt.Errorf("ACP agent does not offer %s selection", setting.category)
		}
		if option["currentValue"] == setting.value {
			continue
		}
		s.options, err = s.call(ctx, "session/set_config_option", Object{"sessionId": id, "configId": option["id"], "value": setting.value})
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *acpSession) NativeSessionID() string { return s.native }
func (s *acpSession) Events() <-chan Event    { return s.events }
func (s *acpSession) Close()                  { s.cancel(); <-s.done }
func (s *acpSession) SendTurn(run, prompt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.promptID != "" {
		return errors.New("ACP prompt already active")
	}
	s.cancelling = false
	s.run, s.promptID = run, uuid.NewString()
	return s.write(Object{"id": s.promptID, "method": "session/prompt", "params": Object{"sessionId": s.native, "prompt": []Object{{"type": "text", "text": prompt}}}})
}
func (s *acpSession) CancelTurn(run string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.promptID == "" || s.run != run {
		return errors.New("ACP prompt not active")
	}

	if err := s.write(Object{"method": "session/cancel", "params": Object{"sessionId": s.native}}); err != nil {
		return err
	}
	s.cancelling = true
	for _, p := range s.permissions {
		if err := s.answer(p, false, true); err != nil {
			return err
		}
	}
	return nil
}
