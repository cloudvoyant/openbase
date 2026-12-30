// Package pulumix provides generic Pulumi SDK output and remote-backend extension helpers shared across OpenBase.
package pulumix

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Public API -----------------------------------------------------------------

// RemoteStackSummary represents one stack entry in a remote Pulumi backend.
type RemoteStackSummary struct {
	// Name is the full Pulumi stack coordinate ("<org>/<project>/<stack>" or "<project>/<stack>").
	Name string `json:"name"`
	// Current reports whether this stack is currently selected.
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

// IsSet reports whether a typed Pulumi Output is non-zero.
func IsSet[T pulumi.Output](out T) bool {
	return !reflect.ValueOf(out).IsZero()
}

// Secret marks a typed Pulumi Output as a Pulumi secret.
func Secret[T pulumi.Output](out T) T {
	return pulumi.ToSecret(out).(T)
}

// Unsecret removes Pulumi secret wrapping from a typed Pulumi Output.
func Unsecret[T pulumi.Output](out T) T {
	return pulumi.Unsecret(out).(T)
}

// OptionalString converts a possibly-nil StringInput into a StringOutput (empty string when nil).
func OptionalString(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return in.ToStringOutput()
}

// OptionalSecretString converts a possibly-nil StringInput into a secret StringOutput (empty string when nil).
func OptionalSecretString(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return Secret(in.ToStringOutput())
}

// OrDefaultString returns out when set and non-blank after trimming, otherwise fallback.
func OrDefaultString(out pulumi.StringOutput, fallback string) pulumi.StringOutput {
	if !IsSet(out) {
		return pulumi.String(fallback).ToStringOutput()
	}
	return out.ApplyT(func(v string) string {
		return cmp.Or(strings.TrimSpace(v), fallback)
	}).(pulumi.StringOutput)
}

// BoolFromString parses a boolean StringOutput using strconv.ParseBool, falling back when invalid or empty.
func BoolFromString(out pulumi.StringOutput, fallback bool) pulumi.BoolOutput {
	return out.ApplyT(func(v string) bool {
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fallback
		}
		return parsed
	}).(pulumi.BoolOutput)
}

// ListRemoteStacks lists all stacks stored in the remote Pulumi backend at backendURL.
func ListRemoteStacks(ctx context.Context, backendURL string, logger ...*slog.Logger) ([]RemoteStackSummary, error) {
	out, err := osx.Run(ctx, osx.ExecSpec{
		Name:   "pulumi",
		Args:   []string{"stack", "ls", "--all", "--json"},
		Env:    remoteBackendEnv(backendURL),
		Logger: firstLogger(logger),
	})
	if err != nil {
		return nil, fmt.Errorf("list remote Pulumi stacks: %w", err)
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var stacks []RemoteStackSummary
	if err := json.Unmarshal([]byte(trimmed), &stacks); err != nil {
		return nil, fmt.Errorf("parse remote Pulumi stacks JSON: %w", err)
	}
	return stacks, nil
}

// ReadRemoteStackOutputs reads all outputs (including secrets) for stackRef from backendURL.
func ReadRemoteStackOutputs(ctx context.Context, backendURL, stackRef string, logger ...*slog.Logger) (map[string]any, error) {
	out, err := osx.Run(ctx, osx.ExecSpec{
		Name:   "pulumi",
		Args:   []string{"stack", "output", "--stack", stackRef, "--json", "--show-secrets"},
		Env:    remoteBackendEnv(backendURL),
		Logger: firstLogger(logger),
	})
	if err != nil {
		return nil, fmt.Errorf("read remote outputs for stack %q: %w", stackRef, err)
	}
	raw := map[string]any{}
	trimmed := strings.TrimSpace(out)
	if trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			return nil, fmt.Errorf("parse remote outputs JSON for stack %q: %w", stackRef, err)
		}
	}
	return raw, nil
}

// ParseStackName splits a Pulumi stack reference ("<org>/<project>/<stack>" or "<project>/<stack>").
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

func remoteBackendEnv(backendURL string) []string {
	env := []string{"PULUMI_SKIP_UPDATE_CHECK=true"}
	if trimmed := strings.TrimSpace(backendURL); trimmed != "" {
		env = append(env, "PULUMI_BACKEND_URL="+trimmed)
	}
	return env
}

func firstLogger(loggers []*slog.Logger) *slog.Logger {
	for _, l := range loggers {
		if l != nil {
			return l
		}
	}
	return nil
}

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
