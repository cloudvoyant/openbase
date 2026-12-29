// Package pulumix provides Pulumi SDK output helpers shared across OpenBase components.
package pulumix

import (
	"cmp"
	"reflect"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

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
