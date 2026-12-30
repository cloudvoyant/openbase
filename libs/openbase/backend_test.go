package openbase

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Fixtures -------------------------------------------------------------------

func deployTestYAMLStack(t *testing.T, backendURL, dirName, stackName, yamlContent string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), dirName)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Pulumi.yaml"), []byte(yamlContent), 0o644))
	env := []string{"PULUMI_BACKEND_URL=" + backendURL, "PULUMI_SKIP_UPDATE_CHECK=true"}
	_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", backendURL}, Dir: dir, Env: env})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", stackName, "--non-interactive"}, Dir: dir, Env: env})
	require.NoError(t, err)
	_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", stackName, "--yes", "--non-interactive", "--skip-preview"}, Dir: dir, Env: env})
	require.NoError(t, err)
}

func setupTestBackend(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	backendDir := filepath.Join(root, "backend")
	homeDir := filepath.Join(root, "pulumi-home")
	require.NoError(t, os.MkdirAll(backendDir, 0o755))
	require.NoError(t, os.MkdirAll(homeDir, 0o755))
	t.Setenv("PULUMI_HOME", homeDir)
	t.Setenv("PULUMI_CONFIG_PASSPHRASE", "")
	return "file://" + filepath.ToSlash(backendDir), root
}

// Tests ----------------------------------------------------------------------

func TestBackendAndClient(t *testing.T) {
	t.Run("given a Client with multiple named backends and an injected slog.Logger", func(t *testing.T) {
		backendURL, emptyRoot := setupTestBackend(t)
		require.NoError(t, os.MkdirAll(filepath.Join(emptyRoot, ".git"), 0o755))
		deployTestYAMLStack(t, backendURL, "platform", "platform", `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          baseDomain: based.cloudvoyant.io
          protectionBypassHeader: x-openbase-protection-bypass
          protectionBypassSecret: live-bypass-secret
          kubeconfig: "apiVersion: v1\nkind: Config\n"
`)
		deployTestYAMLStack(t, backendURL, "difflab-shared", "shared", `name: difflab-io-shared
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      db:
        kind: neon-project
        attributes:
          projectId: neon-123
`)
		deployTestYAMLStack(t, backendURL, "difflab-pr", "preview-pr-42", `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      web:
        kind: k8s-service
        attributes:
          url: https://difflab-pr-42.based.cloudvoyant.io
          visibility: public
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
`)

		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		client := NewClient(
			BackendConfig{Name: "primary", Tenant: "cloudvoyant", URL: backendURL},
			emptyRoot,
			WithLogger(logger),
			WithBackend(BackendConfig{Name: "secondary", Tenant: "acme", URL: "file:///unused"}),
		)

		t.Run("when resolving named and unknown backends, then registered backends resolve and unknown names fail", func(t *testing.T) {
			// Act
			primary, err1 := client.Backend("primary")
			secondary, err2 := client.Backend("secondary")
			_, err3 := client.Backend("missing")

			// Assert
			require.NoError(t, err1)
			require.Equal(t, "cloudvoyant", primary.Tenant)
			require.NoError(t, err2)
			require.Equal(t, "acme", secondary.Tenant)
			require.ErrorIs(t, err3, ErrBackendNotFound)
		})

		t.Run("when querying projects, stack coordinates, and platform cluster against the real local Pulumi backend", func(t *testing.T) {
			// Act
			b := client.DefaultBackend()
			groups, listErr := client.ListProjects(context.Background())
			ref, proj, env, coordErr := b.ResolveStackCoordinate(context.Background(), "difflab-io", "preview-pr-42", "")
			outs, outErr := b.ReadStackOutputs(context.Background(), ref)
			kc, target, kcErr := b.FetchPlatformKubeconfig(context.Background(), "")
			_, _, _, missingProjErr := b.ResolveStackCoordinate(context.Background(), "", "", "")

			// Assert
			t.Run("then projects are grouped in canonical tier order", func(t *testing.T) {
				require.NoError(t, listErr)
				require.Len(t, groups, 2)
				require.Equal(t, "platform", groups[0].Project)
				require.Equal(t, "difflab-io", groups[1].Project)
				require.Equal(t, []string{"shared", "preview-pr-42"}, groups[1].Stacks)
			})

			t.Run("then stack coordinates, outputs, kubeconfig, and slog exec traces succeed", func(t *testing.T) {
				require.NoError(t, coordErr)
				require.Equal(t, "organization/difflab-io/preview-pr-42", ref)
				require.Equal(t, "difflab-io", proj)
				require.Equal(t, "preview-pr-42", env)
				require.NoError(t, outErr)
				require.Contains(t, outs.Manifest.Resources, "web")
				require.NoError(t, kcErr)
				require.Equal(t, "platform:k8s", target)
				require.Contains(t, kc, "apiVersion: v1")
				require.ErrorIs(t, missingProjErr, ErrProjectNotFound)
				require.Contains(t, logBuf.String(), `"msg":"osx.exec.done"`)
			})
		})
	})
}
