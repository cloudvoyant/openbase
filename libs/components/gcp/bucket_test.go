package gcp

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

func TestBucketUnit(t *testing.T) {
	t.Run("given gcp.Bucket specs across persistent and preview tiers", func(t *testing.T) {
		t.Run("when registering a prod Bucket, then it enables Protect, Backup, and forceDestroy=false", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}
			var meta core.ResourceMeta

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := NewBucket(ctx, "uploads", &BucketArgs{
					ProjectName:     "storefront",
					Environment:     "prod",
					BucketNamespace: "cv-openbase",
					CORS: []BucketCORSRule{
						{Origins: []string{"https://app.example.com"}, Methods: []string{"GET", "PUT"}},
					},
				})
				if err != nil {
					return err
				}
				meta = bkt.OpenBaseMeta()
				return nil
			}, pulumi.WithMocks("storefront", "prod", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, meta.Protected)
			require.True(t, meta.Backup)
			rec, ok := mocks.findFirst("gcp:storage/bucket:Bucket")
			require.True(t, ok)
			require.False(t, rec.inputs["forceDestroy"].BoolValue())
		})

		t.Run("when branching a preview Bucket from dev and linking consumers, then it resolves SeedSource and binds only primary IAM", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}
			primaryCh := make(chan string, 1)
			seedSrcCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := NewBucket(ctx, "uploads", &BucketArgs{
					ProjectName:     "storefront",
					Environment:     "preview-pr-42",
					Branch:          &core.BranchConfig{From: "dev", Source: pulumi.String("cv-openbase-storefront-dev-uploads")},
					BucketNamespace: "cv-openbase",
				})
				if err != nil {
					return err
				}
				bkt.BucketName.ApplyT(func(v string) string { primaryCh <- v; return v })
				bkt.SeedSource.ApplyT(func(v string) string { seedSrcCh <- v; return v })
				return linkPreviewBucketConsumers(ctx, bkt)
			}, pulumi.WithMocks("storefront", "preview-pr-42", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "cv-openbase-storefront-preview-pr-42-uploads", <-primaryCh)
			require.Equal(t, "cv-openbase-storefront-dev-uploads", <-seedSrcCh)
			require.Equal(t, 2, mocks.count("gcp:storage/bucketIAMMember:BucketIAMMember"))
		})

		t.Run("when SeedDisabled is true, then SeedSource is empty and no seed hook is registered", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}
			seedSrcCh := make(chan string, 1)
			var hookRegistered bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := NewBucket(ctx, "uploads", &BucketArgs{
					ProjectName:     "storefront",
					Environment:     "preview-pr-43",
					BucketNamespace: "cv-openbase",
					Seed:            &core.SeedConfig{Disabled: true}, //nolint:staticcheck // Verifies temporary SeedConfig shim for difflab-io (DIFF-451).
				})
				if err != nil {
					return err
				}
				hookRegistered = bkt.SeedHook != nil
				bkt.SeedSource.ApplyT(func(v string) string { seedSrcCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-43", mocks))

			// Assert.
			require.NoError(t, err)
			require.False(t, hookRegistered)
			require.Empty(t, <-seedSrcCh)
		})

		t.Run("when BranchConfig disables preview branching or seeds stage from prod with SeedLimits", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}
			bucketBindingCh := make(chan string, 1)
			urlBindingCh := make(chan string, 1)
			projBindingCh := make(chan string, 1)
			stageSeedSrcCh := make(chan string, 1)
			var disabledSrc string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				emptyPrev, err := NewBucket(ctx, "empty-uploads", &BucketArgs{
					ProjectName:     "storefront",
					Environment:     "preview-pr-44",
					GCPProject:      pulumi.String("cloudvoyant-openbase"),
					BucketNamespace: "cv-openbase",
					Branch:          &core.BranchConfig{Disabled: true},
				})
				if err != nil {
					return err
				}
				disabledSrc = emptyPrev.BranchSource()
				stageBkt, err := NewBucket(ctx, "stage-uploads", &BucketArgs{
					ProjectName:     "storefront",
					Environment:     "stage",
					GCPProject:      pulumi.String("cloudvoyant-openbase"),
					BucketNamespace: "cv-openbase",
					Branch: &core.BranchConfig{
						StageFrom: "prod",
						Source:    pulumi.String("cv-openbase-storefront-prod-stage-uploads"),
						Seed:      &core.SeedLimits{MaxObjects: 250, MaxBytes: 64 << 20},
					},
				})
				if err != nil {
					return err
				}
				stageBkt.SeedSource.ApplyT(func(v string) string { stageSeedSrcCh <- v; return v })
				resolved, err := core.ResolveLinks(core.LinkGrantContext{
					Ctx:         ctx,
					Environment: core.EnvStage,
				}, []core.Resource{stageBkt})
				if err != nil {
					return err
				}
				resolved.Bindings.Env["STORAGE_BUCKET"].ApplyT(func(v string) string { bucketBindingCh <- v; return v })
				resolved.Bindings.Env["STORAGE_BUCKET_URL"].ApplyT(func(v string) string { urlBindingCh <- v; return v })
				resolved.Bindings.Env["GCP_PROJECT_ID"].ApplyT(func(v string) string { projBindingCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "stage", mocks))
			require.NoError(t, err)
			stageSeedSrc := <-stageSeedSrcCh
			bucketBinding := <-bucketBindingCh
			urlBinding := <-urlBindingCh
			projBinding := <-projBindingCh

			t.Run("then Branch.Disabled clears BranchSource on preview", func(t *testing.T) {
				// Assert.
				require.Empty(t, disabledSrc)
			})

			t.Run("then StageFrom resolves the configured SeedSource", func(t *testing.T) {
				// Assert.
				require.Equal(t, "cv-openbase-storefront-prod-stage-uploads", stageSeedSrc)
			})

			t.Run("then Links emit STORAGE_BUCKET, STORAGE_BUCKET_URL, and GCP_PROJECT_ID bindings", func(t *testing.T) {
				// Assert.
				require.Equal(t, "cv-openbase-storefront-stage-stage-uploads", bucketBinding)
				require.Equal(t, "gs://cv-openbase-storefront-stage-stage-uploads", urlBinding)
				require.Equal(t, "cloudvoyant-openbase", projBinding)
			})
		})
	})

	t.Run("given a GCS bucket seeder", func(t *testing.T) {
		t.Run("when source objects fit within limits, then all objects are copied with content-type preserved", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {
						{name: "images/hero.png", size: 128, contentType: "image/png"},
						{name: "seed.txt", size: 16, contentType: "text/plain"},
					},
				},
			}

			// Act.
			res, err := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{
				maxObjects: 10,
				maxBytes:   1024,
			})

			// Assert.
			require.NoError(t, err)
			require.Equal(t, 2, res.copiedObjects)
			require.Equal(t, int64(144), res.copiedBytes)
			require.Equal(t, "image/png", backend.copied["preview-bkt/images/hero.png"])
		})

		t.Run("when source exceeds maxObjects or maxBytes, then seeding fails before copying", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {
						{name: "a.png", size: 600, contentType: "image/png"},
						{name: "b.png", size: 600, contentType: "image/png"},
					},
				},
			}

			// Act.
			_, objErr := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{maxObjects: 1, maxBytes: 10000})
			_, byteErr := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{maxObjects: 10, maxBytes: 1000})

			// Assert.
			require.Error(t, objErr)
			require.Error(t, byteErr)
			require.Empty(t, backend.copied)
		})

		t.Run("when a copy fails, then the error is returned", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {{name: "bad.png", size: 32, contentType: "image/png"}},
				},
				copyErr: errors.New("boom"),
			}

			// Act.
			_, err := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{})

			// Assert.
			require.Error(t, err)
		})
	})
	t.Run("given a gcp.Bucket targeting a dedicated per-product gcp.Project", func(t *testing.T) {
		t.Run("when Project is passed from gcp.LookupProject, then the bucket targets the product GCP project and binds cross-project GKE Workload Identity", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}
			projBindingCh := make(chan string, 1)
			wifPrincipal := "principal://iam.googleapis.com/projects/486452932134/locations/global/workloadIdentityPools/devops-466002.svc.id.goog/subject/ns/difflab-io-dev/sa/web-sa"

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				projRef := &ProjectRef{
					GCPProject:       pulumi.String("difflab-io").ToStringOutput(),
					GCPProjectNumber: pulumi.String("850911899305").ToStringOutput(),
				}
				accRef := &AccountRef{
					GCPProject: pulumi.String("devops-466002").ToStringOutput(),
				}
				bkt, err := NewBucket(ctx, "artifacts", &BucketArgs{
					ProjectName:     "difflab-io",
					Environment:     "dev",
					Account:         accRef, //nolint:staticcheck // Verifies Project precedence over deprecated Account shim (DIFF-453).
					Project:         projRef,
					BucketNamespace: "cv",
				})
				if err != nil {
					return err
				}
				resolved, err := core.ResolveLinks(core.LinkGrantContext{
					Ctx:          ctx,
					ConsumerName: "difflab-io-dev-web",
					Environment:  core.EnvDev,
					Principals: map[string]pulumi.StringOutput{
						"gcp": pulumi.String(wifPrincipal).ToStringOutput(),
					},
				}, []core.Resource{bkt})
				if err != nil {
					return err
				}
				resolved.Bindings.Env["GCP_PROJECT_ID"].ApplyT(func(v string) string { projBindingCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "difflab-io", <-projBindingCh)

			bktRec, ok := mocks.findFirst("gcp:storage/bucket:Bucket")
			require.True(t, ok)
			require.Equal(t, "difflab-io", bktRec.inputs["project"].StringValue())

			iamRec, ok := mocks.findFirst("gcp:storage/bucketIAMMember:BucketIAMMember")
			require.True(t, ok)
			require.Equal(t, "roles/storage.objectAdmin", iamRec.inputs["role"].StringValue())
			require.Equal(t, wifPrincipal, iamRec.inputs["member"].StringValue())
		})

		t.Run("when Project has an empty gcpProject output at runtime even if Account is also provided, then NewBucket fails with ErrProjectGCPProjectRequired instead of falling back to the platform account", func(t *testing.T) {
			// Arrange.
			mocks := &bucketTestMocks{}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				projRef := &ProjectRef{
					GCPProject: pulumi.String("").ToStringOutput(),
				}
				accRef := &AccountRef{
					GCPProject: pulumi.String("devops-466002").ToStringOutput(),
				}
				_, err := NewBucket(ctx, "artifacts", &BucketArgs{
					ProjectName:     "difflab-io",
					Environment:     "dev",
					Account:         accRef, //nolint:staticcheck // Verifies Project precedence over deprecated Account shim (DIFF-453).
					Project:         projRef,
					BucketNamespace: "cv",
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.ErrorIs(t, err, ErrProjectGCPProjectRequired)
		})
	})
}

