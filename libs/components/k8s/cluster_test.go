package k8s_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Integration tests (live kind — label: "kind") ------------------------------

func TestClusterIntegration(t *testing.T) {
	h := requireKindHarness(t)

	t.Run("given a live kind cluster with Envoy Gateway", func(t *testing.T) {
		// Arrange — deploy organization platform stack exporting primary ("k8s") and secondary ("k8s-secondary") cluster aliases.
		ensurePlatformStack(t, h)

		t.Run("when NewCluster provisions PublicGateway, InternalAuth (OIDCRedirectURL + OIDCCookieDomain), and LimitRange defaults", func(t *testing.T) {
			// Act — look up the exported cluster through a downstream stack via openbase.LookupPlatform + k8s.LookupCluster.
			lookupRes := h.upStack(t, "cluster-lookup-check", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				cl := k8s.LookupCluster(plat, "k8s")
				ctx.Export("clusterId", cl.ClusterID)
				ctx.Export("baseDomain", cl.BaseDomain)
				ctx.Export("oidcRedirectUrl", cl.InternalAuthOIDCRedirectURL)
				ctx.Export("oidcCookieDomain", cl.InternalAuthOIDCCookieDomain)
				ctx.Export("protectionBypassSecret", cl.ProtectionBypassSecret)
				return nil
			})

			// Assert.
			t.Run("then the openbase-gateway Namespace exists with OpenBase account labels", func(t *testing.T) {
				out := h.kubectl(t, "get", "ns", "openbase-gateway", "--show-labels")
				require.Contains(t, out, "openbase-tier=account")
				require.Contains(t, out, "app.kubernetes.io/managed-by=openbase")
			})

			t.Run("then PublicGateway is Accepted by Envoy Gateway", func(t *testing.T) {
				status := strings.TrimSpace(h.kubectl(t, "get", "gateway", "k8s-public", "-n", "openbase-gateway",
					"-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"))
				require.Equal(t, "True", status)
			})

			t.Run("then LookupCluster resolves clusterId, baseDomain, OIDCRedirectURL, and OIDCCookieDomain without secret taint", func(t *testing.T) {
				require.Equal(t, "openbase-k8s-main", outputStr(lookupRes.Outputs, "clusterId"))
				require.False(t, lookupRes.Outputs["clusterId"].Secret)
				require.Equal(t, "localtest.me", outputStr(lookupRes.Outputs, "baseDomain"))
				require.False(t, lookupRes.Outputs["baseDomain"].Secret)
				require.Equal(t, kindOIDCRedirect, outputStr(lookupRes.Outputs, "oidcRedirectUrl"))
				require.Equal(t, kindCookieDomain, outputStr(lookupRes.Outputs, "oidcCookieDomain"))
			})

			t.Run("then LookupCluster resolves protectionBypassSecret as a secret output", func(t *testing.T) {
				require.True(t, lookupRes.Outputs["protectionBypassSecret"].Secret)
				require.Equal(t, kindBypassSecret, outputStr(lookupRes.Outputs, "protectionBypassSecret"))
			})
		})

		t.Run("when two named cluster aliases (k8s, k8s-secondary) exist in platform", func(t *testing.T) {
			// Act.
			res := h.upStack(t, "cluster-alias-check", "dev", func(ctx *pulumi.Context) error {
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
				require.Equal(t, "openbase-k8s-secondary", outputStr(res.Outputs, "secondaryClusterId"))
				require.Equal(t, "secondary.localtest.me", outputStr(res.Outputs, "secondaryBaseDomain"))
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
			}, pulumi.WithMocks("difflab", "dev", newK8sMocks()))

			// Assert.
			require.Error(t, err)
			require.True(t, errors.Is(err, core.ErrAmbiguousResource), "expected ErrAmbiguousResource, got: %v", err)
		})
	})

	t.Run("given TLSClusterIssuer and InternalGatewayClassName on ClusterArgs", func(t *testing.T) {
		t.Run("when provisioned offline, then a wildcard cert-manager Certificate, separate InternalGateway, and auto-generated bypass password are registered", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:                      "cloudvoyant",
					Kubeconfig:               pulumi.String("kc"),
					BaseDomain:               pulumi.String("gcp.cloudvoyant.io"),
					InternalGatewayClassName: "eg-internal",
					TLSClusterIssuer:         "letsencrypt-dns",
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
			mocks.assertCount(t, "kubernetes:cert-manager.io/v1:Certificate", 1)
			mocks.assertCount(t, "kubernetes:gateway.networking.k8s.io/v1:Gateway", 2)
			mocks.assertCount(t, "random:index/randomPassword:RandomPassword", 1)
		})
	})

	t.Run("given InstallAddons is enabled", func(t *testing.T) {
		t.Run("when provisioned offline, then pinned Apache-2.0 addon manifests are registered", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:              "cloudvoyant",
					Kubeconfig:       pulumi.String("kc"),
					BaseDomain:       pulumi.String("gcp.cloudvoyant.io"),
					TLSClusterIssuer: "letsencrypt-dns",
					InstallAddons:    true,
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "kubernetes:yaml/v2:ConfigFile", 6)
		})
	})
}

// Private helpers ------------------------------------------------------------

func ensurePlatformStack(t *testing.T, h *kindHarness) {
	t.Helper()
	h.ensurePlatform(t, func() {
		h.upStack(t, "platform", "platform", func(ctx *pulumi.Context) error {
			primary, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
				Org:                  "openbase-int",
				ClusterID:            "openbase-k8s-main",
				Kubeconfig:           pulumi.String(h.kubeYAML),
				BaseDomain:           pulumi.String("localtest.me"),
				DefaultCPURequest:    "50m",
				DefaultMemoryRequest: "64Mi",
				DefaultCPULimit:      "500m",
				DefaultMemoryLimit:   "256Mi",
				InternalAuth: &k8s.AuthConfig{
					OIDC: &k8s.OIDCAuthConfig{
						IssuerURL:    pulumi.String(kindOIDCIssuer),
						ClientID:     pulumi.String("openbase-staff-client"),
						ClientSecret: pulumi.String("openbase-staff-secret"),
						RedirectURL:  pulumi.String(kindOIDCRedirect),
						CookieDomain: pulumi.String(kindCookieDomain),
					},
					JWT: &k8s.JWTAuthConfig{
						IssuerURL: pulumi.String(kindJWTIssuer),
						Audiences: []string{"openbase-e2e"},
					},
					Bypass: &k8s.BypassAuthConfig{
						HeaderName: k8s.DefaultBypassHeaderName,
						Secret:     pulumi.String(kindBypassSecret),
					},
				},
			})
			if err != nil {
				return err
			}
			_, err = k8s.NewCluster(ctx, "k8s-secondary", &k8s.ClusterArgs{
				Org:                  "openbase-int",
				ClusterID:            "openbase-k8s-secondary",
				Kubeconfig:           pulumi.String(h.kubeYAML),
				GatewayNamespace:     "openbase-gateway-secondary",
				BaseDomain:           pulumi.String("secondary.localtest.me"),
				DefaultCPURequest:    "50m",
				DefaultMemoryRequest: "64Mi",
			})
			if err != nil {
				return err
			}
			ctx.Export("clusterId", primary.ClusterID)
			return nil
		})
	})
}
