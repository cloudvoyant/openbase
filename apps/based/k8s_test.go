package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Tests ----------------------------------------------------------------------

func TestK8sCommands(t *testing.T) {
	t.Run("given a real local Pulumi backend with a platform stack exporting k8s-cluster kubeconfig", func(t *testing.T) {
		bctx := setupRealBackendContext(t, map[[2]string]string{
			{"platform", "platform"}: `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    resources:
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          kubeconfig: "apiVersion: v1\nkind: Config\nclusters:\n- name: platform-gke\n"
`,
		})

		t.Run("when running based k8s kubeconfig --write, then platform kubeconfig is written with 0600 permissions", func(t *testing.T) {
			// Arrange
			outFile := filepath.Join(t.TempDir(), "platform.kubeconfig")
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "kubeconfig", "--write", outFile})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), "Wrote kubeconfig to "+outFile)
			data, readErr := os.ReadFile(outFile)
			require.NoError(t, readErr)
			require.Contains(t, string(data), "platform-gke")
			info, statErr := os.Stat(outFile)
			require.NoError(t, statErr)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		})

		t.Run("when rendering a ClusterStatus table, then nodes, GatewayClass, controllers, and Gateways are formatted", func(t *testing.T) {
			// Arrange
			var out bytes.Buffer
			status := &openbase.ClusterStatus{
				Target:          "platform:k8s",
				NodesReady:      1,
				NodesTotal:      1,
				GatewayClass:    "eg",
				GatewayAccepted: true,
				EnvoyGateway:    "ready (1/1)",
				KnativeServing:  "not-installed",
				AgentSandbox:    "not-installed",
				Gateways: []openbase.GatewaySummary{
					{Namespace: "openbase-gateway", Name: "k8s-public", ClassName: "eg", Address: "34.1.2.3", Programmed: true},
				},
			}

			// Act
			err := renderK8sStatus(&out, status)

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), "platform:k8s")
			require.Contains(t, out.String(), "eg (accepted=true)")
			require.Contains(t, out.String(), "k8s-public")
			require.Contains(t, out.String(), "34.1.2.3")
		})
	})
}
