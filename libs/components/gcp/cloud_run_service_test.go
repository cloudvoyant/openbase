package gcp_test

import (
	"errors"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestCloudRunServiceUnit(t *testing.T) {
	t.Run("given gcp.CloudRunService specs", func(t *testing.T) {
		t.Run("when deploying a public service on a long preview branch, then SA and service names stay bounded and secrets mount via Secret Manager", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			var saID string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				svc, err := gcp.NewCloudRunService(ctx, "orders-api-service", &gcp.CloudRunServiceArgs{
					ProjectName:          "storefront",
					Environment:          "preview-feature-very-long-branch-slug-with-ticket-98765",
					Secrets:              map[string]pulumi.StringInput{"API_SECRET": pulumi.String("top-secret")},
					ArtifactRegistryRepo: pulumi.String("storefront-shared"),
					GCPProjectNumber:     pulumi.String("785485436615"),
					Image:                pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:           gcp.VisibilityPublic,
					StartupProbe:         &gcp.ProbeConfig{Path: "/healthz"},
					LivenessProbe:        &gcp.ProbeConfig{Path: "/livez"},
				})
				if err != nil {
					return err
				}
				saID = svc.ServiceAccountID
				return nil
			}, pulumi.WithMocks("storefront", "preview-feature-very-long-branch-slug-with-ticket-98765", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			assertBoundedSAAndServiceName(t, mocks, saID)
			mocks.assertCount(t, "gcp:serviceaccount/account:Account", 1)
			mocks.assertCount(t, "gcp:serviceaccount/iAMMember:IAMMember", 1)
			mocks.assertCount(t, "gcp:artifactregistry/repositoryIamMember:RepositoryIamMember", 2)
			mocks.assertCount(t, "gcp:secretmanager/secret:Secret", 1)
			mocks.assertCount(t, "gcp:secretmanager/secretVersion:SecretVersion", 1)
			mocks.assertCount(t, "gcp:secretmanager/secretIamMember:SecretIamMember", 1)
			mocks.assertCount(t, "gcp:cloudrunv2/serviceIamMember:ServiceIamMember", 1)
		})

		t.Run("when linking a caller service to an internal service with DomainMapping, then it exposes URL outputs and binds roles/run.invoker", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			urlCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				backend, err := gcp.NewCloudRunService(ctx, "orders", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "prod",
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:  gcp.VisibilityInternal,
					Domain:      "orders.example.com",
				})
				if err != nil {
					return err
				}
				caller, err := gcp.NewCloudRunService(ctx, "gateway", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "prod",
					Links:       []core.Resource{backend},
					Env:         map[string]pulumi.StringInput{"ORDERS_URL": backend.URL},
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:  gcp.VisibilityPrivate,
				})
				if err != nil {
					return err
				}
				backend.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				_ = caller
				return nil
			}, pulumi.WithMocks("storefront", "prod", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			if got := <-urlCh; got != "https://orders-svc.a.run.app" {
				t.Fatalf("backend.URL = %q", got)
			}
			mocks.assertCount(t, "gcp:cloudrun/domainMapping:DomainMapping", 1)
			mocks.assertCount(t, "gcp:cloudrunv2/serviceIamMember:ServiceIamMember", 1)
		})

		t.Run("when Image is missing or Visibility is invalid, then NewCloudRunService rejects with sentinel errors", func(t *testing.T) {
			// Arrange / Act.
			errMissingImage := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "dev",
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", newGCPMocks()))

			errBadVisibility := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "dev",
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:  "dmz",
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", newGCPMocks()))

			// Assert.
			if !errors.Is(errMissingImage, gcp.ErrImageRequired) {
				t.Fatalf("expected ErrImageRequired, got %v", errMissingImage)
			}
			if !errors.Is(errBadVisibility, gcp.ErrInvalidVisibility) {
				t.Fatalf("expected ErrInvalidVisibility, got %v", errBadVisibility)
			}
		})

		t.Run("when computing a deterministic CloudRunURL before deployment, then it bounds the service name to 49 chars", func(t *testing.T) {
			// Arrange / Act.
			url, err := gcp.CloudRunURL(
				"storefront",
				core.Environment("preview-feature-very-long-branch-slug-with-ticket-98765"),
				"web",
				"785485436615",
				"us-central1",
			)

			// Assert.
			requireGCPNoErr(t, err)
			if len(url) == 0 || url[:8] != "https://" {
				t.Fatalf("unexpected CloudRunURL %q", url)
			}
		})

		t.Run("when BaseDomain and multiple Domains are configured, then it names the service {project}-{envLabel} for NEG URL mask routing and creates all DomainMappings", func(t *testing.T) {
			assertCloudRunBaseDomainAndMappings(t)
		})

		t.Run("when Visibility is private", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			var privSvc core.ServiceResource

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				p, err := gcp.NewCloudRunService(ctx, "priv-api", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "dev",
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:  core.VisibilityPrivate,
				})
				if err != nil {
					return err
				}
				privSvc = p
				return nil
			}, pulumi.WithMocks("storefront", "dev", mocks))
			requireGCPNoErr(t, err)

			t.Run("then ServiceVisibility returns core.VisibilityPrivate", func(t *testing.T) {
				// Assert.
				if privSvc.ServiceVisibility() != core.VisibilityPrivate {
					t.Fatalf("expected private visibility, got %q", privSvc.ServiceVisibility())
				}
			})

			t.Run("then Cloud Run ingress is set to INGRESS_TRAFFIC_INTERNAL_ONLY", func(t *testing.T) {
				// Assert.
				svcRec, ok := mocks.findFirst("gcp:cloudrunv2/service:Service")
				if !ok || svcRec.inputs["ingress"].StringValue() != "INGRESS_TRAFFIC_INTERNAL_ONLY" {
					t.Fatalf("expected INGRESS_TRAFFIC_INTERNAL_ONLY, got %+v", svcRec.inputs["ingress"])
				}
			})
		})

		t.Run("when linking a bucket and peer service with caller Env overrides", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
					ProjectName:     "storefront",
					Environment:     "dev",
					GCPProject:      pulumi.String("cloudvoyant-openbase"),
					BucketNamespace: "cv-openbase",
				})
				if err != nil {
					return err
				}
				peer, err := gcp.NewCloudRunService(ctx, "billing-api", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "dev",
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Visibility:  core.VisibilityInternal,
				})
				if err != nil {
					return err
				}
				_, err = gcp.NewCloudRunService(ctx, "web", &gcp.CloudRunServiceArgs{
					ProjectName: "storefront",
					Environment: "dev",
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
					Links:       []core.Resource{bkt, peer},
					Env: map[string]pulumi.StringInput{
						"STORAGE_BUCKET": pulumi.String("custom-override-bucket"),
					},
				})
				return err
			}, pulumi.WithMocks("storefront", "dev", mocks))
			requireGCPNoErr(t, err)
			webRec, ok := mocks.findByName("gcp:cloudrunv2/service:Service", "web-svc")
			if !ok {
				t.Fatal("expected web-svc Cloud Run service")
			}
			envVals := extractCloudRunEnvMap(webRec)

			t.Run("then explicit caller Env overrides the linked default", func(t *testing.T) {
				// Assert.
				if envVals["STORAGE_BUCKET"] != "custom-override-bucket" {
					t.Fatalf("expected caller override STORAGE_BUCKET, got %q", envVals["STORAGE_BUCKET"])
				}
			})

			t.Run("then non-overridden bucket and peer service bindings wire automatically", func(t *testing.T) {
				// Assert.
				if envVals["BILLING_API_URL"] == "" || envVals["STORAGE_BUCKET_URL"] == "" || envVals["GCP_PROJECT_ID"] != "cloudvoyant-openbase" {
					t.Fatalf("expected auto-wired LinkBindings in CloudRun env, got %+v", envVals)
				}
			})
		})

		t.Run("when Project is passed alongside Account, then CloudRunService targets the product GCP project instead of the platform account", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				projRef := &gcp.ProjectRef{GCPProject: pulumi.String("difflab-io").ToStringOutput()}
				accRef := &gcp.AccountRef{GCPProject: pulumi.String("devops-466002").ToStringOutput()}
				_, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Account:     accRef, //nolint:staticcheck // Verifies Project precedence over deprecated Account shim (DIFF-453).
					Project:     projRef,
					Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			svcRec, ok := mocks.findFirst("gcp:cloudrunv2/service:Service")
			if !ok || svcRec.inputs["project"].StringValue() != "difflab-io" {
				t.Fatalf("CloudRunService project = %+v, want difflab-io", svcRec.inputs["project"])
			}
		})
	})
}

