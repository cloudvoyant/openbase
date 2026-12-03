package vercel_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
)

// Public API -----------------------------------------------------------------

func TestBlobStorePerEnvIsolationAndSeeding(t *testing.T) {
	t.Run("given vercel.BlobStore specs across stage and preview tiers", func(t *testing.T) {
		t.Run("when provisioning stage and preview BlobStores, then each env creates its own store and connection and preview resolves SeedSourceToken", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()
			baseURLCh := make(chan string, 1)
			seedTokCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				stageStore, err := vercel.NewBlobStore(ctx, "uploads-stage", &vercel.BlobStoreArgs{
					ProjectName:              "storefront",
					Environment:              "stage",
					VercelProjectID:          pulumi.String("prj_1"),
					StageCustomEnvironmentID: pulumi.String("env_stage_1"),
					BlobReadWriteToken:       pulumi.String("vercel_blob_rw_stage"),
				})
				if err != nil {
					return err
				}
				stageStore.BlobBaseURL.ApplyT(func(v string) string { baseURLCh <- v; return v })

				prevStore, err := vercel.NewBlobStore(ctx, "uploads-preview", &vercel.BlobStoreArgs{
					ProjectName:        "storefront",
					Environment:        "preview-pr-9",
					BranchFrom:         "dev",
					VercelProjectID:    pulumi.String("prj_1"),
					BlobReadWriteToken: pulumi.String("vercel_blob_rw_prev"),
					Seed:               &core.SeedConfig{Source: pulumi.String("vercel_blob_rw_dev")},
				})
				if err != nil {
					return err
				}
				prevStore.SeedSourceToken.ApplyT(func(v string) string { seedTokCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "stage", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			mocks.assertCount(t, "vercel:index/blobStore:BlobStore", 2)
			mocks.assertCount(t, "vercel:index/blobProjectConnection:BlobProjectConnection", 2)
			mocks.assertCount(t, "vercel:index/projectEnvironmentVariable:ProjectEnvironmentVariable", 2)
			assertVercelEq(t, "derived BLOB_BASE_URL", <-baseURLCh, "https://abcxyz.public.blob.vercel-storage.com")
			assertVercelEq(t, "seed source token", <-seedTokCh, "vercel_blob_rw_dev")
		})

		t.Run("when SeedDisabled is true, then SeedSourceToken is empty", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()
			seedTokCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				prevStore, err := vercel.NewBlobStore(ctx, "uploads", &vercel.BlobStoreArgs{
					ProjectName:     "storefront",
					Environment:     "preview-pr-10",
					BranchFrom:      "dev",
					VercelProjectID: pulumi.String("prj_1"),
					Seed: &core.SeedConfig{
						Disabled: true,
						Source:   pulumi.String("vercel_blob_rw_dev"),
					},
				})
				if err != nil {
					return err
				}
				prevStore.SeedSourceToken.ApplyT(func(v string) string { seedTokCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-10", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			assertVercelEq(t, "seed source token", <-seedTokCh, "")
		})
	})
}
