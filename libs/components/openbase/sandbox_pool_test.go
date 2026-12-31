package openbase_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

// Public API -----------------------------------------------------------------

func TestSandboxPoolUnit(t *testing.T) {
	t.Run("given openbase.NewSandboxPool with automatic cluster placement", func(t *testing.T) {
		t.Run("when Cluster is omitted on a platform with Default: true, then SandboxPool provisions namespace, quota, network policy, and SandboxTemplate cleanly", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			tmplCh := make(chan string, 1)
			var hasK8sEscapeHatch bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				pool, err := openbase.NewSandboxPool(ctx, "agents", &openbase.SandboxPoolArgs{
					BaseImage:        pulumi.String("ghcr.io/cloudvoyant/agent:v1"),
					RuntimeClassName: "gvisor",
					MaxSandboxes:     5,
				})
				if err != nil {
					return err
				}
				hasK8sEscapeHatch = pool.K8s() != nil && pool.K8s().SandboxTemplate != nil
				pool.TemplateName.ApplyT(func(v string) string { tmplCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasK8sEscapeHatch)
			require.Equal(t, "difflab-io-dev-agents", <-tmplCh)
			require.Equal(t, 1, mocks.count("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate"))
			require.Equal(t, 1, mocks.count("kubernetes:networking.k8s.io/v1:NetworkPolicy"))
		})
	})
}
