package testutils

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// Public API -----------------------------------------------------------------

// SkipLabelsEnv is the comma-separated environment variable naming test labels to skip (for example "kind").
const SkipLabelsEnv = "OPENBASE_SKIP_LABELS"

// HasSkippedLabel reports whether any of the provided labels is listed in OPENBASE_SKIP_LABELS.
func HasSkippedLabel(labels ...string) bool {
	raw := strings.TrimSpace(os.Getenv(SkipLabelsEnv))
	if raw == "" || len(labels) == 0 {
		return false
	}
	skipped := parseLabelList(raw)
	for _, label := range labels {
		norm := strings.ToLower(strings.TrimSpace(label))
		if norm != "" && slices.Contains(skipped, norm) {
			return true
		}
	}
	return false
}

// SkipIfLabeled skips t when any of labels is listed in OPENBASE_SKIP_LABELS (for example via `mise run test --fast`).
func SkipIfLabeled(t *testing.T, labels ...string) {
	t.Helper()
	if HasSkippedLabel(labels...) {
		t.Skipf("skipping test labeled %q because %s=%q", strings.Join(labels, ","), SkipLabelsEnv, os.Getenv(SkipLabelsEnv))
	}
}

// Private helpers ------------------------------------------------------------

func parseLabelList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if norm := strings.ToLower(strings.TrimSpace(part)); norm != "" {
			out = append(out, norm)
		}
	}
	return out
}
