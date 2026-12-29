package synthetic_test

import (
	"slices"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/synthetic"
)

// Public API -----------------------------------------------------------------

func TestSyntheticComponents(t *testing.T) {
	t.Run("given synthetic.Storage and synthetic.Service specs in preview-pr-12", func(t *testing.T) {
		t.Run("when registering a Service linked to a branched Storage, then it records consumer grants while caller wires explicit Env", func(t *testing.T) {
			// Arrange.
			bucketCh := make(chan string, 1)
			fallbackCh := make(chan string, 1)
			urlCh := make(chan string, 1)
			var granted []string
			var branchSrc string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				uploads, err := synthetic.NewStorage(ctx, "uploads", &synthetic.StorageArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Branch:      &core.BranchConfig{From: "dev"},
				})
				if err != nil {
					return err
				}
				api, err := synthetic.NewService(ctx, "api", &synthetic.ServiceArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Links:       []core.Resource{uploads},
					Env: map[string]pulumi.StringInput{
						"PRIMARY_BUCKET":  uploads.BucketName,
						"FALLBACK_BUCKET": uploads.FallbackBucketName,
					},
				})
				if err != nil {
					return err
				}
				branchSrc = uploads.BranchSource()
				granted = uploads.GrantedConsumers
				api.ResolvedEnv["PRIMARY_BUCKET"].ApplyT(func(v string) string { bucketCh <- v; return v })
				api.ResolvedEnv["FALLBACK_BUCKET"].ApplyT(func(v string) string { fallbackCh <- v; return v })
				api.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-12", &mockMonitor{}))

			// Assert.
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if branchSrc != "dev" {
				t.Fatalf("BranchSource() = %q, want dev", branchSrc)
			}
			if got := <-bucketCh; got != "storefront-preview-pr-12-uploads" {
				t.Fatalf("bucket = %q", got)
			}
			if got := <-fallbackCh; got != "storefront-dev-uploads" {
				t.Fatalf("fallback = %q", got)
			}
			if got := <-urlCh; got != "https://storefront-preview-pr-12-api.synthetic.local" {
				t.Fatalf("url = %q", got)
			}
			wantGrants := []string{"preview-pr-12:storefront-preview-pr-12-api"}
			if !slices.Equal(granted, wantGrants) {
				t.Fatalf("granted = %v, want %v", granted, wantGrants)
			}
		})

		t.Run("when linking branched storage and a private peer service via BranchConfig and Visibility", func(t *testing.T) {
			// Arrange.
			autoBucketCh := make(chan string, 1)
			fallbackCh := make(chan string, 1)
			peerURLCh := make(chan string, 1)
			var disabledSrc string
			var vis core.Visibility

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				emptySt, err := synthetic.NewStorage(ctx, "empty", &synthetic.StorageArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Branch:      &core.BranchConfig{Disabled: true},
				})
				if err != nil {
					return err
				}
				disabledSrc = emptySt.BranchSource()
				uploads, err := synthetic.NewStorage(ctx, "uploads", &synthetic.StorageArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Branch:      &core.BranchConfig{PreviewFrom: "dev"},
				})
				if err != nil {
					return err
				}
				peer, err := synthetic.NewService(ctx, "premise-api", &synthetic.ServiceArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Visibility:  core.VisibilityPrivate,
				})
				if err != nil {
					return err
				}
				vis = peer.ServiceVisibility()
				web, err := synthetic.NewService(ctx, "web", &synthetic.ServiceArgs{
					ProjectName: "storefront",
					Environment: "preview-pr-12",
					Links:       []core.Resource{uploads, peer},
				})
				if err != nil {
					return err
				}
				web.ResolvedEnv["STORAGE_BUCKET"].ApplyT(func(v string) string { autoBucketCh <- v; return v })
				web.ResolvedEnv["STORAGE_FALLBACK_BUCKET"].ApplyT(func(v string) string { fallbackCh <- v; return v })
				web.ResolvedEnv["PREMISE_API_URL"].ApplyT(func(v string) string { peerURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-12", &mockMonitor{}))
			require.NoError(t, err)
			autoBucket := <-autoBucketCh
			fallbackBucket := <-fallbackCh
			peerURL := <-peerURLCh

			t.Run("then Branch.Disabled clears BranchSource", func(t *testing.T) {
				// Assert.
				require.Empty(t, disabledSrc)
			})

			t.Run("then VisibilityPrivate exposes core.VisibilityPrivate", func(t *testing.T) {
				// Assert.
				require.Equal(t, core.VisibilityPrivate, vis)
			})

			t.Run("then Links auto-wire STORAGE_BUCKET, STORAGE_FALLBACK_BUCKET, and PREMISE_API_URL", func(t *testing.T) {
				// Assert.
				require.Equal(t, "storefront-preview-pr-12-uploads", autoBucket)
				require.Equal(t, "storefront-dev-uploads", fallbackBucket)
				require.Equal(t, "https://storefront-preview-pr-12-premise-api.synthetic.local", peerURL)
			})
		})
	})
}

// Private helpers ------------------------------------------------------------

type mockMonitor struct{}

func (*mockMonitor) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	return a.Name + "_id", a.Inputs, nil
}

func (*mockMonitor) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) { return a.Args, nil }
