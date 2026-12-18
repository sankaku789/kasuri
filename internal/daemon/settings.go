package daemon

import (
	"errors"
	"kasuri/internal/store"
	"slices"
	"strings"
)

var reasoningLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
var codexReasoningLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

func validReasoning(harnessName, value string) bool {
	if harnessName == "codex" {
		if len(value) > 64 {
			return false
		}
		for _, r := range value {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
				return false
			}
		}
		return value != ""
	}
	return slices.Contains(reasoningLevels, value)
}

// A child may narrow its parent's policy, never broaden it.
func permissionRank(mode string) int {
	switch mode {
	case "no_tools":
		return 0
	case "read_only":
		return 1
	case "default":
		return 2
	default:
		return -1
	}
}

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
		if *reasoning != "" && !validReasoning(t.Harness, *reasoning) {
			return errors.New("invalid reasoning level")
		}
		t.Reasoning = *reasoning
	}
	if t.Harness == "opencode" && t.Reasoning != "" && t.Model == "" {
		return errors.New("OpenCode reasoning selection requires a model")
	}
	if permission != nil {
		if t.Harness == "opencode" && t.Native != "" && t.Permission == "no_tools" && *permission != "no_tools" {
			return errors.New("create a new OpenCode session to remove the deny-all policy")
		}
		if permissionRank(*permission) < 0 {
			return errors.New("unsupported permission mode")
		}
		t.Permission = *permission
	}
	if (t.Permission == "no_tools" || t.Permission == "read_only") && t.Harness != "opencode" && t.Harness != "pi" {
		if t.Harness == "codex" {
			return errors.New("Codex cannot enforce " + t.Permission)
		}
		return errors.New("ACP profile cannot enforce " + t.Permission)
	}
	return nil
}
