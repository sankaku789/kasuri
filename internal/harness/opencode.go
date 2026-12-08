package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kasuri/internal/store"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

type OpenCodeAdapter struct {
	mu      sync.Mutex
	Command string
	Ledger  ProcessLedger
	server  *openCodeServer
	refs    int
}
type openCodeServer struct {
	cmd            *exec.Cmd
	done           chan struct{}
	base, password string
	client         *http.Client
}
type openCodeSession struct {
	adapter *OpenCodeAdapter
	server  *openCodeServer
	id      string
	ctx     context.Context
	cancel  context.CancelFunc
	events  chan Event
	done    chan struct{}
	once    sync.Once
	mcpPath string
}

func (a *OpenCodeAdapter) Capabilities() Object {
	return Object{"name": "opencode", "native_resume": true, "permission_requests": true, "mcp_injection": true, "protocol": "opencode-v2", "model_selection": true, "reasoning_selection": true, "permission_modes": []string{"default", "no_tools"}}
}
func (a *OpenCodeAdapter) acquire(ctx context.Context) (*openCodeServer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.server != nil {
		select {
		case <-a.server.done:
			return nil, errors.New("OpenCode server exited; waiting for outstanding sessions to release")
		default:
			a.refs++
			return a.server, nil
		}
	}
	versionCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	version, err := exec.CommandContext(versionCtx, a.Command, "--version").Output()
	if err != nil {
		return nil, fmt.Errorf("OpenCode version: %w", err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(version)), "opencode v2.") {
		return nil, errors.New("OpenCode v2 is required")
	}
	s := &openCodeServer{done: make(chan struct{}), password: uuid.NewString() + uuid.NewString(), client: &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	s.cmd = exec.Command(a.Command, "serve", "--hostname", "127.0.0.1", "--port", "0")
	s.cmd.Env = append(os.Environ(), "OPENCODE_SERVER_USERNAME=opencode", "OPENCODE_SERVER_PASSWORD="+s.password)
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = s.cmd.Start(); err != nil {
		out.Close()
		return nil, err
	}
	forget, err := a.Ledger.Register("adapter:opencode", s.cmd)
	if err != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		out.Close()
		s.cmd.Wait()
		return nil, err
	}
	ready := make(chan string, 1)
	go func() {
		defer close(s.done)
		defer forget()
		scan := NDJSON(out)
		for scan.Scan() {
			if addr, ok := strings.CutPrefix(scan.Text(), "server listening on http://"); ok {
				select {
				case ready <- strings.TrimSpace(addr):
				default:
				}
			}
		}
		out.Close()
		s.cmd.Wait()
	}()
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case addr := <-ready:
		h, port, e := net.SplitHostPort(addr)
		if e != nil || h != "127.0.0.1" || port == "" {
			s.close()
			return nil, errors.New("invalid OpenCode listen address")
		}
		s.base = "http://" + net.JoinHostPort(h, port)
	case <-s.done:
		return nil, errors.New("OpenCode server exited before listening")
	case <-timer.C:
		s.close()
		return nil, errors.New("OpenCode server startup timed out")
	case <-ctx.Done():
		s.close()
		return nil, ctx.Err()
	}
	a.server = s
	a.refs = 1
	return s, nil
}
func (s *openCodeServer) close() {
	s.client.CloseIdleConnections()
	select {
	case <-s.done:
		return
	default:
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.done
	}
}
func (a *OpenCodeAdapter) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refs--
	if a.refs == 0 {
		a.server.close()
		a.server = nil
	}
}
func (s *openCodeServer) request(ctx context.Context, method, path string, input any) (*http.Response, error) {
	var body io.Reader
	if input != nil {
		b, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return nil, err
	}
	if input != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if path == "/api/event" {
		r.Header.Set("Accept", "text/event-stream")
	}
	r.SetBasicAuth("opencode", s.password)
	result, err := s.client.Do(r)
	if err != nil {
		return nil, err
	}
	if result.StatusCode/100 != 2 {
		result.Body.Close()
		return nil, &openCodeHTTPError{method: method, path: path, status: result.StatusCode}
	}
	return result, nil
}

type openCodeHTTPError struct {
	method, path string
	status       int
}

func (e *openCodeHTTPError) Error() string {
	return fmt.Sprintf("OpenCode %s %s: HTTP %d", e.method, e.path, e.status)
}