// Private helpers ------------------------------------------------------------

func linkPreviewBucketConsumers(ctx *pulumi.Context, bkt *Bucket) error {
	if _, err := core.ResolveLinks(core.LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: "storefront-preview-pr-42-api",
		Environment:  "preview-pr-42",
		Subject: core.Subject{
			Provider: "gcp",
			NativeID: pulumi.String("serviceAccount:api@cloudvoyant-openbase.iam.gserviceaccount.com").ToStringOutput(),
		},
	}, []core.Resource{bkt}); err != nil {
		return err
	}
	_, err := core.ResolveLinks(core.LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: "storefront-preview-pr-42-web",
		ConsumerMeta: core.ResourceMeta{
			Name:          "web",
			CanonicalName: "storefront-preview-pr-42-web",
			Project:       "storefront",
			Environment:   "preview-pr-42",
		},
		Environment: "preview-pr-42",
		Subject: core.Subject{
			Provider: "vercel",
			Claims:   map[string]pulumi.StringOutput{"project_id": pulumi.String("prj_123").ToStringOutput()},
		},
		Brokers: []core.IdentityBroker{WIFBroker{
			GCPProject: pulumi.String("cloudvoyant-openbase"),
			PoolName:   pulumi.String("projects/123/locations/global/workloadIdentityPools/pool"),
		}},
	}, []core.Resource{bkt})
	return err
}

