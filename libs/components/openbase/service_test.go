package openbase_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

// Public API -----------------------------------------------------------------

func TestServiceUnit(t *testing.T) {
	t.Run("given openbase.NewService with memoized DefaultPlatform and DefaultShared", func(t *testing.T) {
		t.Run("when Cluster is omitted on a multi-cluster platform with one Default: true cluster and Links include a gcp.Bucket, then it places on the default cluster and auto-brokers keyless GKE Workload Identity IAM", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			clusterIDCh := make(chan string, 1)
			urlCh := make(chan string, 1)
			var hasK8sEscapeHatch bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := gcp.NewBucket(ctx, "uploads", nil)
				if err != nil {
					return err
				}
				svc, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
					Links: []core.Resource{bkt},
				})
				if err != nil {
					return err
				}
				hasK8sEscapeHatch = svc.K8s() != nil && svc.K8s().KnativeService != nil
				svc.ClusterID.ApplyT(func(v string) string { clusterIDCh <- v; return v })
				svc.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasK8sEscapeHatch)
			require.Equal(t, "cloudvoyant-gcp-shared", <-clusterIDCh)
			require.Equal(t, "https://difflab-io-api-dev.based.cloudvoyant.io", <-urlCh)

			iamRec, ok := mocks.findFirst("gcp:storage/bucketIAMMember:BucketIAMMember")
			require.True(t, ok)
			require.Equal(t, "roles/storage.objectAdmin", iamRec.inputs["role"].StringValue())
			require.Equal(
				t,
				"principal://iam.googleapis.com/projects/486452932134/locations/global/workloadIdentityPools/devops-466002.svc.id.goog/subject/ns/difflab-io-dev/sa/openbase-workload",
				iamRec.inputs["member"].StringValue(),
			)
		})

		t.Run("when shared openbase.Project pins DefaultCluster to aws-prod, then services inherit aws-prod automatically while ClusterName overrides per service", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			mocks.sharedStackOutputs = defaultSharedManifestOutputs("aws-prod")
			defaultClusterCh := make(chan string, 1)
			overrideClusterCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				api, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
				})
				if err != nil {
					return err
				}
				worker, err := openbase.NewService(ctx, "worker", &openbase.ServiceArgs{
					ClusterName: "gcp-shared",
					Image:       pulumi.String("ghcr.io/cloudvoyant/worker:v1"),
				})
				if err != nil {
					return err
				}
				api.ClusterID.ApplyT(func(v string) string { defaultClusterCh <- v; return v })
				worker.ClusterID.ApplyT(func(v string) string { overrideClusterCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "cloudvoyant-aws-prod", <-defaultClusterCh)
			require.Equal(t, "cloudvoyant-gcp-shared", <-overrideClusterCh)
		})

		t.Run("when multiple platform clusters exist with no Default: true and no project pin, then NewService fails fast with core.ErrAmbiguousResource", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			mocks.platformStackOutputs = defaultPlatformManifestOutputs("gcp-shared", false, "aws-prod", false)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.ErrorIs(t, err, core.ErrAmbiguousResource)
		})
	})
}
