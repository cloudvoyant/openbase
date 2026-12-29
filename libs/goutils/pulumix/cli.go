package pulumix

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Public API -----------------------------------------------------------------

// StackSummary represents one stack entry returned by `pulumi stack ls --all --json`.
type StackSummary struct {
	// Name is the full Pulumi stack coordinate ("<org>/<project>/<stack>" or "<project>/<stack>").
	Name string `json:"name"`
	// Current reports whether this stack is currently selected in Pulumi state.
	Current bool `json:"current"`
	// LastUpdate is the RFC3339 timestamp of the last stack update, if any.
	LastUpdate string `json:"lastUpdate,omitempty"`
	// ResourceCount is the count of resources currently in the stack state.
	ResourceCount int `json:"resourceCount,omitempty"`
}

// ParsedStack splits a Pulumi stack coordinate into organization, project, and stack components.
type ParsedStack struct {
	// Org is the Pulumi organization slug (defaults to "organization" for two-part names).
	Org string
	// Project is the Pulumi project name.
	Project string
	// Stack is the Pulumi stack name.
	Stack string
	// FullName is the trimmed original stack coordinate.
	FullName string
}

// BuildCLIEnv builds standard environment overrides for non-interactive Pulumi CLI invocations.
func BuildCLIEnv(backendURL string) []string {
	env := []string{"PULUMI_SKIP_UPDATE_CHECK=true"}
	if trimmed := strings.TrimSpace(backendURL); trimmed != "" {
		env = append(env, "PULUMI_BACKEND_URL="+trimmed)
	}
	return env
}

// ListStacks invokes `pulumi stack ls --all --json` against backendURL and parses all stack summaries.
func ListStacks(ctx context.Context, runner osx.CommandRunner, backendURL string) ([]StackSummary, error) {
	if runner == nil {
		runner = osx.OSRunner{}
	}
	out, err := runner.Run(ctx, osx.ExecSpec{
		Name: "pulumi",
		Args: []string{"stack", "ls", "--all", "--json"},
		Env:  BuildCLIEnv(backendURL),
	})
	if err != nil {
		return nil, fmt.Errorf("list Pulumi stacks: %w", err)
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var stacks []StackSummary
	if err := json.Unmarshal([]byte(trimmed), &stacks); err != nil {
		return nil, fmt.Errorf("parse pulumi stack ls JSON: %w", err)
	}
	return stacks, nil
}

// ReadStackOutputs invokes `pulumi stack output --stack <ref> --json --show-secrets` and decodes outputs.
func ReadStackOutputs(ctx context.Context, runner osx.CommandRunner, backendURL, stackRef string) (map[string]any, error) {
	if runner == nil {
		runner = osx.OSRunner{}
	}
	out, err := runner.Run(ctx, osx.ExecSpec{
		Name: "pulumi",
		Args: []string{"stack", "output", "--stack", stackRef, "--json", "--show-secrets"},
		Env:  BuildCLIEnv(backendURL),
	})
	if err != nil {
		return nil, fmt.Errorf("read outputs for stack %q: %w", stackRef, err)
	}
	raw := map[string]any{}
	trimmed := strings.TrimSpace(out)
	if trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			return nil, fmt.Errorf("parse outputs JSON for stack %q: %w", stackRef, err)
		}
	}
	return raw, nil
}

// ParseStackName parses a Pulumi stack reference ("<org>/<project>/<stack>" or "<project>/<stack>").
func ParseStackName(full string) ParsedStack {
	trimmed := strings.TrimSpace(full)
	parts := strings.Split(trimmed, "/")
	switch len(parts) {
	case 3:
		return ParsedStack{Org: parts[0], Project: parts[1], Stack: parts[2], FullName: trimmed}
	case 2:
		return ParsedStack{Org: "organization", Project: parts[0], Stack: parts[1], FullName: trimmed}
	default:
		return ParsedStack{Org: "organization", Stack: trimmed, FullName: trimmed}
	}
}

// ParsePulumiYAML extracts the top-level `name` and optional `backend.url` from a Pulumi.yaml document.
func ParsePulumiYAML(content string) (string, string) {
	var project, backendURL, section string
	for _, rawLine := range strings.Split(content, "\n") {
		line := stripYAMLComment(rawLine)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		key, val, ok := splitYAMLKeyValue(trimmed)
		if !ok {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		if indent == 0 {
			section = key
			if key == "name" && val != "" {
				project = val
			}
			continue
		}
		if section == "backend" && key == "url" && backendURL == "" {
			backendURL = val
		}
	}
	return project, backendURL
}

// Private helpers ------------------------------------------------------------

func stripYAMLComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func splitYAMLKeyValue(trimmed string) (string, string, bool) {
	idx := strings.IndexByte(trimmed, ':')
	if idx <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(trimmed[:idx])
	val := strings.TrimSpace(trimmed[idx+1:])
	val = strings.Trim(val, `"'`)
	return key, val, true
}
