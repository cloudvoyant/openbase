package goutils

import (
	"cmp"
	"strings"
)

// Public API -----------------------------------------------------------------

// OrDefault returns val when non-zero (and non-blank after trimming for strings), otherwise fallback.
func OrDefault[T comparable](val, fallback T) T {
	if s, ok := any(val).(string); ok {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			return any(trimmed).(T)
		}
		return fallback
	}
	return cmp.Or(val, fallback)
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
