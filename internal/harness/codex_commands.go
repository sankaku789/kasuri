package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type codexTurnStart struct {
	ready     chan struct{}
	native    string
	model     string
	reasoning string
}

func (s *codexSession) beginCommandTurn(run string) (codexTurnStart, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.native == "" {
		return codexTurnStart{}, errors.New("Codex thread is not ready")
	}
	if s.run != "" {
		return codexTurnStart{}, errors.New("Codex turn already active")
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
	return codexTurnStart{ready: ready, native: s.native, model: s.model, reasoning: s.reasoning}, nil
}

func (s *codexSession) abortCommandTurn(run string, ready chan struct{}) {
	s.mu.Lock()
	if s.run == run {
		s.run, s.turnID, s.cancelling, s.lastError = "", "", false, ""
	}
	if s.turnReady == ready {
		close(s.turnReady)
		s.turnReady = nil
	}
	s.mu.Unlock()
}

func (s *codexSession) completeCommandTurn(run string, ready chan struct{}, id string) {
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
}

func (s *codexSession) SendCommand(ctx context.Context, run string, command RunCommand) error {
	switch command.Kind {
	case "review":
		return s.startReview(run)
	case "skill":
		return s.startSkill(ctx, run, command.Name, command.Args)
	default:
		return fmt.Errorf("Codex does not support command %q", command.Kind)
	}
}

func (s *codexSession) startReview(run string) error {
	setup, err := s.beginCommandTurn(run)
	if err != nil {
		return err
	}
	result, err := s.call(s.ctx, "review/start", Object{
		"threadId": setup.native,
		"target":   Object{"type": "uncommittedChanges"},
		"delivery": "inline",
	})
	if err != nil {
		s.abortCommandTurn(run, setup.ready)
		return fmt.Errorf("Codex review/start failed: %w", err)
	}
	if reviewThread := StringAt(result, "reviewThreadId"); reviewThread == "" || reviewThread != setup.native {
		s.abortCommandTurn(run, setup.ready)
		return errors.New("Codex review/start returned invalid review thread id")
	}
	turn := ObjectAt(result, "turn")
	id := StringAt(turn, "id")
	if id == "" {
		s.abortCommandTurn(run, setup.ready)
		return errors.New("Codex review/start returned no turn ID")
	}
	s.completeCommandTurn(run, setup.ready, id)
	return nil
}

func (s *codexSession) startSkill(ctx context.Context, run, name, args string) error {
	skillPath, err := s.resolveSkill(ctx, name)
	if err != nil {
		return err
	}
	text := args
	if text == "" {
		text = "$" + name
	}
	inputs := []Object{
		{"type": "skill", "name": name, "path": skillPath},
		{"type": "text", "text": text},
	}
	setup, err := s.beginCommandTurn(run)
	if err != nil {
		return err
	}
	params := Object{
		"threadId":            setup.native,
		"input":               inputs,
		"clientUserMessageId": run,
	}
	if setup.model != "" {
		params["model"] = setup.model
	}
	if setup.reasoning != "" {
		params["effort"] = setup.reasoning
	}
	result, err := s.call(s.ctx, "turn/start", params)
	if err != nil {
		s.abortCommandTurn(run, setup.ready)
		return err
	}
	turn := ObjectAt(result, "turn")
	id := StringAt(turn, "id")
	if id == "" {
		s.abortCommandTurn(run, setup.ready)
		return errors.New("Codex turn/start returned no turn ID")
	}
	s.completeCommandTurn(run, setup.ready, id)
	return nil
}

func (s *codexSession) resolveSkill(ctx context.Context, name string) (string, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result, err := s.call(queryCtx, "skills/list", Object{"cwds": []string{s.cwd}})
	if err != nil {
		return "", fmt.Errorf("Codex skills/list failed: %w", err)
	}
	data, ok := result["data"].([]any)
	if !ok {
		return "", errors.New("Codex skills/list returned invalid response")
	}
	disabled := false
	for _, raw := range data {
		entry, _ := raw.(Object)
		if entry == nil {
			continue
		}
		skills, _ := entry["skills"].([]any)
		for _, rawSkill := range skills {
			skill, _ := rawSkill.(Object)
			if skill == nil || StringAt(skill, "name") != name {
				continue
			}
			if skill["enabled"] == true {
				if path := StringAt(skill, "path"); path != "" {
					return path, nil
				}
			} else if skill["enabled"] == false {
				disabled = true
			}
		}
	}
	if disabled {
		return "", fmt.Errorf("Codex skill %q is disabled", name)
	}
	return "", fmt.Errorf("Codex skill %q is not available", name)
}
