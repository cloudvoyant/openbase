package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Tests ----------------------------------------------------------------------

func TestK8sCommands(t *testing.T) {
	t.Run("given a platform stack exporting a k8s-cluster kubeconfig", func(t *testing.T) {
		platformOutput := `{
			"openbaseManifest": {
				"org": "organization",
				"resources": {
					"k8s": {
						"kind": "k8s-cluster",
						"attributes": {
							"clusterId": "org-k8s",
							"kubeconfig": "apiVersion: v1\nkind: Config\nclusters:\n- name: platform-gke"
						}
					}
				}
			}
		}`

		t.Run("when running based k8s status --json, then node, GatewayClass, Gateway, and controller readiness are reported", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec osx.ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 4 && spec.Args[1] == "output" {
						return platformOutput, nil
					}
					return mockK8sStatusHandler(spec)
				},
			}
			cmd := NewRootCommand(testBasedContext(runner, "organization"))
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "status", "--json"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			var status K8sClusterStatus
			require.NoError(t, json.Unmarshal(out.Bytes(), &status))
			require.Equal(t, "platform:k8s", status.Target)
			require.Equal(t, 1, status.NodesReady)
			require.True(t, status.GatewayAccepted)
			require.Equal(t, "ready (1/1)", status.EnvoyGateway)
			require.Equal(t, "not-installed", status.KnativeServing)
			require.Len(t, status.Gateways, 1)
			require.Equal(t, "k8s-public", status.Gateways[0].Name)
		})

		t.Run("when running based k8s kubeconfig --write, then platform kubeconfig is written with 0600 permissions", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec osx.ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 4 && spec.Args[1] == "output" {
						return platformOutput, nil
					}
					return "", nil
				},
			}
			outFile := filepath.Join(t.TempDir(), "platform.kubeconfig")
			cmd := NewRootCommand(testBasedContext(runner, "organization"))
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
	})
}

// Private helpers ------------------------------------------------------------

func mockK8sStatusHandler(spec osx.ExecSpec) (string, error) {
	joined := strings.Join(spec.Args, " ")
	switch {
	case strings.Contains(joined, "get nodes"):
		return `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`, nil
	case strings.Contains(joined, "get gatewayclass"):
		return "True", nil
	case strings.Contains(joined, "get gateway "):
		return `{"items":[{"metadata":{"namespace":"openbase-gateway","name":"k8s-public"},"spec":{"gatewayClassName":"eg"},"status":{"addresses":[{"value":"10.96.0.10"}],"conditions":[{"type":"Programmed","status":"True"}]}}]}`, nil
	case strings.Contains(joined, "envoy-gateway-system"):
		return "1/1", nil
	default:
		return "", os.ErrNotExist
	}
}
