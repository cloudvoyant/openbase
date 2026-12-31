package k8s_test

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// TestMain tears down the shared local kind cluster (if booted) after all package tests complete.
func TestMain(m *testing.M) {
	code := m.Run()
	testutils.TeardownSharedKind()
	os.Exit(code)
}

// Integration tests (live kind — label: "kind") ------------------------------

func TestClusterIntegration(t *testing.T) {
	h := testutils.RequireKind(t)

	t.Run("given a live kind cluster with Envoy Gateway", func(t *testing.T) {
		// Arrange — deploy organization platform stack exporting primary ("k8s") and secondary ("k8s-secondary") cluster aliases.
		ensurePlatformStack(t, h)

		t.Run("when NewCluster provisions PublicGateway, InternalAuth (RedirectURL + CookieDomain), and LimitRange defaults", func(t *testing.T) {
			// Act — look up the exported cluster through a downstream stack via openbase.LookupPlatform + k8s.LookupCluster.
			lookupRes := h.UpStack(t, "cluster-lookup-check", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				cl := k8s.LookupCluster(plat, "k8s")
				ctx.Export("clusterId", cl.ClusterID)
				ctx.Export("baseDomain", cl.BaseDomain)
				ctx.Export("gatewayNamespace", cl.GatewayNamespace)
				ctx.Export("publicGatewayName", cl.PublicGatewayName)
				ctx.Export("protectionBypassSecret", cl.ProtectionBypassSecret)
				return nil
			})

			// Assert.
			t.Run("then the openbase-gateway Namespace exists with OpenBase account labels", func(t *testing.T) {
				out := h.Kubectl(t, "get", "ns", "openbase-gateway", "--show-labels")
				require.Contains(t, out, "openbase-tier=account")
				require.Contains(t, out, "app.kubernetes.io/managed-by=openbase")
			})

			t.Run("then PublicGateway is Accepted by Envoy Gateway", func(t *testing.T) {
				status := strings.TrimSpace(h.Kubectl(t, "get", "gateway", "k8s-public", "-n", "openbase-gateway",
					"-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"))
				require.Equal(t, "True", status)
			})

			t.Run("then LookupCluster resolves clusterId and baseDomain without secret taint", func(t *testing.T) {
				require.Equal(t, "openbase-int-k8s", testutils.OutputStr(lookupRes.Outputs, "clusterId"))
				require.False(t, lookupRes.Outputs["clusterId"].Secret)
				require.Equal(t, "localtest.me", testutils.OutputStr(lookupRes.Outputs, "baseDomain"))
				require.False(t, lookupRes.Outputs["baseDomain"].Secret)
				require.Equal(t, "openbase-gateway", testutils.OutputStr(lookupRes.Outputs, "gatewayNamespace"))
				require.Equal(t, "k8s-public", testutils.OutputStr(lookupRes.Outputs, "publicGatewayName"))
			})

			t.Run("then LookupCluster resolves protectionBypassSecret as a secret output", func(t *testing.T) {
				require.True(t, lookupRes.Outputs["protectionBypassSecret"].Secret)
				require.Equal(t, testutils.KindBypassSecret, testutils.OutputStr(lookupRes.Outputs, "protectionBypassSecret"))
			})
		})

		t.Run("when two named cluster aliases (k8s, k8s-secondary) exist in platform", func(t *testing.T) {
			// Act.
			res := h.UpStack(t, "cluster-alias-check", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				sec := k8s.LookupCluster(plat, "k8s-secondary")
				ctx.Export("secondaryClusterId", sec.ClusterID)
				ctx.Export("secondaryBaseDomain", sec.BaseDomain)
				return nil
			})

			// Assert.
			t.Run("then LookupCluster resolves the targeted cluster alias", func(t *testing.T) {
				require.Equal(t, "openbase-int-k8s-secondary", testutils.OutputStr(res.Outputs, "secondaryClusterId"))
				require.Equal(t, "secondary.localtest.me", testutils.OutputStr(res.Outputs, "secondaryBaseDomain"))
			})
		})
	})
}

// Unit tests (security & robustness) -----------------------------------------

