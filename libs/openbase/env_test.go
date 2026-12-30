package openbase

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestEnvironment(t *testing.T) {
	t.Run("given canonical deployable OpenBase environment names", func(t *testing.T) {
		t.Run("when parsing dev, stage, prod, and preview-<slug>, then ParseEnvironment succeeds with accurate predicates", func(t *testing.T) {
			// Act & Assert
			for _, raw := range []string{"dev", "stage", "prod", "preview-pr-42", "preview-a"} {
				env, err := ParseEnvironment(raw)
				require.NoError(t, err, "raw=%q", raw)
				require.Equal(t, raw, env.String())
			}

			dev, err := ParseEnvironment("dev")
			require.NoError(t, err)
			require.True(t, dev.IsPersistent())
			require.False(t, dev.IsProtected())
			require.False(t, dev.IsPreview())
			require.Equal(t, "", dev.PreviewID())

			prod, err := ParseEnvironment("prod")
			require.NoError(t, err)
			require.True(t, prod.IsPersistent())
			require.True(t, prod.IsProtected())

			preview, err := PreviewEnv("feat-auth-99")
			require.NoError(t, err)
			require.Equal(t, Environment("preview-feat-auth-99"), preview)
			require.True(t, preview.IsPreview())
			require.True(t, preview.IsEphemeral())
			require.False(t, preview.IsPersistent())
			require.Equal(t, "feat-auth-99", preview.PreviewID())
			require.Equal(t, []string{"dev", "stage", "prod", "preview-*"}, SupportedEnvironments())
		})

		t.Run("when parsing unsupported or non-env tiers, then ParseEnvironment returns ErrInvalidEnvironment", func(t *testing.T) {
			// Arrange
			invalid := []string{"", "platform", "shared", "qa", "staging", "production", "preview-", "preview--bad-", "Preview-1", "preview-UPPER"}

			// Act & Assert
			for _, raw := range invalid {
				_, err := ParseEnvironment(raw)
				require.ErrorIs(t, err, ErrInvalidEnvironment, "raw=%q", raw)
			}
		})

		t.Run("when resolving StackRef on an Env constructed with an invalid tier, then StackRef fails fast", func(t *testing.T) {
			// Arrange
			b := NewBackend(BackendConfig{Org: "cloudvoyant"}, "", nil, nil)

			// Act
			_, err := b.Project("difflab-io").Env(Environment("staging")).StackRef(context.Background())

			// Assert
			require.ErrorIs(t, err, ErrInvalidEnvironment)
		})
	})
}
