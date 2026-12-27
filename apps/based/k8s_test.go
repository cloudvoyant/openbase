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
)

// Tests ----------------------------------------------------------------------

func TestK8sUpDownCommands(t *testing.T) {
	t.Run("given mocked kind and kubectl runners", func(t *testing.T) {
		t.Run("when running based k8s up with Envoy Gateway and --agent-sandbox, then cluster and manifests are applied", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec ExecSpec) (string, error) {
					if spec.Name == "kind" && len(spec.Args) >= 2 && spec.Args[1] == "kubeconfig" {
						return "apiVersion: v1\nkind: Config\n", nil
					}
					return "", nil
				},
			}
			cmd := NewRootCommand(&CLIOptions{Runner: runner, EnvLookup: envMap(nil)})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "up", "--name", "demo-local", "--agent-sandbox"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), `Created kind cluster "demo-local"`)
			require.Contains(t, out.String(), `Installing Envoy Gateway`)
			require.Contains(t, out.String(), `Installing kubernetes-sigs/agent-sandbox`)
			require.True(t, recordedCallContains(runner, "kind create cluster --name demo-local"))
			require.True(t, recordedCallContains(runner, envoyGatewayManifestURL))
			require.True(t, recordedCallContains(runner, agentSandboxManifestURL))
		})

		t.Run("when running based k8s down, then kind delete cluster is executed", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{}
			cmd := NewRootCommand(&CLIOptions{Runner: runner, EnvLookup: envMap(nil)})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "down", "--name", "demo-local"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), `Deleted local kind cluster "demo-local"`)
			calls := runner.recordedCalls()
			require.Len(t, calls, 1)
			require.Equal(t, []string{"delete", "cluster", "--name", "demo-local"}, calls[0].Args)
		})
	})
}

func TestK8sStatusCommand(t *testing.T) {
	t.Run("given a healthy local kind cluster with Envoy Gateway and a programmed Gateway", func(t *testing.T) {
		runner := &fakeRunner{
			handler: mockK8sStatusHandler,
		}

		t.Run("when running based k8s status --local --json, then node, GatewayClass, Gateway, and controller readiness are reported", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(&CLIOptions{Runner: runner, EnvLookup: envMap(nil)})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "status", "--local", "--json"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			var status K8sClusterStatus
			require.NoError(t, json.Unmarshal(out.Bytes(), &status))
			require.Equal(t, "kind:openbase-local", status.Target)
			require.Equal(t, 1, status.NodesReady)
			require.True(t, status.GatewayAccepted)
			require.Equal(t, "ready (1/1)", status.EnvoyGateway)
			require.Equal(t, "not-installed", status.KnativeServing)
			require.Len(t, status.Gateways, 1)
			require.Equal(t, "k8s-public", status.Gateways[0].Name)
		})
	})
}

func TestK8sKubeconfigCommand(t *testing.T) {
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

		t.Run("when running based k8s kubeconfig --platform --write, then kubeconfig is written with 0600 permissions", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{
				handler: func(_ context.Context, spec ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 4 && spec.Args[1] == "output" {
						return platformOutput, nil
					}
					return "", nil
				},
			}
			outFile := filepath.Join(t.TempDir(), "platform.kubeconfig")
			cmd := NewRootCommand(&CLIOptions{Runner: runner, Org: "organization", EnvLookup: envMap(nil)})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"k8s", "kubeconfig", "--platform", "--write", outFile})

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

		t.Run("when passing both --local and --platform, then ErrConflictingClusterFlags is returned", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(&CLIOptions{Runner: &fakeRunner{}, EnvLookup: envMap(nil)})
			cmd.SetArgs([]string{"k8s", "kubeconfig", "--local", "--platform"})

			// Act
			err := cmd.Execute()

			// Assert
			require.ErrorIs(t, err, ErrConflictingClusterFlags)
		})
	})
}

// Private helpers ------------------------------------------------------------

func recordedCallContains(r *fakeRunner, substr string) bool {
	for _, c := range r.recordedCalls() {
		if strings.Contains(c.Name+" "+strings.Join(c.Args, " "), substr) {
			return true
		}
	}
	return false
}

func mockK8sStatusHandler(_ context.Context, spec ExecSpec) (string, error) {
	joined := strings.Join(spec.Args, " ")
	switch {
	case spec.Name == "kind":
		return "apiVersion: v1\nkind: Config\n", nil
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