func TestClusterUnit(t *testing.T) {
	t.Run("given multiple clusters in openbaseManifest", func(t *testing.T) {
		t.Run("when LookupCluster omits alias, then it fails with core.ErrAmbiguousResource", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				nonProd, err := k8s.NewCluster(ctx, "k8s-nonprod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kubeconfig-nonprod"),
					BaseDomain: pulumi.String("nonprod.gcp.cloudvoyant.io"),
				})
				if err != nil {
					return err
				}
				prod, err := k8s.NewCluster(ctx, "k8s-prod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kubeconfig-prod"),
					BaseDomain: pulumi.String("prod.gcp.cloudvoyant.io"),
				})
				if err != nil {
					return err
				}
				plat := core.NewLocalAccountScopeRef("org/platform/platform", map[string]core.AccountResource{
					"k8s-nonprod": nonProd,
					"k8s-prod":    prod,
				})
				ambiguous := k8s.LookupCluster(plat)
				ctx.Export("clusterId", ambiguous.ClusterID)
				return nil
			}, pulumi.WithMocks("difflab", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.Error(t, err)
			require.True(t, errors.Is(err, core.ErrAmbiguousResource), "expected ErrAmbiguousResource, got: %v", err)
		})
	})

	t.Run("given Gateway.TLSClusterIssuer, ExtraDomains, and InternalClassName on ClusterArgs", func(t *testing.T) {
		t.Run("when provisioned offline, then wildcard and vanity cert-manager Certificates, SNI HTTPS listeners, separate InternalGateway, and auto-generated bypass password are registered", func(t *testing.T) {
			// Arrange.
			mocks := testutils.NewPulumiMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kc"),
					BaseDomain: pulumi.String("based.cloudvoyant.io"),
					Gateway: &k8s.GatewayConfig{
						InternalClassName: "eg-internal",
						TLSClusterIssuer:  "letsencrypt-dns",
						ExtraDomains:      []string{"difflab.io", "*.difflab.io"},
					},
					InternalAuth: &k8s.AuthConfig{
						OIDC: &k8s.OIDCAuthConfig{
							IssuerURL:    pulumi.String("https://accounts.google.com"),
							ClientID:     pulumi.String("staff-client"),
							ClientSecret: pulumi.String("staff-secret"),
						},
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.AssertCount(t, "kubernetes:cert-manager.io/v1:Certificate", 3)
			mocks.AssertCount(t, "kubernetes:gateway.networking.k8s.io/v1:Gateway", 2)
			mocks.AssertCount(t, "random:index/randomPassword:RandomPassword", 1)

			var pubListeners []string
			for _, gw := range mocks.Find("kubernetes:gateway.networking.k8s.io/v1:Gateway") {
				if gw.Name != "k8s-public-gw" {
					continue
				}
				for _, l := range gw.Inputs["spec"].ObjectValue()["listeners"].ArrayValue() {
					lm := l.ObjectValue()
					host := ""
					if h, ok := lm["hostname"]; ok {
						host = h.StringValue()
					}
					pubListeners = append(pubListeners, lm["name"].StringValue()+"="+host)
				}
			}
			require.Equal(t, []string{
				"http=",
				"https=*.based.cloudvoyant.io",
				"https-difflab-io=difflab.io",
				"https-wild-difflab-io=*.difflab.io",
			}, pubListeners)
		})
	})

	t.Run("given InstallAddons is enabled", func(t *testing.T) {
		t.Run("when provisioned offline, then pinned Apache-2.0 addon manifests are registered", func(t *testing.T) {
			// Arrange.
			mocks := testutils.NewPulumiMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:           "cloudvoyant",
					Kubeconfig:    pulumi.String("kc"),
					BaseDomain:    pulumi.String("gcp.cloudvoyant.io"),
					Gateway:       &k8s.GatewayConfig{TLSClusterIssuer: "letsencrypt-dns"},
					InstallAddons: true,
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.AssertCount(t, "kubernetes:yaml/v2:ConfigFile", 6)
		})
	})

	t.Run("given ClusterArgs.AllowedProjects opt-in project restriction", func(t *testing.T) {
		t.Run("when AllowedProjects is omitted, then any project can deploy services onto the cluster", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{
					Cluster: cl,
					Image:   pulumi.String("nginx:latest"),
				})
				return err
			}, pulumi.WithMocks("any-project", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.NoError(t, err)
		})

		t.Run("when AllowedProjects restricts the cluster and an unlisted project deploys a service, then it fails with ErrProjectNotAllowed", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Kubeconfig:      pulumi.String("kc"),
					AllowedProjects: []string{"allowed-app"},
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{
					Cluster: cl,
					Image:   pulumi.String("nginx:latest"),
				})
				return err
			}, pulumi.WithMocks("blocked-app", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.ErrorIs(t, err, k8s.ErrProjectNotAllowed)
		})

		t.Run("when AllowedProjects restricts the cluster and a listed project deploys a service, then it succeeds", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Kubeconfig:      pulumi.String("kc"),
					AllowedProjects: []string{"allowed-app"},
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{
					Cluster: cl,
					Image:   pulumi.String("nginx:latest"),
				})
				return err
			}, pulumi.WithMocks("allowed-app", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.NoError(t, err)
		})
	})
}

// Private helpers ------------------------------------------------------------

func ensurePlatformStack(t *testing.T, h *testutils.KindHarness) {
	t.Helper()
	h.EnsurePlatform(t, func() {
		h.UpStack(t, "openbase", "platform", func(ctx *pulumi.Context) error {
			primary, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
				Org:        "openbase-int",
				Kubeconfig: pulumi.String(h.KubeYAML),
				BaseDomain: pulumi.String("localtest.me"),
				Resources: &k8s.ResourceLimits{
					CPURequest:    "50m",
					MemoryRequest: "64Mi",
					CPULimit:      "500m",
					MemoryLimit:   "256Mi",
				},
				InternalAuth: &k8s.AuthConfig{
					OIDC: &k8s.OIDCAuthConfig{
						IssuerURL:    pulumi.String(testutils.KindOIDCIssuer),
						ClientID:     pulumi.String("openbase-staff-client"),
						ClientSecret: pulumi.String("openbase-staff-secret"),
						RedirectURL:  pulumi.String(testutils.KindOIDCRedirect),
						CookieDomain: pulumi.String(testutils.KindCookieDomain),
					},
					JWT: &k8s.JWTAuthConfig{
						IssuerURL: pulumi.String(testutils.KindJWTIssuer),
						Audiences: []string{"openbase-e2e"},
					},
					Bypass: &k8s.BypassAuthConfig{
						HeaderName: k8s.DefaultBypassHeaderName,
						Secret:     pulumi.String(testutils.KindBypassSecret),
					},
				},
			})
			if err != nil {
				return err
			}
			_, err = k8s.NewCluster(ctx, "k8s-secondary", &k8s.ClusterArgs{
				Org:        "openbase-int",
				Kubeconfig: pulumi.String(h.KubeYAML),
				BaseDomain: pulumi.String("secondary.localtest.me"),
				Gateway:    &k8s.GatewayConfig{Namespace: "openbase-gateway-secondary"},
				Resources:  &k8s.ResourceLimits{CPURequest: "50m", MemoryRequest: "64Mi"},
			})
			if err != nil {
				return err
			}
			ctx.Export("clusterId", primary.ClusterID)
			return nil
		})
	})
}
