package k8s_test

import (
	"errors"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Public API -----------------------------------------------------------------

func TestServiceValidation(t *testing.T) {
	t.Run("given invalid ServiceArgs", func(t *testing.T) {
		t.Run("when Cluster, Image, Protocol, Visibility, or InternalAuth are invalid, then NewService fails fast with sentinel errors", func(t *testing.T) {
			// Arrange.
			errNoCluster := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewService(ctx, "api", &k8s.ServiceArgs{Image: pulumi.String("nginx:latest")})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))

			errNoImage := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))

			errBadProto := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{
					Cluster:  cl,
					Image:    pulumi.String("nginx:latest"),
					Protocol: "ftp",
				})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))

			errFailClosed := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "ops", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					Visibility: k8s.VisibilityInternal,
				})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))

			// Assert.
			require.ErrorIs(t, errNoCluster, k8s.ErrClusterRequired)
			require.ErrorIs(t, errNoImage, k8s.ErrImageRequired)
			require.ErrorIs(t, errBadProto, k8s.ErrInvalidProtocol)
			require.ErrorIs(t, errFailClosed, k8s.ErrInternalAuthRequired)
		})
	})
}

func TestServiceWorkloadsAndEdgeAuth(t *testing.T) {
	t.Run("given multiple k8s.NewService calls in one stack", func(t *testing.T) {
		t.Run("when deployed on dev, then one memoized stack-root Namespace, LimitRange, and RBAC are shared and Knative minScale defaults to 1", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			var webSvc, apiSvc *k8s.Service

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:                  "cloudvoyant",
					Kubeconfig:           pulumi.String("kc"),
					BaseDomain:           pulumi.String("gcp.cloudvoyant.io"),
					DefaultCPURequest:    "120m",
					DefaultMemoryRequest: "300Mi",
				})
				if err != nil {
					return err
				}
				apiSvc, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{
					Cluster:         cl,
					Image:           pulumi.String("ghcr.io/cloudvoyant/api:dev"),
					Port:            8080,
					Protocol:        k8s.ProtocolH2C,
					Visibility:      k8s.VisibilityPrivate,
					AllowedProjects: []string{"difflab-io"},
				})
				if err != nil {
					return err
				}
				webSvc, err = k8s.NewService(ctx, "web", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("ghcr.io/cloudvoyant/web:dev"),
					Port:       3000,
					Visibility: k8s.VisibilityPublic,
					Links:      []core.Resource{apiSvc},
				})
				return err
			}, pulumi.WithMocks("premise-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "premise-io-dev", apiSvc.Namespace)
			require.Equal(t, apiSvc.Namespace, webSvc.Namespace)
			// 1 cluster gateway namespace + 1 memoized stack-root app namespace = 2 namespaces total.
			mocks.assertCount(t, "kubernetes:core/v1:Namespace", 2)
			mocks.assertCount(t, "kubernetes:core/v1:LimitRange", 1)
			mocks.assertCount(t, "kubernetes:core/v1:ServiceAccount", 1)
			mocks.assertCount(t, "kubernetes:rbac.authorization.k8s.io/v1:Role", 1)
			mocks.assertCount(t, "kubernetes:rbac.authorization.k8s.io/v1:RoleBinding", 1)
			mocks.assertCount(t, "kubernetes:serving.knative.dev/v1:Service", 2)
			// Only public web gets an HTTPRoute; private api gets zero HTTPRoute and 1 NetworkPolicy.
			mocks.assertCount(t, "kubernetes:gateway.networking.k8s.io/v1:HTTPRoute", 1)
			mocks.assertCount(t, "kubernetes:networking.k8s.io/v1:NetworkPolicy", 1)

			ksvcs := mocks.find("kubernetes:serving.knative.dev/v1:Service")
			require.Len(t, ksvcs, 2)
			ann := ksvcs[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["metadata"].ObjectValue()["annotations"].ObjectValue()
			require.Equal(t, "1", ann["autoscaling.knative.dev/min-scale"].StringValue())
		})
	})

	t.Run("given a preview-* stack and internal visibility", func(t *testing.T) {
		t.Run("when deploying public preview-* service, then minScale defaults to 0 with 300s idle scale-down and Envoy SecurityPolicies auto-attach", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:           "cloudvoyant",
					Kubeconfig:    pulumi.String("kc"),
					BaseDomain:    pulumi.String("gcp.cloudvoyant.io"),
					TLSSecretName: pulumi.String("wildcard-tls"),
					InternalAuth: &k8s.EdgeAuthConfig{
						OIDCIssuerURL:    pulumi.String("https://staff.cloudvoyant.io"),
						OIDCClientID:     pulumi.String("staff-id"),
						OIDCClientSecret: pulumi.String("staff-sec"),
						JWTIssuerURL:     pulumi.String("https://ci.cloudvoyant.io"),
						BypassSecret:     pulumi.String("bypass-123"),
					},
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "web", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("ghcr.io/cloudvoyant/web:pr-42"),
					Port:       3000,
					Visibility: k8s.VisibilityPublic,
					EdgeAuth:   &k8s.EdgeAuthConfig{PublicPaths: []string{"/api/webhooks/"}},
				})
				return err
			}, pulumi.WithMocks("difflab-io", "preview-pr-42", mocks))

			// Assert.
			require.NoError(t, err)
			ksvcs := mocks.find("kubernetes:serving.knative.dev/v1:Service")
			require.Len(t, ksvcs, 1)
			ann := ksvcs[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["metadata"].ObjectValue()["annotations"].ObjectValue()
			require.Equal(t, "0", ann["autoscaling.knative.dev/min-scale"].StringValue())
			require.Equal(t, "300s", ann["autoscaling.knative.dev/scale-to-zero-pod-retention-period"].StringValue())
			// Bypass + JWT + Browser OIDC SecurityPolicies.
			mocks.assertCount(t, "kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy", 3)
			// Verify HTTPRoute has public-0, bypass, jwt, browser rules.
			routes := mocks.find("kubernetes:gateway.networking.k8s.io/v1:HTTPRoute")
			require.Len(t, routes, 1)
			rules := routes[0].Inputs["spec"].ObjectValue()["rules"].ArrayValue()
			require.Len(t, rules, 4)
			require.Equal(t, "public-0", rules[0].ObjectValue()["name"].StringValue())
			require.Equal(t, "bypass", rules[1].ObjectValue()["name"].StringValue())
			require.Equal(t, "jwt", rules[2].ObjectValue()["name"].StringValue())
			require.Equal(t, "browser", rules[3].ObjectValue()["name"].StringValue())
		})

		t.Run("when DisableKnative is true, then apps/v1 Deployment and core/v1 Service are created instead of Knative ksvc", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Kubeconfig: pulumi.String("kc"),
					BaseDomain: pulumi.String("localtest.me"),
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "worker", &k8s.ServiceArgs{
					Cluster:         cl,
					Image:           pulumi.String("nginx:alpine"),
					Port:            80,
					DisableKnative:  true,
					MinScale:        intPtr(2),
					ProtectPreviews: boolPtr(false),
				})
				return err
			}, pulumi.WithMocks("demo", "preview-pr-7", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "kubernetes:serving.knative.dev/v1:Service", 0)
			mocks.assertCount(t, "kubernetes:apps/v1:Deployment", 1)
			mocks.assertCount(t, "kubernetes:core/v1:Service", 1)
			mocks.assertCount(t, "kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy", 0)
		})
	})
}

