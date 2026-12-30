package testutils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestLiveHarnessTTLAndDestroyOrdering(t *testing.T) {
	t.Run("given E2E TTL label helpers", func(t *testing.T) {
		t.Run("when generating TTL labels with a fixed clock, then openbase-e2e, run ID, and Unix expiration are stamped", func(t *testing.T) {
			// Arrange.
			now := time.Unix(1800000000, 0).UTC()

			// Act.
			labels := E2ETTLLabels("obgke4821", 90*time.Minute, now)

			// Assert.
			require.Equal(t, "true", labels["openbase-e2e"])
			require.Equal(t, "obgke4821", labels["openbase-e2e-run"])
			require.Equal(t, "1800005400", labels["openbase-expires-at"])
		})
	})

	t.Run("given a LiveStackHarness configured for GKE", func(t *testing.T) {
		t.Run("when configuring GKEDestroyTimeout and BeforeDestroyStack hooks, then timeout defaults and overrides resolve properly", func(t *testing.T) {
			// Arrange.
			h := &LiveStackHarness{
				OutputDir: t.TempDir(),
			}
			var hooked bool

			// Act.
			defaultDur := h.effectiveDestroyTimeout()
			h.SetDestroyTimeout(GKEDestroyTimeout)
			h.BeforeDestroyStack("platform", func(*testing.T) { hooked = true })
			for _, fn := range h.beforeDestroy["platform"] {
				fn(t)
			}

			// Assert.
			require.Equal(t, DefaultDestroyTimeout, defaultDur)
			require.Equal(t, 20*time.Minute, h.effectiveDestroyTimeout())
			require.True(t, hooked)
		})
	})
}
