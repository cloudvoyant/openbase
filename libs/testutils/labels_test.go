package testutils_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

func TestTestLabels(t *testing.T) {
	t.Run("given OPENBASE_SKIP_LABELS", func(t *testing.T) {
		t.Run("when unset, then no labels are skipped", func(t *testing.T) {
			t.Setenv(testutils.SkipLabelsEnv, "")
			require.False(t, testutils.HasSkippedLabel("kind"))
		})

		t.Run("when set to kind, then kind-labeled tests are skipped while other labels continue running", func(t *testing.T) {
			t.Setenv(testutils.SkipLabelsEnv, "kind, slow")
			require.True(t, testutils.HasSkippedLabel("kind"))
			require.True(t, testutils.HasSkippedLabel("SLOW"))
			require.False(t, testutils.HasSkippedLabel("local-pulumi"))
		})
	})
}