func TestServiceClusterAwareLinks(t *testing.T) {
	t.Run("given cluster-aware Links across same and different clusters", func(t *testing.T) {
		t.Run("when linked services share the same clusterId, then Links injects cluster-local DNS; across different clusterIds, it injects HTTPS Gateway URL and rejects private links", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			sameClusterURLCh := make(chan string, 1)
			crossClusterURLCh := make(chan string, 1)

			// Act — same-cluster + cross-cluster public links.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				clA, err := k8s.NewCluster(ctx, "k8s-a", &k8s.ClusterArgs{
					ClusterID:     "cluster-a",
					Kubeconfig:    pulumi.String("kc-a"),
					BaseDomain:    pulumi.String("a.gcp.cloudvoyant.io"),
					TLSSecretName: pulumi.String("tls-a"),
				})
				if err != nil {
					return err
				}
				clB, err := k8s.NewCluster(ctx, "k8s-b", &k8s.ClusterArgs{
					ClusterID:     "cluster-b",
					Kubeconfig:    pulumi.String("kc-b"),
					BaseDomain:    pulumi.String("b.gcp.cloudvoyant.io"),
					TLSSecretName: pulumi.String("tls-b"),
				})
				if err != nil {
					return err
				}
				providerSvc, err := k8s.NewService(ctx, "premise-api", &k8s.ServiceArgs{
					ProjectName:     "premise-io",
					Environment:     "dev",
					Cluster:         clA,
					Image:           pulumi.String("ghcr.io/cloudvoyant/premise:dev"),
					Visibility:      k8s.VisibilityPublic,
					AllowedProjects: []string{"difflab-io"},
				})
				if err != nil {
					return err
				}
				envScope := core.NewLocalResourceScopeRef("org/premise-io/dev", map[string]core.Resource{
					"premise-api": providerSvc,
				})
				lookedUp := k8s.LookupService(envScope, "premise-api")

				sameConsumer, err := k8s.NewService(ctx, "web-same", &k8s.ServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Cluster:     clA,
					Image:       pulumi.String("ghcr.io/cloudvoyant/difflab:dev"),
					Links:       []core.Resource{lookedUp},
				})
				if err != nil {
					return err
				}
				crossConsumer, err := k8s.NewService(ctx, "web-cross", &k8s.ServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Cluster:     clB,
					Image:       pulumi.String("ghcr.io/cloudvoyant/difflab:dev"),
					Links:       []core.Resource{lookedUp},
				})
				if err != nil {
					return err
				}
				sameConsumer.ResolvedEnv["PREMISE_API_URL"].ApplyT(func(v string) string { sameClusterURLCh <- v; return v })
				crossConsumer.ResolvedEnv["PREMISE_API_URL"].ApplyT(func(v string) string { crossClusterURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert same-cluster vs cross-cluster routing.
			require.NoError(t, err)
			require.Equal(t, "http://premise-api-direct.premise-io-dev.svc.cluster.local", <-sameClusterURLCh)
			require.Equal(t, "https://premise-io-premise-api-dev.a.gcp.cloudvoyant.io", <-crossClusterURLCh)

			// Act — cross-cluster link to a VisibilityPrivate service must fail fast.
			errCrossPrivate := pulumi.RunErr(func(ctx *pulumi.Context) error {
				clA, err := k8s.NewCluster(ctx, "k8s-a", &k8s.ClusterArgs{ClusterID: "cluster-a", Kubeconfig: pulumi.String("kc-a")})
				if err != nil {
					return err
				}
				clB, err := k8s.NewCluster(ctx, "k8s-b", &k8s.ClusterArgs{ClusterID: "cluster-b", Kubeconfig: pulumi.String("kc-b")})
				if err != nil {
					return err
				}
				privSvc, err := k8s.NewService(ctx, "secret-api", &k8s.ServiceArgs{
					ProjectName: "premise-io",
					Environment: "dev",
					Cluster:     clA,
					Image:       pulumi.String("ghcr.io/cloudvoyant/secret:dev"),
					Visibility:  k8s.VisibilityPrivate,
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "caller", &k8s.ServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Cluster:     clB,
					Image:       pulumi.String("ghcr.io/cloudvoyant/caller:dev"),
					Links:       []core.Resource{privSvc},
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", newK8sMocks()))

			// Assert.
			require.Error(t, errCrossPrivate)
			require.True(t, errors.Is(errCrossPrivate, k8s.ErrCrossClusterPrivateLink), "expected ErrCrossClusterPrivateLink, got: %v", errCrossPrivate)
		})
	})
}

func TestServiceWorkloadIdentityBucketLink(t *testing.T) {
	t.Run("given a gcp.Bucket linked into k8s.NewService", func(t *testing.T) {
		t.Run("when GCPServiceAccount is set, then BucketIAMMember and STORAGE_BUCKET env are bound", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			bktEnvCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				bkt, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
				})
				if err != nil {
					return err
				}
				web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
					ProjectName:       "difflab-io",
					Environment:       "dev",
					Cluster:           cl,
					Image:             pulumi.String("ghcr.io/cloudvoyant/web:dev"),
					GCPServiceAccount: pulumi.String("difflab-web@cloudvoyant-openbase.iam.gserviceaccount.com"),
					Links:             []core.Resource{bkt},
				})
				if err != nil {
					return err
				}
				web.ResolvedEnv["STORAGE_BUCKET"].ApplyT(func(v string) string { bktEnvCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "difflab-io-dev-artifacts", <-bktEnvCh)
			mocks.assertCount(t, "gcp:storage/bucketIAMMember:BucketIAMMember", 1)
			sas := mocks.find("kubernetes:core/v1:ServiceAccount")
			foundWI := false
			for _, sa := range sas {
				ann := sa.Inputs["metadata"].ObjectValue()["annotations"]
				if ann.IsObject() && ann.ObjectValue()["iam.gke.io/gcp-service-account"] == resource.NewStringProperty("difflab-web@cloudvoyant-openbase.iam.gserviceaccount.com") {
					foundWI = true
				}
			}
			require.True(t, foundWI, "expected Workload Identity annotation on ServiceAccount")
		})
	})
}

