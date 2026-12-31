package vercel_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
)

// Public API -----------------------------------------------------------------

func TestVercelWebApp(t *testing.T) {
	t.Run("given vercel.WebApp specs", func(t *testing.T) {
		t.Run("when deploying a preview WebApp with GCP WIFBroker, then it creates a federated SA, Deployment, and squat-proof Alias", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()
			urlCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				app, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					Secrets:           map[string]pulumi.StringInput{"SESSION_SECRET": pulumi.String("s3cr3t")},
					VercelProjectID:   pulumi.String("prj_123"),
					VercelProjectName: "openbase-storefront",
					TeamSlug:          "cloudvoyant",
					SourceDir:         ".",
					Brokers: []core.IdentityBroker{
						gcp.WIFBroker{
							GCPProject:   pulumi.String("cloudvoyant-openbase"),
							PoolName:     pulumi.String("projects/123/locations/global/workloadIdentityPools/pool"),
							OIDCProvider: pulumi.String("projects/123/locations/global/workloadIdentityPools/pool/providers/vercel-oidc"),
						},
					},
				})
				if err != nil {
					return err
				}
				app.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-22", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			assertVercelEq(t, "preview alias URL", <-urlCh, "https://openbase-storefront-pr-22-cloudvoyant.vercel.app")
			mocks.assertCount(t, "gcp:serviceaccount/account:Account", 1)
			mocks.assertCount(t, "gcp:serviceaccount/iAMMember:IAMMember", 1)
			mocks.assertCount(t, "vercel:index/deployment:Deployment", 1)
			mocks.assertCount(t, "vercel:index/alias:Alias", 1)
		})

		t.Run("when resolving projectName and teamSlug from LookupProject, then stage computes the team-scoped alias URL", func(t *testing.T) {
			// Arrange.
			urlCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				shared, err := openbase.LookupShared(ctx)
				if err != nil {
					return err
				}
				app, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					Project: vercel.LookupProject(shared, "web"),
				})
				if err != nil {
					return err
				}
				app.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "stage", newVercelMocks()))

			// Assert.
			requireVercelNoErr(t, err)
			assertVercelEq(t, "stage alias URL from LookupProject", <-urlCh, "https://openbase-storefront-stage-cloudvoyant.vercel.app")
		})

		t.Run("when Project and VercelProjectID are both omitted, then NewWebApp resolves DefaultShared automatically and fails with ErrProjectSourceRequired when shared has no vercel project", func(t *testing.T) {
			// Arrange / Act.
			errAuto := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, e := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{})
				return e
			}, pulumi.WithMocks("storefront", "dev", newVercelMocks()))

			errMissing := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, e := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{})
				return e
			}, pulumi.WithMocks("storefront", "dev", &emptyStackRefVercelMocks{}))

			// Assert.
			requireVercelNoErr(t, errAuto)
			if !errors.Is(errMissing, vercel.ErrProjectSourceRequired) {
				t.Fatalf("expected ErrProjectSourceRequired, got %v", errMissing)
			}
		})

		t.Run("when linking BlobStore into a dev WebApp, then it auto-wires BLOB_BASE_URL and skips duplicate BLOB_READ_WRITE_TOKEN ProjectEnvironmentVariable", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				shared, err := openbase.LookupShared(ctx)
				if err != nil {
					return err
				}
				vProj := vercel.LookupProject(shared, "web")
				blobs, err := vercel.NewBlobStore(ctx, "uploads", &vercel.BlobStoreArgs{
					Project:            vProj,
					BlobReadWriteToken: pulumi.String("vercel_blob_rw_tok"),
				})
				if err != nil {
					return err
				}
				_, err = vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					Project: vProj,
					Links:   []core.Resource{blobs},
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", mocks))

			// Assert (OB_ENVIRONMENT + auto-injected BLOB_BASE_URL; duplicate BLOB_READ_WRITE_TOKEN skipped).
			requireVercelNoErr(t, err)
			mocks.assertCount(t, "vercel:index/projectEnvironmentVariable:ProjectEnvironmentVariable", 2)
		})

		t.Run("when WebApp configures CDNConfig with a linked BlobStore, then staging merges images and headers into vercel.json without mutating SourceDir", func(t *testing.T) {
			// Arrange.
			srcDir := t.TempDir()
			origCfg := `{"rewrites":[{"source":"/","destination":"/api/app"}]}`
			requireVercelNoErr(t, os.WriteFile(filepath.Join(srcDir, "vercel.json"), []byte(origCfg), 0o600))
			mocks := newVercelMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				blobs, err := vercel.NewBlobStore(ctx, "uploads", &vercel.BlobStoreArgs{
					VercelProjectID:    pulumi.String("prj_123"),
					BlobReadWriteToken: pulumi.String("vercel_blob_rw_tok"),
				})
				if err != nil {
					return err
				}
				_, err = vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
					SourceDir:       srcDir,
					Links:           []core.Resource{blobs},
					CDN: &vercel.CDNConfig{
						EnableImageOptimization: true,
						CacheControl:            "public, s-maxage=3600",
					},
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			assertStagedVercelJSON(t, srcDir, mocks.lastDirPath, origCfg)
		})

		t.Run("when deploying preview with BaseDomain and ExtraDomains, then it binds {project}-{previewId}.{baseDomain} and extra aliases without registering Production ProjectDomains", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()
			urlCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				app, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
					BaseDomain:      "vercel.cloudvoyant.io",
					ExtraDomains:    []string{"pr22.storefront.io"},
					SourceDir:       ".",
				})
				if err != nil {
					return err
				}
				app.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-22", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			assertVercelEq(t, "preview baseDomain URL", <-urlCh, "https://storefront-pr-22.vercel.cloudvoyant.io")
			mocks.assertCount(t, "vercel:index/projectDomain:ProjectDomain", 0)
			mocks.assertCount(t, "vercel:index/alias:Alias", 2)
		})

		t.Run("when deploying stage with SkipStageEnvironment, then it skips conflicting preview ProjectEnvironmentVariables and deploys via DeploymentArgs.Environment", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				shared, err := openbase.LookupShared(ctx)
				if err != nil {
					return err
				}
				_, err = vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					Project:              vercel.LookupProject(shared, "web"),
					Env:                  map[string]pulumi.StringInput{"KINDE_ISSUER_URL": pulumi.String("https://prod.kinde.com")},
					SkipStageEnvironment: true,
					SourceDir:            ".",
				})
				return err
			}, pulumi.WithMocks("storefront", "stage", mocks))

			// Assert.
			requireVercelNoErr(t, err)
			mocks.assertCount(t, "vercel:index/projectEnvironmentVariable:ProjectEnvironmentVariable", 0)
			mocks.assertCount(t, "vercel:index/deployment:Deployment", 1)
			mocks.assertCount(t, "vercel:index/alias:Alias", 1)
		})

		t.Run("when Visibility is unset or internal", func(t *testing.T) {
			// Arrange.
			var pubSvc, intSvc core.ServiceResource

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				a, err := vercel.NewWebApp(ctx, "web-pub", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
				})
				if err != nil {
					return err
				}
				b, err := vercel.NewWebApp(ctx, "web-int", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
					Visibility:      core.VisibilityInternal,
				})
				if err != nil {
					return err
				}
				pubSvc, intSvc = a, b
				return nil
			}, pulumi.WithMocks("storefront", "dev", newVercelMocks()))
			requireVercelNoErr(t, err)

			t.Run("then unset Visibility defaults to core.VisibilityPublic", func(t *testing.T) {
				// Assert.
				if pubSvc.ServiceVisibility() != core.VisibilityPublic {
					t.Fatalf("default visibility = %q, want public", pubSvc.ServiceVisibility())
				}
			})

			t.Run("then explicit internal Visibility exposes core.VisibilityInternal", func(t *testing.T) {
				// Assert.
				if intSvc.ServiceVisibility() != core.VisibilityInternal {
					t.Fatalf("internal visibility = %q, want internal", intSvc.ServiceVisibility())
				}
			})
		})

		t.Run("when Visibility is invalid, then NewWebApp returns core.ErrInvalidVisibility", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := vercel.NewWebApp(ctx, "web-bad", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
					Visibility:      "external-only",
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", newVercelMocks()))

			// Assert.
			if !errors.Is(err, core.ErrInvalidVisibility) {
				t.Fatalf("expected ErrInvalidVisibility, got %v", err)
			}
		})

		t.Run("when linking a gcp.Bucket into vercel.WebApp on dev, then LinkBindings auto-wire STORAGE_BUCKET and STORAGE_BUCKET_URL", func(t *testing.T) {
			// Arrange.
			mocks := newVercelMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
					ProjectName:     "storefront",
					Environment:     "dev",
					BucketNamespace: "cv-openbase",
				})
				if err != nil {
					return err
				}
				_, err = vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
					VercelProjectID: pulumi.String("prj_123"),
					Links:           []core.Resource{bkt},
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", mocks))

			// Assert (OB_ENVIRONMENT + STORAGE_BUCKET + STORAGE_BUCKET_URL + GCP_PROJECT_ID).
			requireVercelNoErr(t, err)
			mocks.assertCount(t, "vercel:index/projectEnvironmentVariable:ProjectEnvironmentVariable", 4)
		})
	})
}

