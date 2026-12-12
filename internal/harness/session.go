package harness

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kasuri/internal/store"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const MaxFrame = 16 << 20

var ErrUnrecoverableResume = errors.New("native session cannot be resumed")

type Object = map[string]any

type Event struct {
	Kind string
	Data Object
}
type SessionHandle interface {
	NativeSessionID() string
	SendTurn(string, string) error
	CancelTurn(string) error
	RespondInteraction(string, Object) error
	Events() <-chan Event
	Close()
}
type ProviderAdapter interface {
	OpenSession(context.Context, store.Thread) (SessionHandle, error)
	Capabilities() Object
}

type PiAdapter struct {
	Command string
	Ledger  ProcessLedger
}

func (p PiAdapter) Capabilities() Object {
	return Object{"name": "pi", "native_resume": true, "extension_ui": true, "mcp_injection": true, "model_selection": true, "reasoning_selection": true, "permission_modes": []string{"default", "read_only", "no_tools"}}
}

type PiSession struct {
	native    string
	input     io.WriteCloser
	cmd       *exec.Cmd
	events    chan Event
	done      chan struct{}
	cancel    context.CancelFunc
	closeOnce sync.Once
	writeMu   sync.Mutex
	queries   sync.Map
}

func NDJSON(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), MaxFrame)
	return s
}
func StringAt(m Object, key string) string { s, _ := m[key].(string); return s }
func ObjectAt(m Object, key string) Object { o, _ := m[key].(map[string]any); return o }