func TestServiceOIDCRedirectAndCookieDomain(t *testing.T) {
	t.Run("given Envoy Gateway OIDC browser SecurityPolicy generation", func(t *testing.T) {
		t.Run("when OIDCRedirectURL and OIDCCookieDomain are configured on Cluster.InternalAuth via LookupCluster, then spec.oidc emits fixed redirectURL and cookieDomain", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:           "cloudvoyant",
					Kubeconfig:    pulumi.String("kc"),
					BaseDomain:    pulumi.String("gcp.cloudvoyant.io"),
					TLSSecretName: pulumi.String("wildcard-tls"),
					InternalAuth: &k8s.EdgeAuthConfig{
						OIDCIssuerURL:    pulumi.String("https://accounts.google.com"),
						OIDCClientID:     pulumi.String("google-staff-client"),
						OIDCClientSecret: pulumi.String("google-staff-secret"),
						OIDCRedirectURL:  pulumi.String("https://auth.gcp.cloudvoyant.io/oauth2/callback"),
						OIDCCookieDomain: pulumi.String("gcp.cloudvoyant.io"),
						BypassSecret:     pulumi.String("bypass-123"),
					},
				})
				if err != nil {
					return err
				}
				plat := core.NewLocalAccountScopeRef("org/platform/platform", map[string]core.AccountResource{
					"k8s": cl,
				})
				_, err = k8s.NewService(ctx, "web", &k8s.ServiceArgs{
					Cluster:    k8s.LookupCluster(plat, "k8s"),
					Image:      pulumi.String("ghcr.io/cloudvoyant/web:pr-42"),
					Visibility: k8s.VisibilityPublic,
				})
				return err
			}, pulumi.WithMocks("difflab-io", "preview-pr-42", mocks))

			// Assert.
			require.NoError(t, err)
			oidc := findBrowserOIDCSpec(t, mocks)
			require.Equal(t, "https://auth.gcp.cloudvoyant.io/oauth2/callback", oidc["redirectURL"].StringValue())
			require.Equal(t, "gcp.cloudvoyant.io", oidc["cookieDomain"].StringValue())
		})

		t.Run("when OIDCRedirectURL and OIDCCookieDomain are omitted, then spec.oidc falls back to service externalURL callback without cookieDomain", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:           "cloudvoyant",
					Kubeconfig:    pulumi.String("kc"),
					BaseDomain:    pulumi.String("gcp.cloudvoyant.io"),
					TLSSecretName: pulumi.String("wildcard-tls"),
					InternalAuth: &k8s.EdgeAuthConfig{
						OIDCIssuerURL:    pulumi.String("https://staff.cloudvoyant.io"),
						OIDCClientID:     pulumi.String("staff-client"),
						OIDCClientSecret: pulumi.String("staff-secret"),
						BypassSecret:     pulumi.String("bypass-123"),
					},
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "web", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("ghcr.io/cloudvoyant/web:pr-42"),
					Visibility: k8s.VisibilityPublic,
				})
				return err
			}, pulumi.WithMocks("difflab-io", "preview-pr-42", mocks))

			// Assert.
			require.NoError(t, err)
			oidc := findBrowserOIDCSpec(t, mocks)
			require.Equal(t, "https://difflab-io-pr-42.gcp.cloudvoyant.io/oauth2/callback", oidc["redirectURL"].StringValue())
			_, hasCookieDomain := oidc["cookieDomain"]
			require.False(t, hasCookieDomain, "expected cookieDomain to be omitted when OIDCCookieDomain is empty")
		})
	})
}

func findBrowserOIDCSpec(t *testing.T, mocks *k8sMocks) resource.PropertyMap {
	t.Helper()
	policies := mocks.find("kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy")
	for _, pol := range policies {
		if pol.Name == "web-browser-policy" {
			return pol.Inputs["spec"].ObjectValue()["oidc"].ObjectValue()
		}
	}
	t.Fatalf("web-browser-policy SecurityPolicy not found in %d policies", len(policies))
	return nil
}
