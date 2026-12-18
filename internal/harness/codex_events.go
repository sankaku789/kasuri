package harness

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/google/uuid"
)

func (s *codexSession) emit(kind string, data Object) {
	select {
	case s.events <- Event{Kind: kind, Data: data}:
	case <-s.ctx.Done():
	}
}

func (s *codexSession) read(out io.Reader) {
	scan := NDJSON(out)
	for scan.Scan() {
		var f codexFrame
		if json.Unmarshal(scan.Bytes(), &f) != nil {
			return
		}
		if err := s.handleFrame(f); err != nil {
			return
		}
	}
}

func (s *codexSession) handleFrame(f codexFrame) error {
	idPresent := len(f.ID) > 0 && strings.TrimSpace(string(f.ID)) != "null"
	switch {
	case f.Method == "" && idPresent:
		s.resolve(f)
		return nil
	case f.Method != "" && idPresent:
		return s.serverRequest(f)
	case f.Method != "":
		s.notification(f)
		return nil
	default:
		return nil
	}
}

func (s *codexSession) resolve(f codexFrame) {
	key := codexIDKey(f.ID)
	s.mu.Lock()
	ch := s.pending[key]
	if ch != nil {
		delete(s.pending, key)
	}
	s.mu.Unlock()
	if ch == nil {
		return
	}
	reply := codexReply{}
	if f.Error != nil {
		reply.err = &codexRPCError{Code: f.Error.Code, Message: f.Error.Message}
	} else if f.Result == nil {
		reply.result = Object{}
	} else {
		reply.result = f.Result
	}
	select {
	case ch <- reply:
	case <-s.ctx.Done():
	}
}

func (s *codexSession) activeTurn(p Object) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == "" {
		return false
	}
	if threadID := StringAt(p, "threadId"); threadID != "" && s.native != "" && threadID != s.native {
		return false
	}
	if turnID := StringAt(p, "turnId"); turnID != "" && s.turnID != "" && turnID != s.turnID {
		return false
	}
	return true
}

func (s *codexSession) notification(f codexFrame) {
	p := f.Params
	s.mu.Lock()
	native := s.native
	s.mu.Unlock()
	if threadID := StringAt(p, "threadId"); native != "" && threadID != "" && threadID != native {
		return
	}
	switch f.Method {
	case "item/agentMessage/delta":
		if !s.activeTurn(p) {
			return
		}
		delta := StringAt(p, "delta")
		id := StringAt(p, "itemId")
		if id == "" {
			id = "assistant"
		}
		s.mu.Lock()
		if s.run == "" {
			s.mu.Unlock()
			return
		}
		text := s.texts[id]
		if text == nil {
			text = &strings.Builder{}
			s.texts[id] = text
			s.textOrder = append(s.textOrder, id)
		}
		text.WriteString(delta)
		s.mu.Unlock()
		s.emit("delta", Object{"type": "text_delta", "delta": delta})
	case "item/reasoning/textDelta", "item/reasoning/summaryTextDelta":
		if !s.activeTurn(p) {
			return
		}
		if delta := StringAt(p, "delta"); delta != "" {
			s.emit("delta", Object{"type": "thinking_delta", "delta": delta})
		}
	case "item/started":
		if !s.activeTurn(p) {
			return
		}
		item := ObjectAt(p, "item")
		name, args, ok := codexToolItem(item)
		if !ok {
			return
		}
		id := StringAt(item, "id")
		if id == "" {
			return
		}
		s.mu.Lock()
		if s.run == "" {
			s.mu.Unlock()
			return
		}
		if _, exists := s.tools[id]; exists {
			s.mu.Unlock()
			return
		}
		s.tools[id] = Object{"toolName": name}
		s.mu.Unlock()
		s.emit("tool_call", Object{"toolCallId": id, "toolName": name, "args": args})
	case "item/completed":
		if !s.activeTurn(p) {
			return
		}
		item := ObjectAt(p, "item")
		if StringAt(item, "type") == "exitedReviewMode" {
			if review := StringAt(item, "review"); review != "" {
				s.emit("assistant_message", Object{"text": review})
			}
			return
		}
		if StringAt(item, "type") == "agentMessage" {
			id := StringAt(item, "id")
			if id == "" {
				id = "assistant"
			}
			text := StringAt(item, "text")
			s.mu.Lock()
			acc := s.texts[id]
			if text == "" && acc != nil {
				text = acc.String()
			}
			delete(s.texts, id)
			s.mu.Unlock()
			if text != "" {
				s.emit("assistant_message", Object{"text": text})
			}
			return
		}
		name, args, ok := codexToolItem(item)
		if !ok {
			return
		}
		id := StringAt(item, "id")
		if id == "" {
			return
		}
		result, failed := codexToolResult(item)
		s.mu.Lock()
		started := s.tools[id] != nil
		delete(s.tools, id)
		s.mu.Unlock()
		if !started {
			s.emit("tool_call", Object{"toolCallId": id, "toolName": name, "args": args})
		}
		s.emit("tool_result", Object{"toolCallId": id, "toolName": name, "result": result, "isError": failed})
	case "serverRequest/resolved":
		if !s.activeTurn(p) {
			return
		}
		s.resolveApprovalByRequest(codexAnyIDKey(p["requestId"]))
	case "error":
		if !s.activeTurn(p) {
			return
		}
		message := StringAt(ObjectAt(p, "error"), "message")
		if message == "" {
			message = StringAt(p, "message")
		}
		if message != "" {
			s.mu.Lock()
			s.lastError = message
			s.mu.Unlock()
		}
	case "turn/started":
		if !s.activeTurn(p) {
			return
		}
		if id := StringAt(ObjectAt(p, "turn"), "id"); id != "" {
			s.mu.Lock()
			if s.run != "" && s.turnID == "" {
				s.turnID = id
			}
			s.mu.Unlock()
		}
	case "turn/completed":
		if !s.activeTurn(p) {
			return
		}
		turn := ObjectAt(p, "turn")
		turnID := StringAt(turn, "id")
		s.mu.Lock()
		current := s.turnID
		s.mu.Unlock()
		if turnID != "" && current != "" && turnID != current {
			return
		}
		status := StringAt(turn, "status")
		if status == "inProgress" {
			return
		}
		message := StringAt(ObjectAt(turn, "error"), "message")
		s.finishTurn(status, message)
	}
}

