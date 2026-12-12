package daemon

import (
	"errors"
	"kasuri/internal/store"
	"strings"
)

func applySettings(t *store.Thread, model, reasoning, permission *string) error {
	if model != nil {
		if t.Harness == "opencode" && t.Native != "" && t.Model != "" && *model == "" {
			return errors.New("select an explicit replacement model for an existing OpenCode session")
		}
		if len(*model) > 256 || strings.HasPrefix(*model, "-") || strings.ContainsAny(*model, "\x00\r\n") {
			return errors.New("invalid model")
		}
		if t.Harness == "opencode" && *model != "" {
			p, m, ok := strings.Cut(*model, "/")
			if !ok || p == "" || m == "" {
				return errors.New("OpenCode model must be provider/id")
			}
		}
		t.Model = *model
	}
	if reasoning != nil {
		switch *reasoning {
		case "", "off", "minimal", "low", "medium", "high", "xhigh", "max":
		default:
			return errors.New("invalid reasoning level")
		}
		t.Reasoning = *reasoning
	}
	if t.Harness == "opencode" && t.Reasoning != "" && t.Model == "" {
		return errors.New("OpenCode reasoning selection requires a model")
	}
	if permission != nil {
		if t.Harness == "opencode" && t.Native != "" && t.Permission == "no_tools" && *permission == "default" {
			return errors.New("create a new OpenCode session to remove the deny-all policy")
		}
		switch *permission {
		case "default", "no_tools":
			t.Permission = *permission
		default:
			return errors.New("unsupported permission mode")
		}
	}
	if t.Permission == "no_tools" && t.Harness != "opencode" && t.Harness != "pi" {
		return errors.New("ACP profile cannot enforce no_tools")
	}
	return nil
}
