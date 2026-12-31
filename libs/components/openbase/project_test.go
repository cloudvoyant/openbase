package openbase_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

// Public API -----------------------------------------------------------------

func TestProjectUnit(t *testing.T) {
	t.Run("given openbase.NewProject on infra/shared", func(t *testing.T) {
		t.Run("when DefaultCluster is set on the shared stack, then it exports DefaultCluster for infra/env placement", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			clusterCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				proj, err := openbase.NewProject(ctx, "openbase", &openbase.ProjectArgs{
					DefaultCluster: "aws-prod",
				})
				if err != nil {
					return err
				}
				proj.DefaultCluster.ApplyT(func(v string) string { clusterCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "aws-prod", <-clusterCh)
		})

		t.Run("when called on a non-shared stack, then NewProject fails with core.ErrInvalidEnvironment", func(t *testing.T) {
			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewProject(ctx, "openbase", &openbase.ProjectArgs{
					DefaultCluster: "gcp-shared",
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", newOpenBaseMocks()))

			// Assert.
			require.ErrorIs(t, err, core.ErrInvalidEnvironment)
		})
	})
}