func (s *codexSession) finishTurn(status, message string) {
	s.denyAllApprovals(false, "turn_ended")
	s.mu.Lock()
	if s.run == "" {
		s.mu.Unlock()
		return
	}
	texts := []string{}
	for _, id := range s.textOrder {
		if text := s.texts[id]; text != nil && text.Len() > 0 {
			texts = append(texts, text.String())
		}
	}
	s.texts = map[string]*strings.Builder{}
	s.textOrder = nil
	tools := s.tools
	s.tools = map[string]Object{}
	lastError := s.lastError
	ready := s.turnReady
	s.turnReady = nil
	s.run = ""
	s.turnID = ""
	s.cancelling = false
	s.lastError = ""
	s.mu.Unlock()
	if ready != nil {
		close(ready)
	}
	for _, text := range texts {
		s.emit("assistant_message", Object{"text": text})
	}
	for id, tool := range tools {
		s.emit("tool_result", Object{"toolCallId": id, "toolName": tool["toolName"], "result": "turn ended without a tool result", "isError": true})
	}
	switch status {
	case "completed":
		s.emit("turn_completed", Object{"reason": "completed"})
	case "interrupted":
		s.emit("turn_failed", Object{"reason": "interrupted"})
	default:
		data := Object{"reason": "failed"}
		if message != "" {
			data["error"] = message
		} else if lastError != "" {
			data["error"] = lastError
		}
		s.emit("turn_failed", data)
	}
}

func (s *codexSession) serverRequest(f codexFrame) error {
	params := f.Params
	threadID := StringAt(params, "threadId")
	if threadID == "" {
		threadID = StringAt(params, "conversationId")
	}
	s.mu.Lock()
	native := s.native
	active := s.run != "" && !s.cancelling
	cancelling := s.cancelling
	s.mu.Unlock()
	if threadID != "" && native != "" && threadID != native {
		return s.respondError(f.ID, -32000, "request is for another thread")
	}
	switch f.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "execCommandApproval", "applyPatchApproval":
		pending := codexApproval{requestID: f.ID, method: f.Method, params: params}
		if !active {
			return s.write(codexApprovalResponse(pending, false, cancelling))
		}
		key := uuid.NewString()
		s.mu.Lock()
		if s.run == "" || s.cancelling {
			s.mu.Unlock()
			return s.write(codexApprovalResponse(pending, false, false))
		}
		s.approvals[key] = pending
		s.mu.Unlock()
		title := "Codex approval request"
		switch f.Method {
		case "item/commandExecution/requestApproval", "execCommandApproval":
			title = "Codex command approval"
		case "item/fileChange/requestApproval", "applyPatchApproval":
			title = "Codex file change approval"
		case "item/permissions/requestApproval":
			title = "Codex permissions request"
		}
		details, _ := json.Marshal(params)
		s.emit("interaction", Object{
			"id": key, "method": "confirm", "kind": "approval", "isSafetyCritical": true,
			"title": title, "message": string(details),
		})
		return nil
	case "mcpServer/elicitation/request":
		return s.write(Object{"id": f.ID, "result": Object{"action": "decline"}})
	default:
		return s.respondError(f.ID, -32601, "Unsupported client request")
	}
}

func (s *codexSession) respondError(id json.RawMessage, code int, message string) error {
	return s.write(Object{"id": id, "error": Object{"code": code, "message": message}})
}