type bucketTestRecord struct {
	typeToken string
	inputs    resource.PropertyMap
}

type bucketTestMocks struct {
	mu      sync.Mutex
	records []bucketTestRecord
}

func (m *bucketTestMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := a.Inputs.Copy()
	if a.TypeToken == "pulumi:pulumi:StackReference" {
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{})
	}
	if a.TypeToken == "gcp:storage/bucket:Bucket" {
		outs["url"] = resource.NewStringProperty("gs://" + outs["name"].StringValue())
	}
	if a.TypeToken == "gcp:serviceaccount/account:Account" {
		accountID := outs["accountId"].StringValue()
		outs["email"] = resource.NewStringProperty(accountID + "@cloudvoyant-openbase.iam.gserviceaccount.com")
		outs["name"] = resource.NewStringProperty("projects/cloudvoyant-openbase/serviceAccounts/" + accountID)
	}
	m.records = append(m.records, bucketTestRecord{typeToken: a.TypeToken, inputs: outs})
	return a.Name + "_id", outs, nil
}

func (*bucketTestMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}

func (m *bucketTestMocks) findFirst(typeToken string) (bucketTestRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken {
			return r, true
		}
	}
	return bucketTestRecord{}, false
}

func (m *bucketTestMocks) count(typeToken string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.typeToken == typeToken {
			n++
		}
	}
	return n
}

type fakeGCSSeedBackend struct {
	mu      sync.Mutex
	objects map[string][]gcsObjectMeta
	copied  map[string]string
	copyErr error
}

func (f *fakeGCSSeedBackend) listObjects(_ context.Context, bucket string) ([]gcsObjectMeta, error) {
	return append([]gcsObjectMeta(nil), f.objects[bucket]...), nil
}

func (f *fakeGCSSeedBackend) copyObject(_ context.Context, _, dstBucket string, obj gcsObjectMeta) error {
	if f.copyErr != nil {
		return f.copyErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copied == nil {
		f.copied = make(map[string]string)
	}
	f.copied[dstBucket+"/"+obj.name] = obj.contentType
	return nil
}
