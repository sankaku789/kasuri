package harness

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/google/uuid"
)

func (s *acpSession) emit(kind string, data Object) {
	select {
	case s.events <- Event{kind, data}:
	case <-s.ctx.Done():
	}
}
func (s *acpSession) read(out io.Reader) {
	scan := NDJSON(out)
	for scan.Scan() {
		var f acpFrame
		if json.Unmarshal(scan.Bytes(), &f) != nil || f.JSONRPC != "2.0" {
			return
		}
		s.mu.Lock()
		active := s.promptID != "" && StringAt(f.Params, "sessionId") == s.native
		startup := s.startupID != "" && f.Method == "" && string(f.ID) == `"`+s.startupID+`"`
		if startup {
			s.startupID = ""
		}
		prompt := s.promptID != "" && string(f.ID) == `"`+s.promptID+`"`
		s.mu.Unlock()
		switch {
		case f.Method != "" && f.ID != nil:
			if f.Method == "session/request_permission" {
				if s.permission(f, active) != nil {
					return
				}
			} else if s.write(Object{"id": f.ID, "error": Object{"code": -32601, "message": "Method not found"}}) != nil {
				return
			}
		case f.Method == "session/update" && active:
			s.update(ObjectAt(f.Params, "update"))
		case f.Method == "" && prompt:
			s.finish(f)
		case startup:
			select {
			case s.replies <- f:
			case <-s.ctx.Done():
				return
			}
		}
	}
}

func (s *acpSession) flush() {
	if s.text.Len() > 0 {
		s.emit("assistant_message", Object{"text": s.text.String()})
		s.text.Reset()
	}
}
func (s *acpSession) update(u Object) {
	switch u["sessionUpdate"] {
	case "agent_message_chunk", "agent_thought_chunk":
		c := ObjectAt(u, "content")
		if c["type"] != "text" {
			return
		}
		delta := StringAt(c, "text")
		kind := "thinking_delta"
		if u["sessionUpdate"] == "agent_message_chunk" {
			kind = "text_delta"
			s.text.WriteString(delta)
		}
		s.emit("delta", Object{"type": kind, "delta": delta})
	case "tool_call", "tool_call_update":
		id := StringAt(u, "toolCallId")
		if id == "" {
			return
		}
		tool := s.tools[id]
		if tool == nil {
			s.flush()
			tool = Object{"toolCallId": id, "toolName": u["title"], "args": u["rawInput"]}
			s.tools[id] = tool
			s.emit("tool_call", tool)
		}
		if u["status"] == "completed" || u["status"] == "failed" {
			result := u["rawOutput"]
			if result == nil {
				result = u["content"]
			}
			s.emit("tool_result", Object{"toolCallId": id, "toolName": tool["toolName"], "result": result, "isError": u["status"] == "failed"})
			delete(s.tools, id)
		}
	}
}
func (s *acpSession) finish(f acpFrame) {
	s.flush()
	for id, tool := range s.tools {
		s.emit("tool_result", Object{"toolCallId": id, "toolName": tool["toolName"], "isError": true, "result": "prompt ended without a tool result"})
		delete(s.tools, id)
	}
	s.mu.Lock()
	pending := s.permissions
	s.permissions = map[string]acpPermission{}
	s.promptID = ""
	s.mu.Unlock()
	for key := range pending {
		s.emit("interaction_resolved", Object{"id": key})
	}
	reason := StringAt(f.Result, "stopReason")
	data := Object{"reason": reason}
	if f.Error != nil {
		data["error"] = f.Error.Message
	}
	if f.Error != nil || reason != "end_turn" {
		s.emit("turn_failed", data)
	} else {
		s.emit("turn_completed", data)
	}
}

type acpPermission struct {
	id            json.RawMessage
	allow, reject string
}

func (s *acpSession) permission(f acpFrame, active bool) error {
	p := acpPermission{id: f.ID}
	options, _ := f.Params["options"].([]any)
	for _, v := range options {
		o, _ := v.(Object)
		switch o["kind"] {
		case "allow_once":
			p.allow = StringAt(o, "optionId")
		case "reject_once":
			p.reject = StringAt(o, "optionId")
		}
	}
	if !active || s.restricted || p.allow == "" {
		return s.answer(p, false, true)
	}
	key := uuid.NewString()
	s.mu.Lock()
	if s.cancelling {
		s.mu.Unlock()
		return s.answer(p, false, true)
	}
	s.permissions[key] = p
	s.mu.Unlock()
	tool := ObjectAt(f.Params, "toolCall")
	details, _ := json.Marshal(tool)
	s.emit("interaction", Object{"id": key, "method": "confirm", "kind": "approval", "isSafetyCritical": true, "title": tool["title"], "message": string(details)})
	return nil
}
func (s *acpSession) answer(p acpPermission, approve, cancel bool) error {
	option := p.reject
	if approve {
		option = p.allow
	}
	outcome := Object{"outcome": "cancelled"}
	if !cancel && option != "" {
		outcome = Object{"outcome": "selected", "optionId": option}
	}
	return s.write(Object{"id": p.id, "result": Object{"outcome": outcome}})
}
func (s *acpSession) RespondInteraction(id string, input Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.permissions[id]
	if !ok || s.cancelling {
		return errors.New("ACP permission not pending")
	}
	if err := s.answer(p, input["confirmed"] == true, input["cancelled"] == true); err != nil {
		return err
	}
	delete(s.permissions, id)
	return nil
}
