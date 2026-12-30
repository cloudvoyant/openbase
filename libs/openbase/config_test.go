package openbase

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestConfig(t *testing.T) {
	t.Run("given repository Pulumi.yaml files", func(t *testing.T) {
		t.Run("when infra/env/Pulumi.yaml exists with backend.url, then project and backend are inferred from subdirectories", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "infra", "env"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "apps", "web"), 0o755))
			pulumiYAML := "name: difflab-io # app project\nruntime: go\nbackend:\n  url: gs://cloudvoyant-pulumi-state\n"
			require.NoError(t, os.WriteFile(filepath.Join(root, "infra", "env", "Pulumi.yaml"), []byte(pulumiYAML), 0o644))

			// Act
			cfg := DiscoverRepoConfig(filepath.Join(root, "apps", "web"))

			// Assert
			require.Equal(t, "difflab-io", cfg.Project)
			require.Equal(t, "gs://cloudvoyant-pulumi-state", cfg.BackendURL)
		})

		t.Run("when only infra/shared/Pulumi.yaml exists, then the -shared suffix is stripped", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "infra", "shared"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, "infra", "shared", "Pulumi.yaml"), []byte("name: premise-io-shared\nruntime: go\n"), 0o644))

			// Act
			cfg := DiscoverRepoConfig(root)

			// Assert
			require.Equal(t, "premise-io", cfg.Project)
		})

		t.Run("when no Pulumi.yaml exists even if unrelated workspace files exist, then RepoConfig remains empty", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, "premise.yaml"), []byte("workspace:\n  name: ignored\n"), 0o644))

			// Act
			cfg := DiscoverRepoConfig(root)

			// Assert
			require.Empty(t, cfg.Project)
			require.Empty(t, cfg.BackendURL)
		})
	})

	t.Run("given FormatStackRef and CanonicalProject", func(t *testing.T) {
		t.Run("when formatting platform, shared, and env tiers, then canonical coordinates are returned", func(t *testing.T) {
			// Act & Assert
			require.Equal(t, "cloudvoyant/platform/platform", FormatStackRef("cloudvoyant", "platform", "platform"))
			require.Equal(t, "cloudvoyant/premise-io-shared/shared", FormatStackRef("cloudvoyant", "premise-io", "shared"))
			require.Equal(t, "cloudvoyant/premise-io/preview-pr-42", FormatStackRef("cloudvoyant", "premise-io", "preview-pr-42"))
			require.Equal(t, "platform", CanonicalProject("platform"))
			require.Equal(t, "premise-io", CanonicalProject("premise-io-shared"))
		})
	})
}