// Private helpers ------------------------------------------------------------

func assertStagedVercelJSON(t *testing.T, srcDir, stagedPath, origCfg string) {
	t.Helper()
	if stagedPath == "" || stagedPath == srcDir {
		t.Fatalf("expected distinct staged dir, got %q", stagedPath)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stagedPath) })
	rawStaged, err := os.ReadFile(filepath.Join(stagedPath, "vercel.json"))
	requireVercelNoErr(t, err)
	var parsed map[string]any
	requireVercelNoErr(t, json.Unmarshal(rawStaged, &parsed))
	if _, ok := parsed["rewrites"]; !ok {
		t.Fatal("expected existing rewrites to be preserved in staged vercel.json")
	}
	imgs, ok := parsed["images"].(map[string]any)
	if !ok {
		t.Fatalf("expected images object in staged vercel.json, got %s", string(rawStaged))
	}
	if patterns, _ := imgs["remotePatterns"].([]any); len(patterns) == 0 {
		t.Fatalf("expected remotePatterns for linked BlobStore, got %s", string(rawStaged))
	}
	if _, ok := parsed["headers"]; !ok {
		t.Fatalf("expected CDN headers in staged vercel.json, got %s", string(rawStaged))
	}
	rawOrig, err := os.ReadFile(filepath.Join(srcDir, "vercel.json"))
	requireVercelNoErr(t, err)
	assertVercelEq(t, "source vercel.json unchanged", string(rawOrig), origCfg)
}

type emptyStackRefVercelMocks struct{}

func (*emptyStackRefVercelMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	outs := a.Inputs.Copy()
	if a.TypeToken == "pulumi:pulumi:StackReference" {
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{})
	}
	return a.Name + "_id", outs, nil
}

func (*emptyStackRefVercelMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}
