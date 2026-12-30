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

func TestClient(t *testing.T) {
	t.Run("given an org-scoped Client with an injected slog.Logger against a real local Pulumi backend", func(t *testing.T) {
		backendURL, emptyRoot := setupTestBackend(t)
		require.NoError(t, os.MkdirAll(filepath.Join(emptyRoot, ".git"), 0o755))
		deployTestYAMLStack(t, backendURL, "platform", "platform", `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      gcp:
        kind: gcp-account
        attributes:
          gcpProject: cloudvoyant-openbase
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
		client := NewClient(ClientConfig{
			BackendURL: backendURL,
			WorkDir:    emptyRoot,
			Logger:     logger,
		})

		t.Run("when querying Platform, Project Shared, Project Env, ListEnvironments, and CurrentProject directly on Client", func(t *testing.T) {
			// Act
			groups, listErr := client.ListProjects(context.Background())
			projEnvs, envsErr := client.Project("difflab-io").ListEnvironments(context.Background())
			sharedOuts, sharedErr := client.Project("difflab-io").Shared().Outputs(context.Background())
			env, envParseErr := PreviewEnv("pr-42")
			require.NoError(t, envParseErr)
			svcs, envErr := client.Project("difflab-io").Env(env).Services(context.Background())
			envOuts, envOutsErr := client.Project("difflab-io").Env(env).Outputs(context.Background())
			accounts, accErr := client.Platform().Accounts(context.Background())
			providers, provErr := client.Platform().Providers(context.Background())
			clusters, clustersErr := client.Platform().Clusters(context.Background())
			cluster, clusterErr := client.Platform().Cluster(context.Background())
			var kc, target string
			var kcErr error
			if cluster != nil {
				target = cluster.Target()
				kc, kcErr = cluster.Kubeconfig()
			}
			_, missingProjErr := client.CurrentProject()
			_, badEnvErr := client.Project("difflab-io").ResolveEnv(context.Background(), "staging")

			// Assert
			t.Run("then projects and deployable environments are listed in canonical tier order", func(t *testing.T) {
				require.NoError(t, listErr)
				require.Len(t, groups, 2)
				require.Equal(t, "platform", groups[0].Project)
				require.Equal(t, "difflab-io", groups[1].Project)
				require.Equal(t, []string{"shared", "preview-pr-42"}, groups[1].Stacks)
				require.NoError(t, envsErr)
				require.Equal(t, []Environment{Environment("preview-pr-42")}, projEnvs)
			})

			t.Run("then Platform, Shared, Env, kubeconfig, and slog exec traces succeed while invalid env fails", func(t *testing.T) {
				require.NoError(t, sharedErr)
				require.Equal(t, "organization/difflab-io-shared/shared", sharedOuts.StackRef)
				require.Contains(t, sharedOuts.Manifest.Resources, "db")

				require.NoError(t, envErr)
				require.NoError(t, envOutsErr)
				require.Equal(t, "organization/difflab-io/preview-pr-42", envOuts.StackRef)
				require.Equal(t, "difflab-io", envOuts.Project)
				require.Equal(t, "preview-pr-42", envOuts.Env)
				require.Len(t, svcs, 1)
				require.Equal(t, "web", svcs[0].Name)

				require.NoError(t, accErr)
				require.Len(t, accounts, 2)
				require.Equal(t, "gcp", accounts[0].Name)
				require.Equal(t, "k8s", accounts[1].Name)
				require.NoError(t, provErr)
				require.Equal(t, []string{"gcp", "k8s"}, providers)
				require.NoError(t, clustersErr)
				require.Len(t, clusters, 1)
				require.NoError(t, clusterErr)
				require.NoError(t, kcErr)
				require.Equal(t, "platform:k8s", target)
				require.Contains(t, kc, "apiVersion: v1")
				require.ErrorIs(t, missingProjErr, ErrProjectNotFound)
				require.ErrorIs(t, badEnvErr, ErrInvalidEnvironment)
				require.Contains(t, logBuf.String(), `"msg":"osx.exec.done"`)
			})
		})
	})
}
