package based_e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

func TestBasedK8s(t *testing.T) {
	t.Run("given a platform stack exporting k8s-cluster kubeconfig", func(t *testing.T) {
		// Arrange.
		h := newBasedHarness(t, "k8s")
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
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          kubeconfig: "apiVersion: v1\nkind: Config\nclusters:\n- name: e2e-platform\n"
`)

		t.Run("when running based k8s kubeconfig, then raw YAML prints to stdout and --write creates a 0600 file", func(t *testing.T) {
			// Act.
			kcOut, _, kcCode := h.runBased(t, "k8s", "kubeconfig")
			kcFile := filepath.Join(h.outDir, "platform-kubeconfig.yaml")
			writeOut, _, writeCode := h.runBased(t, "k8s", "kubeconfig", "--write", kcFile)

			// Assert.
			require.Equal(t, 0, kcCode)
			require.Contains(t, kcOut, "name: e2e-platform")
			require.Equal(t, 0, writeCode)
			require.Contains(t, writeOut, "Wrote kubeconfig to "+kcFile)
			info, statErr := os.Stat(kcFile)
			require.NoError(t, statErr)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			h.assertLogArtifacts(t)
		})
	})

	t.Run("given a non-Kubernetes platform stack with only GCP accounts", func(t *testing.T) {
		// Arrange.
		h := newBasedHarness(t, "k8s-none")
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
`)

		t.Run("when running based k8s kubeconfig, then it fails cleanly with manifest resource not found", func(t *testing.T) {
			// Act.
			_, stderr, code := h.runBased(t, "k8s", "kubeconfig")

			// Assert.
			require.NotEqual(t, 0, code)
			require.Contains(t, stderr, "no openbase-cluster or k8s-cluster entry in platform stack")
		})
	})

	if isLiveMode() {
		t.Run("given a real GKE cluster in cloudvoyant-openbase registered in the platform stack", func(t *testing.T) {
			// Arrange.
			h := newBasedHarness(t, "k8s-gke")
			clusterName, location, rawKubeconfig := ensureLiveGKECluster(t, h)
			indentedKC := indentMultilineYAML(rawKubeconfig, 12)
			h.deployYAMLStack(t, "platform", "platform", fmt.Sprintf(`name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: %s
          location: %s
          kubeconfig: |
%s
`, clusterName, location, indentedKC))

			t.Run("when running based --verbose k8s status --json and k8s kubeconfig against the live GKE cluster", func(t *testing.T) {
				// Act.
				statusJSON, stderr, statusCode := h.runBased(t, "--verbose", "k8s", "status", "--json")
				h.writeArtifact(t, "live-gke-status.json", statusJSON)
				statusTable, _, tableCode := h.runBased(t, "k8s", "status")
				h.writeArtifact(t, "live-gke-status.txt", statusTable)
				kcOut, _, kcCode := h.runBased(t, "k8s", "kubeconfig")

				// Assert.
				require.Equal(t, 0, statusCode, "stderr: %s", stderr)
				var status openbase.ClusterStatus
				require.NoError(t, json.Unmarshal([]byte(statusJSON), &status))
				require.Equal(t, "platform:k8s", status.Target)
				require.GreaterOrEqual(t, status.NodesTotal, 1)
				require.GreaterOrEqual(t, status.NodesReady, 1)
				require.Contains(t, stderr, "msg=osx.exec.done")

				require.Equal(t, 0, tableCode)
				require.Contains(t, statusTable, "TARGET")
				require.Contains(t, statusTable, "platform:k8s")
				require.Contains(t, statusTable, "ready")

				require.Equal(t, 0, kcCode)
				require.Contains(t, kcOut, "gke-gcloud-auth-plugin")
				h.assertLogArtifacts(t)
			})
		})
	}
}

// Private helpers ------------------------------------------------------------

func ensureLiveGKECluster(t *testing.T, h *basedHarness) (string, string, string) {
	t.Helper()
	location := testutils.FirstNonEmpty(os.Getenv("OPENBASE_TEST_GKE_LOCATION"), "us-central1-a")
	clusterName := strings.TrimSpace(os.Getenv("OPENBASE_TEST_GKE_CLUSTER"))
	createdByTest := false

	if clusterName == "" {
		clusterName = fmt.Sprintf("openbase-e2e-cli-%d", time.Now().Unix()%100000)
		createdByTest = true
		_, err := osx.Run(context.Background(), osx.ExecSpec{
			Name: "gcloud",
			Args: []string{
				"container", "clusters", "create", clusterName,
				"--project", h.gcpProject,
				"--zone", location,
				"--num-nodes", "1",
				"--machine-type", "e2-small",
				"--disk-size", "30",
				"--quiet",
			},
		})
		require.NoError(t, err)
	}

	if createdByTest && !h.keep {
		t.Cleanup(func() {
			_, _ = osx.Run(context.Background(), osx.ExecSpec{
				Name: "gcloud",
				Args: []string{
					"container", "clusters", "delete", clusterName,
					"--project", h.gcpProject,
					"--zone", location,
					"--quiet",
				},
			})
		})
	}

	kcPath := filepath.Join(h.outDir, "gke-raw-kubeconfig.yaml")
	locFlag := "--zone"
	if strings.Count(location, "-") == 1 {
		locFlag = "--region"
	}
	_, err := osx.Run(context.Background(), osx.ExecSpec{
		Name: "gcloud",
		Args: []string{
			"container", "clusters", "get-credentials", clusterName,
			"--project", h.gcpProject,
			locFlag, location,
		},
		Env: []string{
			"KUBECONFIG=" + kcPath,
			"USE_GKE_GCLOUD_AUTH_PLUGIN=True",
		},
	})
	require.NoError(t, err)
	rawKC, readErr := os.ReadFile(kcPath)
	require.NoError(t, readErr)
	return clusterName, location, string(rawKC)
}

func indentMultilineYAML(raw string, spaces int) string {
	prefix := strings.Repeat(" ", spaces)
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}