func codexApprovalResponse(pending codexApproval, approve, cancelled bool) Object {
	result := Object{}
	switch pending.method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		decision := "decline"
		if approve {
			decision = "accept"
		} else if cancelled {
			decision = "cancel"
		}
		result["decision"] = decision
	case "item/permissions/requestApproval":
		permissions := Object{}
		if approve {
			if requested, ok := pending.params["permissions"].(Object); ok {
				permissions = requested
			}
		}
		result["permissions"] = permissions
		result["scope"] = "turn"
	case "execCommandApproval", "applyPatchApproval":
		var decision any = Object{"denied": Object{"rejection": "User declined"}}
		if approve {
			decision = "approved"
		} else if cancelled {
			decision = "abort"
		}
		result["decision"] = decision
	}
	return Object{"id": pending.requestID, "result": result}
}

func (s *codexSession) denyAllApprovals(cancelled bool, reason string) {
	s.mu.Lock()
	pending := s.approvals
	s.approvals = map[string]codexApproval{}
	s.mu.Unlock()
	for key, approval := range pending {
		_ = s.write(codexApprovalResponse(approval, false, cancelled))
		s.emit("interaction_resolved", Object{"id": key, "reason": reason})
	}
}

func (s *codexSession) resolveApprovalByRequest(requestKey string) {
	if requestKey == "" {
		return
	}
	s.mu.Lock()
	found := ""
	for key, approval := range s.approvals {
		if codexIDKey(approval.requestID) == requestKey {
			delete(s.approvals, key)
			found = key
			break
		}
	}
	s.mu.Unlock()
	if found != "" {
		s.emit("interaction_resolved", Object{"id": found})
	}
}

func (s *codexSession) RespondInteraction(id string, input Object) error {
	s.mu.Lock()
	pending, ok := s.approvals[id]
	if !ok {
		s.mu.Unlock()
		return errors.New("Codex approval not pending")
	}
	if s.cancelling {
		s.mu.Unlock()
		return errors.New("Codex turn is cancelling")
	}
	delete(s.approvals, id)
	s.mu.Unlock()
	approved := input["confirmed"] == true && input["cancelled"] != true
	cancelled := input["cancelled"] == true
	return s.write(codexApprovalResponse(pending, approved, cancelled))
}

func codexToolItem(item Object) (string, any, bool) {
	switch StringAt(item, "type") {
	case "commandExecution":
		return "commandExecution", Object{"command": item["command"], "cwd": item["cwd"]}, true
	case "fileChange":
		return "fileChange", Object{"changes": item["changes"]}, true
	case "mcpToolCall":
		server, tool := StringAt(item, "server"), StringAt(item, "tool")
		name := tool
		if server != "" && tool != "" {
			name = server + "." + tool
		} else if name == "" {
			name = "mcpToolCall"
		}
		return name, item["arguments"], true
	case "dynamicToolCall":
		name := StringAt(item, "tool")
		if name == "" {
			name = "dynamicToolCall"
		}
		return name, item["arguments"], true
	case "webSearch":
		return "webSearch", Object{"query": item["query"], "action": item["action"]}, true
	case "imageView":
		return "imageView", Object{"path": item["path"]}, true
	case "imageGeneration":
		return "imageGeneration", Object{"revisedPrompt": item["revisedPrompt"]}, true
	case "collabAgentToolCall":
		name := StringAt(item, "tool")
		if name == "" {
			name = "collabAgentToolCall"
		}
		return name, Object{"prompt": item["prompt"], "model": item["model"], "receiverThreadIds": item["receiverThreadIds"]}, true
	default:
		return "", nil, false
	}
}

func codexToolResult(item Object) (any, bool) {
	status := StringAt(item, "status")
	switch StringAt(item, "type") {
	case "commandExecution":
		return Object{"output": item["aggregatedOutput"], "exitCode": item["exitCode"], "status": status}, status == "failed" || status == "declined"
	case "fileChange":
		return Object{"changes": item["changes"], "status": status}, status == "failed" || status == "declined"
	case "mcpToolCall":
		var result any = item["result"]
		if result == nil {
			result = item["error"]
		}
		if result == nil {
			result = Object{"status": status}
		}
		return result, status == "failed" || item["error"] != nil
	case "dynamicToolCall":
		return Object{"contentItems": item["contentItems"], "success": item["success"], "status": status}, status == "failed" || item["success"] == false
	case "webSearch":
		return Object{"query": item["query"], "results": item["results"]}, false
	case "imageView":
		return Object{"path": item["path"]}, false
	case "imageGeneration":
		return Object{"status": item["status"], "savedPath": item["savedPath"], "result": item["result"], "failure": item["failure"]}, item["failure"] != nil || status == "failed"
	case "collabAgentToolCall":
		return Object{"agentsStates": item["agentsStates"], "status": status}, status == "failed" || status == "interrupted"
	default:
		return item, false
	}
}