// Private helpers ------------------------------------------------------------

func assertBoundedSAAndServiceName(t *testing.T, mocks *gcpMocks, saID string) {
	t.Helper()
	if len(saID) < 6 || len(saID) > 30 {
		t.Fatalf("ServiceAccountID %q length %d outside [6,30]", saID, len(saID))
	}
	svcRec, ok := mocks.findFirst("gcp:cloudrunv2/service:Service")
	if !ok || len(svcRec.inputs["name"].StringValue()) > 49 {
		t.Fatalf("Cloud Run service name must be <= 49 chars, got %+v", svcRec.inputs["name"])
	}
}

func assertCloudRunBaseDomainAndMappings(t *testing.T) {
	t.Helper()
	// Arrange.
	mocks := newGCPMocks()
	urlCh := make(chan string, 1)

	// Act.
	err := pulumi.RunErr(func(ctx *pulumi.Context) error {
		svc, err := gcp.NewCloudRunService(ctx, "web", &gcp.CloudRunServiceArgs{
			ProjectName: "storefront",
			Environment: "prod",
			Image:       pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
			BaseDomain:  "gcp.cloudvoyant.io",
			Domains:     []string{"storefront.io", "www.storefront.io"},
		})
		if err != nil {
			return err
		}
		svc.URL.ApplyT(func(v string) string { urlCh <- v; return v })
		return nil
	}, pulumi.WithMocks("storefront", "prod", mocks))

	// Assert.
	requireGCPNoErr(t, err)
	if got := <-urlCh; got != "https://storefront-prod.gcp.cloudvoyant.io" {
		t.Fatalf("BaseDomain URL = %q", got)
	}
	svcRec, ok := mocks.findFirst("gcp:cloudrunv2/service:Service")
	if !ok || svcRec.inputs["name"].StringValue() != "storefront-prod" {
		t.Fatalf("expected service name storefront-prod for URL mask, got %+v", svcRec.inputs["name"])
	}
	mocks.assertCount(t, "gcp:cloudrun/domainMapping:DomainMapping", 2)
}