func (s *openCodeServer) json(ctx context.Context, method, path string, input any, output any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r, err := s.request(ctx, method, path, input)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if output != nil {
		return json.NewDecoder(io.LimitReader(r.Body, MaxFrame)).Decode(output)
	}
	_, err = io.Copy(io.Discard, io.LimitReader(r.Body, MaxFrame))
	return err
}
func (a *OpenCodeAdapter) OpenSession(parent context.Context, t store.Thread) (SessionHandle, error) {
	s, err := a.acquire(parent)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	o := &openCodeSession{adapter: a, server: s, ctx: ctx, cancel: cancel, events: make(chan Event, 32), done: make(chan struct{})}
	ok := false
	defer func() {
		if !ok {
			cancel()
			o.unregisterMCP()
			a.release()
		}
	}()
	var response Object
	params := Object{"title": t.Title, "location": Object{"directory": t.Cwd}}
	var noTools []Object
	if t.Permission == "no_tools" {
		if t.Token != "" {
			return nil, errors.New("MCP forbidden in no_tools mode")
		}
		noTools = []Object{{"action": "*", "resource": "*", "effect": "deny"}}
		params["permissions"] = noTools
	}
	if t.Token != "" {
		if t.MCPNative == "" || (t.Native != "" && t.MCPNative != t.Native) {
			return nil, errors.New("OpenCode MCP requires a bound native session ID")
		}
		if err = o.registerMCP(ctx, t); err != nil {
			return nil, err
		}
		params["id"] = t.MCPNative
	}
	var model Object
	if t.Model != "" {
		provider, id, _ := strings.Cut(t.Model, "/")
		model = Object{"providerID": provider, "id": id}
		if t.Reasoning != "" {
			model["variant"] = t.Reasoning
		}
		params["model"] = model
	}
	if t.Native == "" {
		err = s.json(ctx, "POST", "/api/session", params, &response)
	} else {
		err = s.json(ctx, "GET", "/api/session/"+url.PathEscape(t.Native), nil, &response)
		var statusErr *openCodeHTTPError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %v", ErrUnrecoverableResume, err)
		}
	}
	if err != nil {
		return nil, err
	}
	o.id = StringAt(ObjectAt(response, "data"), "id")
	if t.Token != "" && o.id != t.MCPNative {
		return nil, errors.New("OpenCode returned an unexpected session ID for the MCP registration")
	}
	if o.id == "" {
		return nil, errors.New("OpenCode did not return a session ID")
	}
	if t.Native != "" && noTools != nil {
		if err = s.json(ctx, "PATCH", o.path(""), Object{"permissions": noTools}, nil); err != nil {
			return nil, err
		}
	}
	if t.Native != "" && model != nil {
		if err = s.json(ctx, "POST", o.path("/model"), Object{"model": model}, nil); err != nil {
			return nil, err
		}
	}
	stream, err := s.request(ctx, "GET", "/api/event", nil)
	if err != nil {
		return nil, err
	}
	ready := make(chan struct{})
	go o.read(stream.Body, ready)
	timeout := time.NewTimer(10 * time.Second)
	defer timeout.Stop()
	select {
	case <-ready:
		ok = true
		return o, nil
	case <-o.done:
		return nil, errors.New("OpenCode event stream closed")
	case <-timeout.C:
		cancel()
		<-o.done
		return nil, errors.New("OpenCode event stream readiness timed out")
	case <-parent.Done():
		cancel()
		<-o.done
		return nil, parent.Err()
	}
}
func (o *openCodeSession) read(body io.ReadCloser, ready chan struct{}) {
	defer close(o.done)
	defer close(o.events)
	defer body.Close()
	scanner := NDJSON(body)
	var lines []string
	size := 0
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			if part, ok := strings.CutPrefix(line, "data:"); ok {
				size += len(part)
				if size > MaxFrame {
					return
				}
				lines = append(lines, strings.TrimPrefix(part, " "))
			}
			continue
		}
		if len(lines) == 0 {
			continue
		}
		var raw Object
		err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &raw)
		lines = nil
		size = 0
		if err != nil {
			continue
		}
		if StringAt(raw, "type") == "server.connected" {
			select {
			case <-ready:
			default:
				close(ready)
			}
			continue
		}
		data := ObjectAt(raw, "data")
		if StringAt(raw, "type") == "form.created" {
			data = ObjectAt(data, "form")
		}
		if StringAt(data, "sessionID") != o.id {
			continue
		}
		kind := ""
		switch StringAt(raw, "type") {
		case "session.text.delta", "session.reasoning.delta":
			kind = "delta"
		case "session.text.ended":
			kind = "assistant_message"
		case "session.tool.called":
			kind = "tool_call"
		case "session.tool.success", "session.tool.failed":
			kind = "tool_result"
		case "session.execution.succeeded":
			kind = "turn_completed"
		case "session.execution.failed", "session.execution.interrupted":
			kind = "turn_failed"
		case "permission.asked":
			kind = "interaction"
			data["method"] = "confirm"
			data["kind"] = "approval"
			data["isSafetyCritical"] = true
		case "form.created":
			kind = "interaction"
			data["method"] = "form"
			data["kind"] = "user_input"
		case "form.replied", "form.cancelled":
			kind = "interaction_resolved"
		case "permission.replied":
			kind = "interaction_resolved"
			data["id"] = data["requestID"]
		}
		if kind != "" {
			select {
			case o.events <- Event{kind, data}:
			case <-o.ctx.Done():
				return
			}
		}
	}
}
func (o *openCodeSession) path(suffix string) string {
	return "/api/session/" + url.PathEscape(o.id) + suffix
}
func (o *openCodeSession) NativeSessionID() string { return o.id }
func (o *openCodeSession) Events() <-chan Event    { return o.events }
func (o *openCodeSession) SendTurn(_ string, prompt string) error {
	return o.server.json(o.ctx, "POST", o.path("/prompt"), Object{"text": prompt}, nil)
}
func (o *openCodeSession) CancelTurn(_ string) error {
	return o.server.json(context.WithoutCancel(o.ctx), "POST", o.path("/interrupt"), nil, nil)
}
func (o *openCodeSession) RespondInteraction(id string, input Object) error {
	if strings.HasPrefix(id, "frm_") {
		path := o.path("/form/" + url.PathEscape(id))
		if input["cancelled"] == true {
			return o.server.json(o.ctx, "DELETE", path, nil, nil)
		}
		answer, ok := input["answer"].(map[string]any)
		if !ok {
			return errors.New("form answer object required")
		}
		return o.server.json(o.ctx, "POST", path+"/reply", Object{"answer": answer}, nil)
	}
	decision := "reject"
	if input["confirmed"] == true && input["cancelled"] != true {
		decision = "once"
	}
	return o.server.json(o.ctx, "POST", o.path("/permission/"+url.PathEscape(id)+"/reply"), Object{"decision": decision}, nil)
}
func (o *openCodeSession) Close() {
	o.once.Do(func() { o.cancel(); <-o.done; o.unregisterMCP(); o.adapter.release() })
}
