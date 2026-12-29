package openbase

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Fixtures -------------------------------------------------------------------

type fakeRunner struct {
	calls   []osx.ExecSpec
	handler func(context.Context, osx.ExecSpec) (string, error)
}

func (f *fakeRunner) Run(ctx context.Context, spec osx.ExecSpec) (string, error) {
	f.calls = append(f.calls, spec)
	if f.handler != nil {
		return f.handler(ctx, spec)
	}
	return "", nil
}

func (f *fakeRunner) RunStreaming(_ context.Context, spec osx.ExecSpec) error {
	f.calls = append(f.calls, spec)
	return nil
}

func envMap(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// Tests ----------------------------------------------------------------------

func TestOpenBaseCore(t *testing.T) {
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

		t.Run("when no Pulumi.yaml exists (even if other workspace files exist), then RepoConfig remains empty", func(t *testing.T) {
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

	t.Run("given stack coordinate resolution", func(t *testing.T) {
		emptyDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(emptyDir, ".git"), 0o755))

		t.Run("when --project is omitted outside any Pulumi repo, then ErrProjectNotFound is returned", func(t *testing.T) {
			// Arrange
			client := &Client{WorkDir: emptyDir, EnvLookup: envMap(nil), Runner: &fakeRunner{}}

			// Act
			_, _, _, err := client.ResolveStackCoordinate(context.Background(), "", "", "")

			// Assert
			require.ErrorIs(t, err, ErrProjectNotFound)
		})

		t.Run("when resolving platform, shared, and preview tiers, then canonical coordinates and org are resolved", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec osx.ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 2 && spec.Args[1] == "ls" {
						return `[{"name":"cloudvoyant/platform/platform"},{"name":"cloudvoyant/premise-io-shared/shared"}]`, nil
					}
					return "", errors.New("not git")
				},
			}
			client := &Client{
				WorkDir:   emptyDir,
				EnvLookup: envMap(map[string]string{"PULUMI_BACKEND_URL": "gs://org-state"}),
				Runner:    runner,
			}

			// Act
			platRef, platProj, platEnv, platErr := client.ResolveStackCoordinate(context.Background(), "platform", "", "")
			sharedRef, sharedProj, sharedEnv, sharedErr := client.ResolveStackCoordinate(context.Background(), "premise-io", "shared", "")
			envRef, envProj, envTier, envErr := client.ResolveStackCoordinate(context.Background(), "premise-io", "preview-pr-42", "")

			// Assert
			require.NoError(t, platErr)
			require.Equal(t, "cloudvoyant/platform/platform", platRef)
			require.Equal(t, "platform", platProj)
			require.Equal(t, "platform", platEnv)

			require.NoError(t, sharedErr)
			require.Equal(t, "cloudvoyant/premise-io-shared/shared", sharedRef)
			require.Equal(t, "premise-io", sharedProj)
			require.Equal(t, "shared", sharedEnv)

			require.NoError(t, envErr)
			require.Equal(t, "cloudvoyant/premise-io/preview-pr-42", envRef)
			require.Equal(t, "premise-io", envProj)
			require.Equal(t, "preview-pr-42", envTier)

			var sawBackendEnv bool
			for _, c := range runner.calls {
				if c.Name == "pulumi" && strings.Contains(strings.Join(c.Env, "\n"), "PULUMI_BACKEND_URL=gs://org-state") {
					sawBackendEnv = true
				}
			}
			require.True(t, sawBackendEnv)
		})
	})

	t.Run("given manifest attributes with secrets", func(t *testing.T) {
		attrs := map[string]string{
			"url":                    "https://api.based.cloudvoyant.io",
			"protectionBypassSecret": "super-secret-value",
			"kubeconfig":             "apiVersion: v1",
			"connectionString":       "postgres://u:p@h/db",
		}

		t.Run("when showSecrets is false, then secret-like keys are redacted", func(t *testing.T) {
			// Act
			got := RedactAttributes(attrs, false)

			// Assert
			require.Equal(t, "https://api.based.cloudvoyant.io", got["url"])
			require.Equal(t, "<redacted>", got["protectionBypassSecret"])
			require.Equal(t, "<redacted>", got["kubeconfig"])
			require.Equal(t, "<redacted>", got["connectionString"])
		})

		t.Run("when showSecrets is true, then raw values are preserved", func(t *testing.T) {
			// Act
			got := RedactAttributes(attrs, true)

			// Assert
			require.Equal(t, "super-secret-value", got["protectionBypassSecret"])
			require.Equal(t, "apiVersion: v1", got["kubeconfig"])
		})
	})
}
