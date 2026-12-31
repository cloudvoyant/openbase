package openbase

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestK8sHelpers(t *testing.T) {
	t.Run("given a platform manifest with two k8s-cluster entries", func(t *testing.T) {
		manifest := Manifest{
			Resources: map[string]ManifestResource{
				"k8s-nonprod": {Kind: "k8s-cluster", Attributes: map[string]string{"clusterId": "org-nonprod", "kubeconfig": "kc-nonprod"}},
				"k8s-prod":    {Kind: "k8s-cluster", Attributes: map[string]string{"clusterId": "org-prod", "kubeconfig": "kc-prod"}},
			},
		}

		t.Run("when selecting without alias or clusterId, then ErrAmbiguousResource is returned", func(t *testing.T) {
			// Act
			_, err := SelectClusterFromManifest(manifest, "", "")

			// Assert
			require.ErrorIs(t, err, ErrAmbiguousResource)
		})

		t.Run("when selecting by explicit alias or clusterId, then the matching cluster is returned", func(t *testing.T) {
			// Act
			byAlias, err1 := SelectClusterFromManifest(manifest, "k8s-prod", "")
			byID, err2 := SelectClusterFromManifest(manifest, "", "org-nonprod")

			// Assert
			require.NoError(t, err1)
			require.Equal(t, "kc-prod", byAlias.Attributes["kubeconfig"])
			require.NoError(t, err2)
			require.Equal(t, "kc-nonprod", byID.Attributes["kubeconfig"])
		})
	})

	t.Run("given a platform manifest with multiple openbase-cluster entries where one is marked default=true", func(t *testing.T) {
		manifest := Manifest{
			Resources: map[string]ManifestResource{
				"gcp-shared": {Kind: "openbase-cluster", Attributes: map[string]string{"clusterId": "org-gcp-shared", "default": "true", "kubeconfig": "kc-gcp"}},
				"aws-prod":   {Kind: "openbase-cluster", Attributes: map[string]string{"clusterId": "org-aws-prod", "default": "false", "kubeconfig": "kc-aws"}},
			},
		}

		t.Run("when selecting without alias, then the unique default=true openbase-cluster is returned", func(t *testing.T) {
			// Act
			cl, err := SelectClusterFromManifest(manifest, "", "")

			// Assert
			require.NoError(t, err)
			require.Equal(t, "gcp-shared", cl.Name)
			require.Equal(t, "kc-gcp", cl.Attributes["kubeconfig"])
		})
	})

	t.Run("given a non-Kubernetes platform manifest with only GCP and Vercel accounts", func(t *testing.T) {
		manifest := Manifest{
			Resources: map[string]ManifestResource{
				"gcp":    {Kind: "gcp-account", Attributes: map[string]string{"gcpProject": "org-gcp"}},
				"vercel": {Kind: "vercel-account", Attributes: map[string]string{"teamId": "team_123"}},
			},
		}

		t.Run("when inspecting platform accounts and selecting a cluster, then accounts resolve and cluster selection returns ErrResourceNotFound", func(t *testing.T) {
			// Act
			accounts := ExtractPlatformAccounts(manifest)
			_, err := SelectClusterFromManifest(manifest, "", "")

			// Assert
			require.Len(t, accounts, 2)
			require.Equal(t, "gcp", accounts[0].Provider)
			require.Equal(t, "vercel", accounts[1].Provider)
			require.ErrorIs(t, err, ErrResourceNotFound)
		})
	})

	t.Run("given kubectl JSON outputs for nodes and Gateways", func(t *testing.T) {
		t.Run("when parsing nodes and gateways, then ready counts and programmed flags are extracted", func(t *testing.T) {
			// Arrange
			nodesJSON := `{"items":[{"status":{"conditions":[{"type":"Ready","status":"True"}]}},{"status":{"conditions":[{"type":"Ready","status":"False"}]}}]}`
			gwJSON := `{"items":[{"metadata":{"namespace":"openbase-gateway","name":"k8s-public"},"spec":{"gatewayClassName":"eg"},"status":{"addresses":[{"value":"34.1.2.3"}],"conditions":[{"type":"Programmed","status":"True"}]}}]}`

			// Act
			ready, total := ParseNodesStatus(nodesJSON)
			gws := ParseGatewaysStatus(gwJSON)

			// Assert
			require.Equal(t, 1, ready)
			require.Equal(t, 2, total)
			require.Len(t, gws, 1)
			require.Equal(t, "k8s-public", gws[0].Name)
			require.Equal(t, "34.1.2.3", gws[0].Address)
			require.True(t, gws[0].Programmed)
		})
	})
}
