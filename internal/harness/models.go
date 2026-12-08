package harness

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"strings"
)

type ModelChoice struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Reasoning         []string `json:"reasoning,omitempty"`
	SupportsReasoning bool     `json:"supports_reasoning,omitempty"`
}

func (a PiAdapter) Models(ctx context.Context, cwd string) ([]ModelChoice, error) {
	cmd := exec.CommandContext(ctx, a.Command, "--list-models")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	return parsePiModels(string(out))
}
func parsePiModels(output string) ([]ModelChoice, error) {
	choices := []ModelChoice{}
	header := false
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if !header {
			if len(fields) == 6 && fields[0] == "provider" && fields[1] == "model" && fields[4] == "thinking" {
				header = true
				continue
			}
			if strings.HasPrefix(strings.ToLower(line), "no models") {
				return choices, nil
			}
			continue
		}
		if len(fields) != 6 || (fields[4] != "yes" && fields[4] != "no") {
			return nil, errors.New("unexpected Pi model listing")
		}
		choices = append(choices, ModelChoice{ID: fields[0] + "/" + fields[1], Name: fields[1], SupportsReasoning: fields[4] == "yes"})
	}
	if !header {
		return nil, errors.New("Pi model listing missing header")
	}
	return choices, nil
}
func (a *OpenCodeAdapter) Models(ctx context.Context, cwd string) ([]ModelChoice, error) {
	s, err := a.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer a.release()
	var response struct {
		Data []struct {
			Provider string `json:"providerID"`
			Model    string `json:"modelID"`
			Name     string `json:"name"`
			Enabled  bool   `json:"enabled"`
			Variants []struct {
				ID string `json:"id"`
			} `json:"variants"`
		} `json:"data"`
	}
	path := "/api/model?" + url.Values{"location[directory]": []string{cwd}}.Encode()
	if err = s.json(ctx, "GET", path, nil, &response); err != nil {
		return nil, err
	}
	choices := []ModelChoice{}
	for _, m := range response.Data {
		if !m.Enabled || m.Provider == "" || m.Model == "" {
			continue
		}
		item := ModelChoice{ID: m.Provider + "/" + m.Model, Name: m.Name}
		for _, v := range m.Variants {
			if v.ID != "" {
				item.Reasoning = append(item.Reasoning, v.ID)
			}
		}
		choices = append(choices, item)
	}
	return choices, nil
}
