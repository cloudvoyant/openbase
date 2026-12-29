package goutils

import (
	"cmp"
	"context"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// DefaultString returns trimmed val when non-empty, otherwise fallback.
func DefaultString(val, fallback string) string {
	return cmp.Or(strings.TrimSpace(val), fallback)
}

// SplitCSV splits a comma-separated string into trimmed, non-empty items.
func SplitCSV(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// IsStringOutputSet reports whether a Pulumi StringOutput is non-zero.
func IsStringOutputSet(out pulumi.StringOutput) bool {
	return !reflect.ValueOf(out).IsZero()
}

// OptionalStringOutput converts a possibly-nil StringInput into a StringOutput (empty string when nil).
func OptionalStringOutput(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return in.ToStringOutput()
}

// OptionalSecretStringOutput converts a possibly-nil StringInput into a secret StringOutput (empty string when nil).
func OptionalSecretStringOutput(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return SecretStringOutput(in.ToStringOutput())
}

// SecretStringOutput marks a StringOutput as a Pulumi secret.
func SecretStringOutput(out pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.ToSecret(out).(pulumi.StringOutput)
}

// UnsecretStringOutput removes Pulumi secret wrapping from a StringOutput.
func UnsecretStringOutput(out pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.Unsecret(out).(pulumi.StringOutput)
}

// NonEmptyStringOutput returns out when set and non-blank, otherwise fallback.
func NonEmptyStringOutput(out pulumi.StringOutput, fallback string) pulumi.StringOutput {
	if !IsStringOutputSet(out) {
		return pulumi.String(fallback).ToStringOutput()
	}
	return out.ApplyT(func(v string) string {
		return cmp.Or(strings.TrimSpace(v), fallback)
	}).(pulumi.StringOutput)
}

// BoolStringOutput parses a boolean StringOutput using strconv.ParseBool, falling back when invalid or empty.
func BoolStringOutput(out pulumi.StringOutput, fallback bool) pulumi.BoolOutput {
	return out.ApplyT(func(v string) bool {
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fallback
		}
		return parsed
	}).(pulumi.BoolOutput)
}

// StackFromArgs extracts the stack name from "--stack <name>" or "-s <name>" CLI flags.
func StackFromArgs(args []string) string {
	for i, a := range args {
		if (a == "--stack" || a == "-s") && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, "--stack=") {
			return strings.TrimPrefix(a, "--stack=")
		}
	}
	return ""
}

// DestroyPulumiStackWithRetry runs "pulumi destroy" with up to attempts retries to absorb transient cloud 5xx errors.
func DestroyPulumiStackWithRetry(
	ctx context.Context,
	workDir string,
	envOverrides map[string]string,
	stack string,
	attempts int,
) (string, error) {
	if attempts < 1 {
		attempts = 1
	}
	var lastOut string
	var lastErr error
	for attempt := range attempts {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*2) * time.Second)
		}
		lastOut, lastErr = RunCommandCombined(
			ctx, workDir, envOverrides,
			"pulumi", "destroy", "--stack", stack, "--yes", "--non-interactive", "--skip-preview",
		)
		if lastErr == nil {
			return lastOut, nil
		}
	}
	return lastOut, lastErr
}
