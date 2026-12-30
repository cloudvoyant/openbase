package based_e2e_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestBasedLookup(t *testing.T) {
	t.Run("given a shared Pulumi state backend with multi-cluster platform and env openbaseManifest stacks", func(t *testing.T) {
		// Arrange.
		h := newBasedHarness(t, "lookup")
		h.deployYAMLStack(t, "platform", "platform", `name: platform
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
      k8s-nonprod:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s-nonprod
          baseDomain: nonprod.based.cloudvoyant.io
          protectionBypassSecret: secret-nonprod
          kubeconfig: "apiVersion: v1\nkind: Config\n"
      k8s-prod:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s-prod
          baseDomain: prod.based.cloudvoyant.io
          protectionBypassSecret: secret-prod
          kubeconfig: "apiVersion: v1\nkind: Config\n"
`)
		h.deployYAMLStack(t, "difflab-dev", "dev", `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      db:
        kind: neon-database
        attributes:
          databaseName: difflab_dev
          connectionString: postgres://e2e:supersecret@neon.tech/difflab_dev
`)

		t.Run("when running ob lookup across platform, dev, repo-inferred, and invalid environments", func(t *testing.T) {
			// Arrange repo Pulumi.yaml for implicit project discovery without --project.
			repoDir := filepath.Join(h.outDir, "inferred-repo")
			require.NoError(t, os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(repoDir, "infra", "env"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(repoDir, "infra", "env", "Pulumi.yaml"), []byte("name: difflab-io\nruntime: go\n"), 0o644))

			// Act.
			platJSON, _, platCode := h.runOB(t, "lookup", "--project", "platform", "--json")
			h.writeArtifact(t, "platform-lookup.json", platJSON)
			platShow, _, showCode := h.runOB(t, "lookup", "--project", "platform", "--json", "--show-secrets")
			rawSecret, _, attrCode := h.runOB(t, "lookup", "k8s-prod", "--project", "platform", "--attr", "protectionBypassSecret")
			_, ambigErr, ambigCode := h.runOB(t, "lookup", "--project", "platform", "--kind", "k8s-cluster", "--attr", "baseDomain")
			inferredOut, _, inferredCode := h.runBasedInDir(t, repoDir, "lookup", "db", "--env", "dev", "--attr", "databaseName")
			_, badEnvErr, badEnvCode := h.runOB(t, "lookup", "--project", "difflab-io", "--env", "staging")

			// Assert.
			t.Run("then secrets are redacted by default and revealed with --show-secrets or explicit --attr", func(t *testing.T) {
				require.Equal(t, 0, platCode)
				require.Contains(t, platJSON, `"kubeconfig": "<redacted>"`)
				require.Contains(t, platJSON, `"protectionBypassSecret": "<redacted>"`)
				require.Equal(t, 0, showCode)
				require.Contains(t, platShow, `"protectionBypassSecret": "secret-prod"`)
				require.Equal(t, 0, attrCode)
				require.Equal(t, "secret-prod\n", rawSecret)
			})

			t.Run("then repo Pulumi.yaml infers project, multi-match --attr rejects ambiguously, and invalid envs fail fast", func(t *testing.T) {
				require.Equal(t, 0, inferredCode)
				require.Equal(t, "difflab_dev\n", inferredOut)
				require.NotEqual(t, 0, ambigCode)
				require.Contains(t, ambigErr, "k8s-nonprod")
				require.Contains(t, ambigErr, "k8s-prod")
				require.NotEqual(t, 0, badEnvCode)
				require.Contains(t, badEnvErr, "invalid environment")
				h.assertLogArtifacts(t)
			})
		})
	})
}
