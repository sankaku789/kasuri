package harness

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/google/uuid"
	"kasuri/internal/store"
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
func configOption(opts Object, category string) Object {
	options, _ := opts["configOptions"].([]any)
	for _, v := range options {
		option, _ := v.(Object)
		if option["category"] == category || option["id"] == category || (category == "thought_level" && (option["id"] == "reasoning" || option["id"] == "variant")) {
			return option
		}
	}
	return nil
}
func configChoices(option Object) []ModelChoice {
	choices := []ModelChoice{}
	items, _ := option["options"].([]any)
	for _, v := range items {
		o, _ := v.(Object)
		if o["options"] != nil {
			choices = append(choices, configChoices(o)...)
			continue
		}
		if id := StringAt(o, "value"); id != "" {
			choices = append(choices, ModelChoice{ID: id, Name: StringAt(o, "name")})
		}
	}
	return choices
}
func (a *ACPAdapter) Models(ctx context.Context, cwd string) ([]ModelChoice, error) {
	h, err := a.OpenSession(ctx, store.Thread{ID: "models-" + uuid.NewString(), Cwd: cwd})
	if err != nil {
		return nil, err
	}
	defer h.Close()
	opts := h.(*acpSession).options
	model := configOption(opts, "model")
	choices := configChoices(model)
	if model == nil {
		legacy, _ := ObjectAt(opts, "models")["availableModels"].([]any)
		for _, v := range legacy {
			m, _ := v.(Object)
			if id := StringAt(m, "modelId"); id != "" {
				choices = append(choices, ModelChoice{ID: id, Name: StringAt(m, "name")})
			}
		}
	}
	for i := range choices {
		if choices[i].ID == model["currentValue"] {
			for _, level := range configChoices(configOption(opts, "thought_level")) {
				choices[i].Reasoning = append(choices[i].Reasoning, level.ID)
			}
		}
	}
	return choices, nil
}
