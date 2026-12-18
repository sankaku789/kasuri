package daemon

import (
	"errors"
	"fmt"
	"kasuri/internal/harness"
	"strings"
)

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func parseSlashCommand(value string) (name, args string, ok bool) {
	if !strings.HasPrefix(value, "//") || len(value) == 2 {
		return "", "", false
	}
	rest := value[2:]
	if !isASCIILetter(rest[0]) {
		return "", "", false
	}
	i := 1
	for i < len(rest) && (isASCIILetter(rest[i]) || (rest[i] >= '0' && rest[i] <= '9') || rest[i] == '_' || rest[i] == '-') {
		i++
	}
	if i < len(rest) && !isASCIIWhitespace(rest[i]) {
		return "", "", false
	}
	return rest[:i], strings.TrimSpace(rest[i:]), true
}

func parseDollarSkill(value string) (name, args string, ok bool) {
	if len(value) < 2 || value[0] != '$' {
		return "", "", false
	}
	rest := value[1:]
	if rest[0] < 'a' || rest[0] > 'z' {
		return "", "", false
	}
	i := 1
	for i < len(rest) && ((rest[i] >= 'a' && rest[i] <= 'z') || (rest[i] >= '0' && rest[i] <= '9') || rest[i] == '_' || rest[i] == '-') {
		i++
	}
	if i < len(rest) && rest[i] == ':' {
		i++
		if i >= len(rest) || !((rest[i] >= 'a' && rest[i] <= 'z') || (rest[i] >= '0' && rest[i] <= '9')) {
			return "", "", false
		}
		i++
		for i < len(rest) && ((rest[i] >= 'a' && rest[i] <= 'z') || (rest[i] >= '0' && rest[i] <= '9') || rest[i] == '_' || rest[i] == '-') {
			i++
		}
	}
	if i < len(rest) && !isASCIIWhitespace(rest[i]) {
		return "", "", false
	}
	return rest[:i], strings.TrimSpace(rest[i:]), true
}

// parseCommandInput only treats a complete explicit invocation as a command.
// Ordinary text, code, shell variables and monetary values remain prompts.
func parseCommandInput(value string) (*harness.RunCommand, error) {
	if name, args, ok := parseSlashCommand(value); ok {
		switch name {
		case "review":
			if args != "" {
				return nil, errors.New("//review does not accept arguments")
			}
			return &harness.RunCommand{Kind: "review"}, nil
		case "compact":
			return &harness.RunCommand{Kind: "compact", Args: args}, nil
		default:
			return nil, fmt.Errorf("unknown command //%s (supported: //review, //compact)", name)
		}
	}
	if name, args, ok := parseDollarSkill(value); ok {
		return &harness.RunCommand{Kind: "skill", Name: name, Args: args}, nil
	}
	return nil, nil
}

func parseRunCommand(command, input, name, args string) (string, *harness.RunCommand, error) {
	if command == "" {
		command = input
	}
	if command == "" {
		return "", nil, errors.New("command required")
	}
	var parsed *harness.RunCommand
	if strings.HasPrefix(command, "//") || strings.HasPrefix(command, "$") {
		value, err := parseCommandInput(command)
		if err != nil {
			return "", nil, err
		}
		if value == nil {
			return "", nil, errors.New("invalid command invocation")
		}
		parsed = value
		if input == "" {
			input = command
		} else {
			original, err := parseCommandInput(input)
			if err != nil {
				return "", nil, err
			}
			if original == nil || *original != *parsed {
				return "", nil, errors.New("command does not match input")
			}
		}
	} else {
		switch command {
		case "review", "compact":
			parsed = &harness.RunCommand{Kind: command}
			if input != "" {
				original, err := parseCommandInput(input)
				if err != nil {
					return "", nil, err
				}
				if original == nil || original.Kind != command {
					return "", nil, fmt.Errorf("input does not match %s command", command)
				}
				parsed = original
			}
			if command == "compact" && strings.TrimSpace(args) != "" {
				if input == "" {
					parsed.Args = strings.TrimSpace(args)
				} else if parsed.Args != strings.TrimSpace(args) {
					return "", nil, errors.New("command arguments do not match input")
				}
			}
			if input == "" {
				input = "//" + command
				if parsed.Args != "" {
					input += " " + parsed.Args
				}
			}
		case "skill":
			if input != "" {
				original, err := parseCommandInput(input)
				if err != nil {
					return "", nil, err
				}
				if original == nil || original.Kind != "skill" {
					return "", nil, errors.New("skill input must use $name")
				}
				parsed = original
				if name != "" && name != parsed.Name {
					return "", nil, errors.New("skill name does not match input")
				}
				if strings.TrimSpace(args) != "" {
					if parsed.Args != strings.TrimSpace(args) {
						return "", nil, errors.New("skill arguments do not match input")
					}
				}
			} else {
				raw := "$" + strings.TrimSpace(name)
				if strings.TrimSpace(args) != "" {
					raw += " " + strings.TrimSpace(args)
				}
				original, err := parseCommandInput(raw)
				if err != nil {
					return "", nil, err
				}
				if original == nil || original.Kind != "skill" {
					return "", nil, errors.New("invalid skill name")
				}
				parsed = original
				input = raw
			}
		default:
			return "", nil, fmt.Errorf("unknown command %q", command)
		}
	}
	if input == "" {
		input = "$" + parsed.Name
		if parsed.Args != "" {
			input += " " + parsed.Args
		}
	}
	return input, parsed, nil
}

func commandSupported(adapter harness.ProviderAdapter, kind string) bool {
	switch kind {
	case "review":
		_, ok := adapter.(*harness.CodexAdapter)
		return ok
	case "compact":
		switch adapter.(type) {
		case harness.PiAdapter, *harness.PiAdapter:
			return true
		}
	case "skill":
		switch adapter.(type) {
		case harness.PiAdapter, *harness.PiAdapter, *harness.CodexAdapter:
			return true
		}
	}
	return false
}

func commandUnsupportedError(kind, harnessName string) error {
	switch kind {
	case "review":
		return fmt.Errorf("//review is only supported on Codex threads (thread uses %s)", harnessName)
	case "compact":
		return fmt.Errorf("//compact is only supported on Pi threads (thread uses %s)", harnessName)
	case "skill":
		return fmt.Errorf("$skill invocation is not supported for harness %q", harnessName)
	default:
		return fmt.Errorf("unknown command %q", kind)
	}
}