func (a PiAdapter) OpenSession(parent context.Context, t store.Thread) (SessionHandle, error) {
	ctx, cancel := context.WithCancel(parent)
	args := []string{"--mode", "rpc"}
	if t.Model != "" {
		if strings.HasPrefix(t.Model, "-") {
			cancel()
			return nil, errors.New("invalid Pi model")
		}
		args = append(args, "--model", t.Model)
	}
	if t.Reasoning != "" {
		args = append(args, "--thinking", t.Reasoning)
	}
	if t.Permission != "default" && t.Token != "" {
		cancel()
		return nil, errors.New("restricted Pi sessions cannot receive MCP credentials")
	}
	if t.Permission == "read_only" {
		args = append(args, "--tools", "read,grep,find,ls", "--no-mcp", "--no-extensions")
	}
	if t.Permission == "no_tools" {
		args = append(args, "--no-tools", "--no-mcp", "--no-extensions")
	}
	if t.Native != "" {
		if _, err := os.Stat(t.Native); err != nil {
			cancel()
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w: %v", ErrUnrecoverableResume, err)
			}
			return nil, fmt.Errorf("native session unavailable: %w", err)
		}
		args = append(args, "--session", t.Native)
	}
	var env []string
	if t.Token != "" {
		exe, err := os.Executable()
		if err != nil {
			cancel()
			return nil, err
		}
		args = append(args, "--extension", t.MCPDir)
		env = append(os.Environ(), "KASURI_HOME="+filepath.Dir(t.MCPDir), "KASURI_MCP_TOKEN="+t.Token, "KASURI_MCP_BIN="+exe)
	}
	cmd := exec.Command(a.Command, args...)
	cmd.Env = env
	cmd.Dir = t.Cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = os.Stderr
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
	forget, err := a.Ledger.Register("thread:"+t.ID, cmd)
	if err != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		in.Close()
		out.Close()
		cmd.Wait()
		cancel()
		return nil, err
	}
	p := &PiSession{cmd: cmd, input: in, events: make(chan Event, 32), done: make(chan struct{}), cancel: cancel}
	ready := make(chan Event, 1)
	go func() {
		defer close(p.events)
		defer close(p.done)
		defer forget()
		s := NDJSON(out)
		for s.Scan() {
			var m Object
			if json.Unmarshal(s.Bytes(), &m) != nil {
				continue
			}
			if StringAt(m, "id") == "kasuri-init" && StringAt(m, "type") == "response" {
				select {
				case ready <- Event{Data: m}:
				case <-ctx.Done():
				}
				continue
			}
			if StringAt(m, "type") == "response" {
				if v, ok := p.queries.LoadAndDelete(StringAt(m, "id")); ok {
					v.(chan Object) <- m
					continue
				}
			}
			for _, event := range normalizePi(m) {
				select {
				case p.events <- event:
				case <-ctx.Done():
					out.Close()
					cmd.Wait()
					return
				}
			}
		}
		out.Close()
		cmd.Wait()
	}()
	if err = p.write(Object{"type": "get_state", "id": "kasuri-init"}); err != nil {
		p.Close()
		return nil, err
	}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case r := <-ready:
		if r.Data["success"] != true {
			p.Close()
			return nil, fmt.Errorf("Pi get_state: %s", StringAt(r.Data, "error"))
		}
		p.native = StringAt(ObjectAt(r.Data, "data"), "sessionFile")
		if p.native == "" {
			p.Close()
			return nil, errors.New("Pi did not provide a session file")
		}
		return p, nil
	case <-p.done:
		p.Close()
		return nil, errors.New("Pi exited during startup")
	case <-ctx.Done():
		p.Close()
		return nil, ctx.Err()
	case <-timer.C:
		p.Close()
		return nil, errors.New("Pi startup timed out")
	}
}
func normalizePi(m Object) []Event {
	switch StringAt(m, "type") {
	case "message_update":
		a := ObjectAt(m, "assistantMessageEvent")
		switch StringAt(a, "type") {
		case "text_delta", "thinking_delta":
			return []Event{{"delta", a}}
		}
	case "message_end":
		a := ObjectAt(m, "message")
		if StringAt(a, "role") == "assistant" {
			return []Event{{"assistant_message", a}}
		}
	case "tool_execution_start":
		return []Event{{"tool_call", m}}
	case "tool_execution_end":
		return []Event{{"tool_result", m}}
	case "agent_end":
		messages, _ := m["messages"].([]any)
		for i := len(messages) - 1; i >= 0; i-- {
			a, _ := messages[i].(map[string]any)
			if StringAt(a, "role") == "assistant" {
				if reason := StringAt(a, "stopReason"); reason == "error" || reason == "aborted" {
					return []Event{{"turn_failed", Object{"error": StringAt(a, "errorMessage"), "reason": reason}}}
				}
				break
			}
		}
		return []Event{{"turn_completed", Object{}}}
	case "response":
		switch StringAt(m, "command") {
		case "prompt":
			if m["success"] != true {
				return []Event{{"turn_failed", m}}
			}
			if StringAt(ObjectAt(m, "data"), "disposition") == "handled" {
				return []Event{{"turn_completed", Object{}}}
			}
		case "abort":
			return []Event{{"cancel_ack", m}}
		}
	case "extension_ui_request":
		if StringAt(m, "method") == "setStatus" && StringAt(m, "statusKey") == "kasuri-background" {
			if n, err := strconv.Atoi(StringAt(m, "statusText")); err == nil && n >= 0 {
				return []Event{{"background", Object{"count": n}}}
			}
			return nil
		}
		switch StringAt(m, "method") {
		case "confirm", "select", "input", "editor":
			return []Event{{"interaction", m}}
		default:
			if m["isSafetyCritical"] == true {
				return []Event{{"unsupported_interaction", m}}
			}
			return []Event{{"notice", m}}
		}
	}
	return nil
}
func (p *PiSession) write(m Object) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return json.NewEncoder(p.input).Encode(m)
}
func (p *PiSession) NativeSessionID() string { return p.native }
func (p *PiSession) Events() <-chan Event    { return p.events }
func (p *PiSession) SendTurn(run, prompt string) error {
	return p.write(Object{"id": run, "type": "prompt", "message": prompt})
}
func (p *PiSession) CancelTurn(_ string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := p.Query(ctx, "abort")
	return err
}
func (p *PiSession) RespondInteraction(id string, input Object) error {
	m := Object{"type": "extension_ui_response", "id": id}
	for _, key := range []string{"confirmed", "value", "cancelled"} {
		if v, ok := input[key]; ok {
			m[key] = v
		}
	}
	return p.write(m)
}
func (p *PiSession) Close() {
	p.closeOnce.Do(func() {
		p.cancel()
		p.input.Close()
		select {
		case <-p.done:
			return
		default:
		}
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			<-p.done
		}
	})
}
