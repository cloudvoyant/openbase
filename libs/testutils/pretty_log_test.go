package testutils_test

import (
	"strings"
	"testing"

	"github.com/cloudvoyant/openbase/libs/testutils"
)

func TestFormatPrettyLogChunk(t *testing.T) {
	t.Run("given raw JSONL and CLI transcript lines", func(t *testing.T) {
		t.Run("when formatting structured JSONL and exit codes, then it renders emoji badges, LEVEL|timestamp headers, and indented fields", func(t *testing.T) {
			// Arrange.
			raw := strings.Join([]string{
				`{"@timestamp":"2026-12-03T14:25:42.474Z","level":"DEBUG","logger":"openbase.gcp.seed","message":"gcp.bucket.seed.completed","copied_objects":2,"dst_bucket":"preview-bkt"}`,
				`exit_code: 0`,
				`exit_code: 1`,
			}, "\n") + "\n"

			// Act.
			pretty := testutils.FormatPrettyLogChunk(raw)

			// Assert.
			for _, want := range []string{
				"🔵 DEBUG|14:25:42.474: [openbase.gcp.seed] gcp.bucket.seed.completed",
				"  copied_objects=2",
				"  dst_bucket=preview-bkt",
				"🟢 exit_code: 0",
				"🔴 exit_code: 1",
			} {
				if !strings.Contains(pretty, want) {
					t.Fatalf("expected pretty log to contain %q, got:\n%s", want, pretty)
				}
			}
		})
	})
}
