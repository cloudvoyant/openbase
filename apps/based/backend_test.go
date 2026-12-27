package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// Fixtures -------------------------------------------------------------------

type fakeRunner struct {
	mu      sync.Mutex
	calls   []ExecSpec
	handler func(ctx context.Context, spec ExecSpec) (string, error)
	stream  func(ctx context.Context, spec ExecSpec) error
}

func (f *fakeRunner) Run(ctx context.Context, spec ExecSpec) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()
	if f.handler != nil {
		return f.handler(ctx, spec)
	}
	return "", nil
}

func (f *fakeRunner) RunStreaming(ctx context.Context, spec ExecSpec) error {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()
	if f.stream != nil {
		return f.stream(ctx, spec)
	}
	return nil
}

func (f *fakeRunner) recordedCalls() []ExecSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ExecSpec(nil), f.calls...)
}

func envMap(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// Tests ----------------------------------------------------------------------

func TestBackendContextAndManifest(t *testing.T) {
	t.Run("given repository config files in nested directories", func(t *testing.T) {
		t.Run("when infra/env/Pulumi.yaml exists with backend.url, then project and backend are inferred from a subdirectory", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "infra", "env"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "apps", "web"), 0o755))
			pulumiYAML := "name: difflab-io # app project\nruntime: go\nbackend:\n  url: gs://cloudvoyant-pulumi-state\n"
			require.NoError(t, os.WriteFile(filepath.Join(root, "infra", "env", "Pulumi.yaml"), []byte(pulumiYAML), 0o644))

			// Act
			ctx := discoverRepoContext(filepath.Join(root, "apps", "web"))

			// Assert
			require.Equal(t, "difflab-io", ctx.Project)
			require.Equal(t, "gs://cloudvoyant-pulumi-state", ctx.BackendURL)
		})

		t.Run("when only infra/shared/Pulumi.yaml exists, then the -shared suffix is stripped", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "infra", "shared"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, "infra", "shared", "Pulumi.yaml"), []byte("name: premise-io-shared\nruntime: go\n"), 0o644))

			// Act
			ctx := discoverRepoContext(root)

			// Assert
			require.Equal(t, "premise-io", ctx.Project)
		})

		t.Run("when only premise.yaml exists, then workspace.name is used as fallback", func(t *testing.T) {
			// Arrange
			root := t.TempDir()
			require.NoError(t, os.MkdirAll(filepath.Join(root, ".git"), 0o755))
			premiseYAML := "workspace:\n  name: openbase\n  schema-version: \"0.3\"\n"
			require.NoError(t, os.WriteFile(filepath.Join(root, "premise.yaml"), []byte(premiseYAML), 0o644))

			// Act
			ctx := discoverRepoContext(root)

			// Assert
			require.Equal(t, "openbase", ctx.Project)
		})
	})

	t.Run("given stack coordinate resolution outside any repository", func(t *testing.T) {
		emptyDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(emptyDir, ".git"), 0o755))

		t.Run("when --project and --env are omitted, then ErrProjectNotFound is returned", func(t *testing.T) {
			// Arrange
			opts := &CLIOptions{
				WorkDir:   emptyDir,
				EnvLookup: envMap(nil),
				Runner:    &fakeRunner{},
			}

			// Act
			_, _, _, err := opts.resolveStackCoordinate(context.Background(), "", "", "")

			// Assert
			require.ErrorIs(t, err, ErrProjectNotFound)
		})

		t.Run("when resolving shared and platform tiers, then canonical Pulumi coordinates are built", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 2 && spec.Args[0] == "stack" && spec.Args[1] == "ls" {
						return `[{"name":"cloudvoyant/platform/platform"},{"name":"cloudvoyant/premise-io-shared/shared"}]`, nil
					}
					return "", errors.New("not git")
				},
			}
			opts := &CLIOptions{
				WorkDir:   emptyDir,
				EnvLookup: envMap(map[string]string{"PULUMI_BACKEND_URL": "gs://org-state"}),
				Runner:    runner,
			}

			// Act
			platRef, platProj, platEnv, platErr := opts.resolveStackCoordinate(context.Background(), "platform", "", "")
			sharedRef, sharedProj, sharedEnv, sharedErr := opts.resolveStackCoordinate(context.Background(), "premise-io", "shared", "")
			envRef, envProj, envTier, envErr := opts.resolveStackCoordinate(context.Background(), "premise-io", "preview-pr-42", "")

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

			var pulumiCall ExecSpec
			for _, c := range runner.recordedCalls() {
				if c.Name == "pulumi" {
					pulumiCall = c
					break
				}
			}
			require.True(t, strings.Contains(strings.Join(pulumiCall.Env, "\n"), "PULUMI_BACKEND_URL=gs://org-state"))
		})
	})

	t.Run("given manifest attributes with secrets and non-secrets", func(t *testing.T) {
		attrs := map[string]string{
			"url":                    "https://api.gcp.cloudvoyant.io",
			"protectionBypassSecret": "super-secret-value",
			"kubeconfig":             "apiVersion: v1",
			"connectionString":       "postgres://u:p@h/db",
		}

		t.Run("when showSecrets is false, then secret-like keys are redacted", func(t *testing.T) {
			// Act
			got := redactAttributes(attrs, false)

			// Assert
			require.Equal(t, "https://api.gcp.cloudvoyant.io", got["url"])
			require.Equal(t, "<redacted>", got["protectionBypassSecret"])
			require.Equal(t, "<redacted>", got["kubeconfig"])
			require.Equal(t, "<redacted>", got["connectionString"])
		})

		t.Run("when showSecrets is true, then all raw values are preserved", func(t *testing.T) {
			// Act
			got := redactAttributes(attrs, true)

			// Assert
			require.Equal(t, "super-secret-value", got["protectionBypassSecret"])
			require.Equal(t, "apiVersion: v1", got["kubeconfig"])
		})
	})
}
