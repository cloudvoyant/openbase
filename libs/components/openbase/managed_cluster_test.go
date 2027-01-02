package openbase_test

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// TestMain tears down the shared local kind cluster (if booted) after all package tests complete.
func TestMain(m *testing.M) {
	code := m.Run()
	testutils.TeardownSharedKind()
	os.Exit(code)
}

// Integration tests (live kind — label: "kind") ------------------------------

func TestManagedClusterIntegration(t *testing.T) {
	h := testutils.RequireKind(t)

	t.Run("given a live kind cluster with Envoy Gateway", func(t *testing.T) {
		// Arrange — deploy organization platform stack exporting primary ("k8s") and secondary ("k8s-secondary") cluster aliases.
		ensurePlatformStack(t, h)

		t.Run("when NewManagedCluster provisions PublicGateway, InternalAuth (RedirectURL + CookieDomain), and LimitRange defaults", func(t *testing.T) {
			// Act — look up the exported cluster through a downstream stack via openbase.LookupPlatform + openbase.LookupManagedCluster.
			lookupRes := h.UpStack(t, "cluster-lookup-check", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				cl := openbase.LookupManagedCluster(plat, "k8s")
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

			t.Run("then the shared auth.<baseDomain> OIDC callback HTTPRoute and SecurityPolicy are Accepted with aligned cookieNames.suffix", func(t *testing.T) {
				hosts := strings.TrimSpace(h.Kubectl(t, "get", "httproute", "k8s-oidc-callback-route", "-n", "openbase-gateway",
					"-o", "jsonpath={.spec.hostnames[0]}"))
				require.Equal(t, "auth.localtest.me", hosts)
				routeStatus := strings.TrimSpace(h.Kubectl(t, "get", "httproute", "k8s-oidc-callback-route", "-n", "openbase-gateway",
					"-o", "jsonpath={.status.parents[0].conditions[?(@.type=='Accepted')].status}"))
				require.Equal(t, "True", routeStatus)
				polStatus := strings.TrimSpace(h.Kubectl(t, "get", "securitypolicy", "k8s-oidc-callback", "-n", "openbase-gateway",
					"-o", "jsonpath={.status.ancestors[0].conditions[?(@.type=='Accepted')].status}"))
				require.Equal(t, "True", polStatus)
				suffix := strings.TrimSpace(h.Kubectl(t, "get", "securitypolicy", "k8s-oidc-callback", "-n", "openbase-gateway",
					"-o", "jsonpath={.spec.oidc.cookieNames.suffix}"))
				require.Equal(t, openbase.DefaultOIDCCookieSuffix, suffix)
			})

			t.Run("then LookupManagedCluster resolves clusterId and baseDomain without secret taint", func(t *testing.T) {
				require.Equal(t, "openbase-int-k8s", testutils.OutputStr(lookupRes.Outputs, "clusterId"))
				require.False(t, lookupRes.Outputs["clusterId"].Secret)
				require.Equal(t, "localtest.me", testutils.OutputStr(lookupRes.Outputs, "baseDomain"))
				require.False(t, lookupRes.Outputs["baseDomain"].Secret)
				require.Equal(t, "openbase-gateway", testutils.OutputStr(lookupRes.Outputs, "gatewayNamespace"))
				require.Equal(t, "k8s-public", testutils.OutputStr(lookupRes.Outputs, "publicGatewayName"))
			})

			t.Run("then LookupManagedCluster resolves protectionBypassSecret as a secret output", func(t *testing.T) {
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
				sec := openbase.LookupManagedCluster(plat, "k8s-secondary")
				ctx.Export("secondaryClusterId", sec.ClusterID)
				ctx.Export("secondaryBaseDomain", sec.BaseDomain)
				return nil
			})

			// Assert.
			t.Run("then LookupManagedCluster resolves the targeted cluster alias", func(t *testing.T) {
				require.Equal(t, "openbase-int-k8s-secondary", testutils.OutputStr(res.Outputs, "secondaryClusterId"))
				require.Equal(t, "secondary.localtest.me", testutils.OutputStr(res.Outputs, "secondaryBaseDomain"))
			})
		})
	})
}

// Unit tests (security & robustness) -----------------------------------------

func TestManagedClusterUnit(t *testing.T) {
	t.Run("given openbase.NewManagedCluster targeting a gcp.GKECluster with InternalAuth.OIDC", func(t *testing.T) {
		t.Run("when provisioned on platform, then Helm releases, GatewayClass, ClusterIssuer, Knative, agent-sandbox, and OIDC auth synthesize cleanly", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			gwIPCh := make(chan string, 1)
			cloudCh := make(chan string, 1)
			orchCh := make(chan string, 1)
			var hasProvider bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:         "cloudvoyant",
					GCPProject:  pulumi.String("devops-466002"),
					SkipKeyRing: true,
				})
				if err != nil {
					return err
				}
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Org:             "cloudvoyant",
					Account:         gcpAcc,
					Zone:            "us-east1-b",
					ACMEDNSZoneName: "acme.based.cloudvoyant.io",
				}, pulumi.Protect(true))
				if err != nil {
					return err
				}
				cl, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Default:    true,
					Target:     gke,
					BaseDomain: "based.cloudvoyant.io",
					InternalAuth: &openbase.AuthConfig{
						OIDC: &openbase.OIDCAuthConfig{
							IssuerURL:    pulumi.String("https://accounts.google.com"),
							ClientID:     pulumi.String("oidc-cid"),
							ClientSecret: pulumi.String("oidc-csec"),
							RedirectURL:  pulumi.String("https://auth.based.cloudvoyant.io/oauth2/callback"),
							CookieDomain: pulumi.String("based.cloudvoyant.io"),
						},
					},
					ACMEEmail: "ops@cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				hasProvider = cl.Provider != nil && cl.PublicGateway != nil
				cl.PublicGatewayIP.ApplyT(func(v string) string { gwIPCh <- v; return v })
				cl.Cloud.ApplyT(func(v string) string { cloudCh <- v; return v })
				cl.Orchestrator.ApplyT(func(v string) string { orchCh <- v; return v })
				return nil
			}, pulumi.WithMocks("openbase", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasProvider)
			require.Equal(t, "104.196.150.137", <-gwIPCh)
			require.Equal(t, "gcp", <-cloudCh)
			require.Equal(t, "k8s", <-orchCh)

			t.Run("then Envoy Gateway and cert-manager are installed as Helm releases with chart values instead of SSA patches", func(t *testing.T) {
				// Assert.
				require.Equal(t, 2, mocks.count("kubernetes:helm.sh/v3:Release"))
				eg, ok := mocks.findByName("kubernetes:helm.sh/v3:Release", "gcp-shared-helm-envoy-gateway")
				require.True(t, ok)
				require.Equal(t, "oci://docker.io/envoyproxy/gateway-helm", eg.inputs["chart"].StringValue())
				require.Equal(t, openbase.DefaultEnvoyGatewayVersion, eg.inputs["version"].StringValue())
				egVals := eg.inputs["values"].ObjectValue()["config"].ObjectValue()["envoyGateway"].ObjectValue()
				require.True(t, egVals["extensionApis"].ObjectValue()["enableBackend"].BoolValue())
				egRes := eg.inputs["values"].ObjectValue()["deployment"].ObjectValue()["envoyGateway"].ObjectValue()["resources"].ObjectValue()
				require.Equal(t, openbase.DefaultEnvoyControllerCPURequest, egRes["requests"].ObjectValue()["cpu"].StringValue())
				require.Equal(t, openbase.DefaultEnvoyControllerMemoryRequest, egRes["requests"].ObjectValue()["memory"].StringValue())
				require.Equal(t, openbase.DefaultEnvoyControllerCPULimit, egRes["limits"].ObjectValue()["cpu"].StringValue())
				require.Equal(t, openbase.DefaultEnvoyControllerMemoryLimit, egRes["limits"].ObjectValue()["memory"].StringValue())

				cm, ok := mocks.findByName("kubernetes:helm.sh/v3:Release", "gcp-shared-helm-cert-manager")
				require.True(t, ok)
				require.Equal(t, "cert-manager", cm.inputs["chart"].StringValue())
				require.Equal(t, openbase.DefaultCertManagerVersion, cm.inputs["version"].StringValue())
				cmVals := cm.inputs["values"].ObjectValue()
				require.True(t, cmVals["crds"].ObjectValue()["enabled"].BoolValue())
				saAnns := cmVals["serviceAccount"].ObjectValue()["annotations"].ObjectValue()
				require.Contains(t, saAnns["iam.gke.io/gcp-service-account"].StringValue(), "@devops-466002.iam.gserviceaccount.com")
			})

			t.Run("then GatewayClass, ClusterIssuer, Knative local Gateway, wildcard Certificate, and shared OIDC callback route/policy are provisioned", func(t *testing.T) {
				// Assert.
				require.Equal(t, 1, mocks.count("kubernetes:gateway.networking.k8s.io/v1:GatewayClass"))
				require.Equal(t, 1, mocks.count("kubernetes:cert-manager.io/v1:ClusterIssuer"))
				require.Equal(t, 1, mocks.count("kubernetes:cert-manager.io/v1:Certificate"))
				require.Equal(t, 2, mocks.count("kubernetes:gateway.networking.k8s.io/v1:Gateway"))
				require.Equal(t, 4, mocks.count("kubernetes:yaml/v2:ConfigFile"))

				cbRoute, ok := mocks.findByName("kubernetes:gateway.networking.k8s.io/v1:HTTPRoute", "gcp-shared-oidc-callback-route")
				require.True(t, ok, "expected shared OIDC callback HTTPRoute when InternalAuth.OIDC.RedirectURL is set")
				routeSpec := cbRoute.inputs["spec"].ObjectValue()
				require.Equal(t, "auth.based.cloudvoyant.io", routeSpec["hostnames"].ArrayValue()[0].StringValue())

				cbPol, ok := mocks.findByName("kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy", "gcp-shared-oidc-callback-policy")
				require.True(t, ok, "expected shared OIDC callback SecurityPolicy when InternalAuth.OIDC.RedirectURL is set")
				oidcSpec := cbPol.inputs["spec"].ObjectValue()["oidc"].ObjectValue()
				require.Equal(t, "https://auth.based.cloudvoyant.io/oauth2/callback", oidcSpec["redirectURL"].StringValue())
				require.Equal(t, "based.cloudvoyant.io", oidcSpec["cookieDomain"].StringValue())
				require.Equal(t, openbase.DefaultOIDCCookieSuffix, oidcSpec["cookieNames"].ObjectValue()["suffix"].StringValue())

				btp, ok := mocks.findByName("kubernetes:gateway.envoyproxy.io/v1alpha1:BackendTrafficPolicy", "gcp-shared-knative-local-gw-timeouts")
				require.True(t, ok, "expected BackendTrafficPolicy disabling 15s default timeout on knative-local-gateway")
				btpSpec := btp.inputs["spec"].ObjectValue()
				targetRef := btpSpec["targetRefs"].ArrayValue()[0].ObjectValue()
				require.Equal(t, "Gateway", targetRef["kind"].StringValue())
				require.Equal(t, "knative-local-gateway", targetRef["name"].StringValue())
				httpTimeouts := btpSpec["timeout"].ObjectValue()["http"].ObjectValue()
				require.Equal(t, "0s", httpTimeouts["requestTimeout"].StringValue())
				require.Equal(t, "0s", httpTimeouts["maxStreamDuration"].StringValue())
				require.Equal(t, "3600s", httpTimeouts["streamIdleTimeout"].StringValue())

				// Assert default EnvoyProxy and Knative DeploymentPatch right-sized resources (CLO-327).
				require.Equal(t, 2, mocks.count("kubernetes:gateway.envoyproxy.io/v1alpha1:EnvoyProxy"))
				for _, proxyName := range []string{"gcp-shared-eg-default-proxy", "gcp-shared-knative-local-proxy"} {
					ep, found := mocks.findByName("kubernetes:gateway.envoyproxy.io/v1alpha1:EnvoyProxy", proxyName)
					require.True(t, found, "expected EnvoyProxy %s", proxyName)
					res := ep.inputs["spec"].ObjectValue()["provider"].ObjectValue()["kubernetes"].ObjectValue()["envoyDeployment"].ObjectValue()["container"].ObjectValue()["resources"].ObjectValue()
					require.Equal(t, openbase.DefaultEnvoyProxyCPURequest, res["requests"].ObjectValue()["cpu"].StringValue())
					require.Equal(t, openbase.DefaultEnvoyProxyMemoryRequest, res["requests"].ObjectValue()["memory"].StringValue())
					require.Equal(t, openbase.DefaultEnvoyProxyCPULimit, res["limits"].ObjectValue()["cpu"].StringValue())
					require.Equal(t, openbase.DefaultEnvoyProxyMemoryLimit, res["limits"].ObjectValue()["memory"].StringValue())
				}
				gc, ok := mocks.findByName("kubernetes:gateway.networking.k8s.io/v1:GatewayClass", "gcp-shared-eg-gatewayclass")
				require.True(t, ok)
				gcParams := gc.inputs["spec"].ObjectValue()["parametersRef"].ObjectValue()
				require.Equal(t, "openbase-default-proxy", gcParams["name"].StringValue())
				require.Equal(t, "envoy-gateway-system", gcParams["namespace"].StringValue())

				require.Equal(t, 6, mocks.count("kubernetes:apps/v1:DeploymentPatch"))
				expectedKnativeCPU := map[string]string{
					"gcp-shared-knative-res-activator":                  "50m",
					"gcp-shared-knative-res-autoscaler":                 "25m",
					"gcp-shared-knative-res-controller":                 "25m",
					"gcp-shared-knative-res-webhook":                    "25m",
					"gcp-shared-knative-res-net-gateway-api-controller": "25m",
					"gcp-shared-knative-res-net-gateway-api-webhook":    "10m",
				}
				for patchName, wantCPU := range expectedKnativeCPU {
					dp, found := mocks.findByName("kubernetes:apps/v1:DeploymentPatch", patchName)
					require.True(t, found, "expected Knative DeploymentPatch %s", patchName)
					anns := dp.inputs["metadata"].ObjectValue()["annotations"].ObjectValue()
					require.Equal(t, "true", anns["pulumi.com/patchForce"].StringValue())
					ctr := dp.inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()
					require.Equal(t, wantCPU, ctr["resources"].ObjectValue()["requests"].ObjectValue()["cpu"].StringValue())
				}
			})
		})

		t.Run("when AddonResources overrides are supplied on ManagedClusterArgs, then Envoy Gateway and Knative resources reflect those overrides while keeping unspecified defaults", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "prod-k8s", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					BaseDomain: "prod.based.cloudvoyant.io",
					AddonResources: &openbase.AddonResourcesConfig{
						EnvoyGateway: &openbase.EnvoyGatewayResourcesConfig{
							Controller: &openbase.ResourceLimits{CPURequest: "200m"},
							Proxy:      &openbase.ResourceLimits{CPURequest: "250m", MemoryRequest: "512Mi", CPULimit: "2"},
						},
						Knative: &openbase.KnativeResourcesConfig{
							Activator: &openbase.ResourceLimits{CPURequest: "300m", CPULimit: "2"},
						},
					},
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", mocks))
			require.NoError(t, err)

			// Assert.
			eg, ok := mocks.findByName("kubernetes:helm.sh/v3:Release", "prod-k8s-helm-envoy-gateway")
			require.True(t, ok)
			egRes := eg.inputs["values"].ObjectValue()["deployment"].ObjectValue()["envoyGateway"].ObjectValue()["resources"].ObjectValue()
			require.Equal(t, "200m", egRes["requests"].ObjectValue()["cpu"].StringValue())
			require.Equal(t, openbase.DefaultEnvoyControllerMemoryRequest, egRes["requests"].ObjectValue()["memory"].StringValue())

			ep, ok := mocks.findByName("kubernetes:gateway.envoyproxy.io/v1alpha1:EnvoyProxy", "prod-k8s-eg-default-proxy")
			require.True(t, ok)
			proxyRes := ep.inputs["spec"].ObjectValue()["provider"].ObjectValue()["kubernetes"].ObjectValue()["envoyDeployment"].ObjectValue()["container"].ObjectValue()["resources"].ObjectValue()
			require.Equal(t, "250m", proxyRes["requests"].ObjectValue()["cpu"].StringValue())
			require.Equal(t, "512Mi", proxyRes["requests"].ObjectValue()["memory"].StringValue())
			require.Equal(t, "2", proxyRes["limits"].ObjectValue()["cpu"].StringValue())
			require.Equal(t, openbase.DefaultEnvoyProxyMemoryLimit, proxyRes["limits"].ObjectValue()["memory"].StringValue())

			act, ok := mocks.findByName("kubernetes:apps/v1:DeploymentPatch", "prod-k8s-knative-res-activator")
			require.True(t, ok)
			actRes := act.inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()["resources"].ObjectValue()
			require.Equal(t, "300m", actRes["requests"].ObjectValue()["cpu"].StringValue())
			require.Equal(t, "60Mi", actRes["requests"].ObjectValue()["memory"].StringValue())
			require.Equal(t, "2", actRes["limits"].ObjectValue()["cpu"].StringValue())

			auto, ok := mocks.findByName("kubernetes:apps/v1:DeploymentPatch", "prod-k8s-knative-res-autoscaler")
			require.True(t, ok)
			autoRes := auto.inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()["resources"].ObjectValue()
			require.Equal(t, "25m", autoRes["requests"].ObjectValue()["cpu"].StringValue())
		})

		t.Run("when duplicate cluster names, multiple Default: true clusters, or missing Target are configured, then NewManagedCluster fails fast", func(t *testing.T) {
			// Act.
			errNoTarget := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "bad", &openbase.ManagedClusterArgs{})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			errDupName := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if _, err := openbase.NewManagedCluster(ctx, "shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-1")),
					BaseDomain: "a.example.com",
					SkipAddons: true,
				}); err != nil {
					return err
				}
				_, err := openbase.NewManagedCluster(ctx, "shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-2")),
					BaseDomain: "b.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			errMultiDefault := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if _, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Default:    true,
					Target:     openbase.Kubeconfig(pulumi.String("kube-1")),
					BaseDomain: "a.example.com",
					SkipAddons: true,
				}); err != nil {
					return err
				}
				_, err := openbase.NewManagedCluster(ctx, "aws-prod", &openbase.ManagedClusterArgs{
					Default:    true,
					Target:     openbase.Kubeconfig(pulumi.String("kube-2")),
					BaseDomain: "b.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			// Assert.
			require.ErrorIs(t, errNoTarget, openbase.ErrTargetRequired)
			require.ErrorIs(t, errDupName, core.ErrDuplicateClusterName)
			require.ErrorIs(t, errMultiDefault, core.ErrMultipleDefaultClusters)
		})

		t.Run("when a dedicated shared cluster reuses a platform cluster name, then NewManagedCluster fails fast with core.ErrDuplicateClusterName", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-shared")),
					BaseDomain: "dedicated.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.True(t, errors.Is(err, core.ErrDuplicateClusterName), "expected ErrDuplicateClusterName, got %v", err)
		})
	})

	t.Run("given multiple clusters in openbaseManifest", func(t *testing.T) {
		t.Run("when LookupManagedCluster omits alias without a Default cluster, then it fails with core.ErrAmbiguousResource", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				nonProd, err := openbase.NewManagedCluster(ctx, "k8s-nonprod", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kubeconfig-nonprod")),
					BaseDomain: "nonprod.gcp.cloudvoyant.io",
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				prod, err := openbase.NewManagedCluster(ctx, "k8s-prod", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kubeconfig-prod")),
					BaseDomain: "prod.gcp.cloudvoyant.io",
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				plat := core.NewLocalAccountScopeRef("org/platform/platform", map[string]core.AccountResource{
					"k8s-nonprod": nonProd,
					"k8s-prod":    prod,
				})
				ambiguous := openbase.LookupManagedCluster(plat)
				ctx.Export("clusterId", ambiguous.ClusterID)
				return nil
			}, pulumi.WithMocks("difflab", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.Error(t, err)
			require.True(t, errors.Is(err, core.ErrAmbiguousResource), "expected ErrAmbiguousResource, got: %v", err)
		})
	})

	t.Run("given Gateway.TLSClusterIssuer, ExtraDomains, and InternalClassName on ManagedClusterArgs", func(t *testing.T) {
		t.Run("when provisioned offline, then wildcard and vanity cert-manager Certificates, SNI HTTPS listeners, separate InternalGateway, and auto-generated bypass password are registered", func(t *testing.T) {
			// Arrange.
			mocks := testutils.NewPulumiMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					BaseDomain: "based.cloudvoyant.io",
					SkipAddons: true,
					Gateway: &openbase.GatewayConfig{
						InternalClassName: "eg-internal",
						TLSClusterIssuer:  "letsencrypt-dns",
						ExtraDomains:      []string{"difflab.io", "*.difflab.io"},
					},
					InternalAuth: &openbase.AuthConfig{
						OIDC: &openbase.OIDCAuthConfig{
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

	t.Run("given ManagedClusterArgs.AllowedProjects opt-in project restriction", func(t *testing.T) {
		t.Run("when AllowedProjects is omitted, then any project can deploy services onto the cluster", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{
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
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:          openbase.Kubeconfig(pulumi.String("kc")),
					AllowedProjects: []string{"allowed-app"},
					SkipAddons:      true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Cluster: cl,
					Image:   pulumi.String("nginx:latest"),
				})
				return err
			}, pulumi.WithMocks("blocked-app", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.ErrorIs(t, err, openbase.ErrProjectNotAllowed)
		})

		t.Run("when AllowedProjects restricts the cluster and a listed project deploys a service, then it succeeds", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:          openbase.Kubeconfig(pulumi.String("kc")),
					AllowedProjects: []string{"allowed-app"},
					SkipAddons:      true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{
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
			primary, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "openbase-int",
				Default:    true,
				Target:     openbase.Kubeconfig(pulumi.String(h.KubeYAML)),
				BaseDomain: "localtest.me",
				SkipAddons: true,
				Resources: &openbase.ResourceLimits{
					CPURequest:    "50m",
					MemoryRequest: "64Mi",
					CPULimit:      "500m",
					MemoryLimit:   "256Mi",
				},
				InternalAuth: &openbase.AuthConfig{
					OIDC: &openbase.OIDCAuthConfig{
						IssuerURL:             pulumi.String(testutils.KindOIDCIssuer),
						AuthorizationEndpoint: pulumi.String(testutils.KindOIDCAuthEndpoint),
						TokenEndpoint:         pulumi.String(testutils.KindOIDCTokenEndpoint),
						ClientID:              pulumi.String("openbase-staff-client"),
						ClientSecret:          pulumi.String("openbase-staff-secret"),
						RedirectURL:           pulumi.String(testutils.KindOIDCRedirect),
						CookieDomain:          pulumi.String(testutils.KindCookieDomain),
					},
					JWT: &openbase.JWTAuthConfig{
						IssuerURL: pulumi.String(testutils.KindJWTIssuer),
						Audiences: []string{"openbase-e2e"},
					},
					Bypass: &openbase.BypassAuthConfig{
						HeaderName: openbase.DefaultBypassHeaderName,
						Secret:     pulumi.String(testutils.KindBypassSecret),
					},
				},
			})
			if err != nil {
				return err
			}
			_, err = openbase.NewManagedCluster(ctx, "k8s-secondary", &openbase.ManagedClusterArgs{
				Org:        "openbase-int",
				Target:     openbase.Kubeconfig(pulumi.String(h.KubeYAML)),
				BaseDomain: "secondary.localtest.me",
				SkipAddons: true,
				Gateway:    &openbase.GatewayConfig{Namespace: "openbase-gateway-secondary"},
				Resources:  &openbase.ResourceLimits{CPURequest: "50m", MemoryRequest: "64Mi"},
			})
			if err != nil {
				return err
			}
			ctx.Export("clusterId", primary.ClusterID)
			return nil
		})
	})
}

type openBaseMockRecord struct {
	typeToken string
	name      string
	inputs    resource.PropertyMap
}

type openBaseMocks struct {
	mu                     sync.Mutex
	records                []openBaseMockRecord
	platformStackOutputs   resource.PropertyValue
	sharedStackOutputs     resource.PropertyValue
	stackReferenceCallCnt  int
	stackReferenceLastName string
}

func newOpenBaseMocks() *openBaseMocks {
	return &openBaseMocks{
		platformStackOutputs: defaultPlatformManifestOutputs("gcp-shared", true, "aws-prod", false),
		sharedStackOutputs:   defaultSharedManifestOutputs(),
	}
}

func (m *openBaseMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := a.Inputs.Copy()
	switch a.TypeToken {
	case "pulumi:pulumi:StackReference":
		m.stackReferenceCallCnt++
		stackName := a.Inputs["name"].StringValue()
		m.stackReferenceLastName = stackName
		if stackName == "organization/openbase/platform" || stackName == "organization/platform/platform" {
			outs["outputs"] = m.platformStackOutputs
		} else {
			outs["outputs"] = m.sharedStackOutputs
		}
	case "gcp:compute/network:Network":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/devops-466002/global/networks/" + outs["name"].StringValue())
	case "gcp:compute/subnetwork:Subnetwork":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/devops-466002/regions/us-east1/subnetworks/" + outs["name"].StringValue())
	case "gcp:container/cluster:Cluster":
		outs["endpoint"] = resource.NewStringProperty("34.73.10.20")
		outs["masterAuth"] = resource.NewObjectProperty(resource.PropertyMap{
			"clusterCaCertificate": resource.NewStringProperty("LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t"),
		})
	case "gcp:dns/managedZone:ManagedZone":
		outs["nameServers"] = resource.NewArrayProperty([]resource.PropertyValue{
			resource.NewStringProperty("ns-cloud-a1.googledomains.com."),
		})
	case "gcp:serviceaccount/account:Account":
		accountID := outs["accountId"].StringValue()
		outs["email"] = resource.NewStringProperty(accountID + "@devops-466002.iam.gserviceaccount.com")
		outs["name"] = resource.NewStringProperty("projects/devops-466002/serviceAccounts/" + accountID + "@devops-466002.iam.gserviceaccount.com")
	case "gcp:iam/workloadIdentityPool:WorkloadIdentityPool":
		outs["name"] = resource.NewStringProperty("projects/486452932134/locations/global/workloadIdentityPools/" + outs["workloadIdentityPoolId"].StringValue())
	case "gcp:storage/bucket:Bucket":
		outs["url"] = resource.NewStringProperty("gs://" + outs["name"].StringValue())
	case "random:index/randomPassword:RandomPassword":
		outs["result"] = resource.NewStringProperty("generated-bypass-secret-value")
	case "kubernetes:gateway.networking.k8s.io/v1:Gateway":
		outs["status"] = resource.NewObjectProperty(resource.PropertyMap{
			"addresses": resource.NewArrayProperty([]resource.PropertyValue{
				resource.NewObjectProperty(resource.PropertyMap{
					"type":  resource.NewStringProperty("IPAddress"),
					"value": resource.NewStringProperty("104.196.150.137"),
				}),
			}),
		})
	}
	m.records = append(m.records, openBaseMockRecord{typeToken: a.TypeToken, name: a.Name, inputs: outs})
	return a.Name + "_id", outs, nil
}

func (*openBaseMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	outs := a.Args.Copy()
	if a.Token == "gcp:organizations/getProject:getProject" {
		outs["number"] = resource.NewStringProperty("486452932134")
	}
	if a.Token == "gcp:secretmanager/getSecretVersion:getSecretVersion" {
		outs["secretData"] = resource.NewStringProperty(`{"issuerUrl":"https://accounts.google.com","clientId":"oidc-cid","clientSecret":"oidc-csec","redirectUrl":"https://stale.example.com/callback","cookieDomain":"stale.example.com"}`)
	}
	return outs, nil
}

func (m *openBaseMocks) count(typeToken string) int {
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

func (m *openBaseMocks) findByName(typeToken, name string) (openBaseMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken && r.name == name {
			return r, true
		}
	}
	return openBaseMockRecord{}, false
}

func (m *openBaseMocks) findFirst(typeToken string) (openBaseMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken {
			return r, true
		}
	}
	return openBaseMockRecord{}, false
}

func defaultPlatformManifestOutputs(firstName string, firstDef bool, secondName string, secondDef bool) resource.PropertyValue {
	strBool := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}
	resMap := resource.PropertyMap{
		resource.PropertyKey(firstName): resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("openbase-cluster"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"clusterId":              resource.NewStringProperty("cloudvoyant-" + firstName),
				"clusterName":            resource.NewStringProperty("cloudvoyant-" + firstName),
				"cloud":                  resource.NewStringProperty("gcp"),
				"orchestrator":           resource.NewStringProperty("k8s"),
				"default":                resource.NewStringProperty(strBool(firstDef)),
				"baseDomain":             resource.NewStringProperty("based.cloudvoyant.io"),
				"gatewayNamespace":       resource.NewStringProperty("openbase-gateway"),
				"publicGatewayName":      resource.NewStringProperty("k8s-public"),
				"tlsSecretName":          resource.NewStringProperty("k8s-wildcard-tls"),
				"protectionBypassHeader": resource.NewStringProperty("x-openbase-protection-bypass"),
				"protectionBypassSecret": resource.NewStringProperty("secret-bypass"),
				"gcpProjectNumber":       resource.NewStringProperty("486452932134"),
				"workloadIdentityPool":   resource.NewStringProperty("devops-466002.svc.id.goog"),
				"hasInternalAuth":        resource.NewStringProperty("true"),
			}),
		}),
	}
	if secondName != "" {
		resMap[resource.PropertyKey(secondName)] = resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("openbase-cluster"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"clusterId":              resource.NewStringProperty("cloudvoyant-" + secondName),
				"clusterName":            resource.NewStringProperty("cloudvoyant-" + secondName),
				"cloud":                  resource.NewStringProperty("aws"),
				"orchestrator":           resource.NewStringProperty("k8s"),
				"default":                resource.NewStringProperty(strBool(secondDef)),
				"baseDomain":             resource.NewStringProperty("aws.cloudvoyant.io"),
				"gatewayNamespace":       resource.NewStringProperty("openbase-gateway"),
				"publicGatewayName":      resource.NewStringProperty("aws-public"),
				"protectionBypassHeader": resource.NewStringProperty("x-openbase-protection-bypass"),
				"protectionBypassSecret": resource.NewStringProperty("aws-bypass"),
				"hasInternalAuth":        resource.NewStringProperty("true"),
			}),
		})
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
			"org":       resource.NewStringProperty("cloudvoyant"),
			"resources": resource.NewObjectProperty(resMap),
		}),
	})
}

func defaultSharedManifestOutputs() resource.PropertyValue {
	resMap := resource.PropertyMap{
		"gcp": resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("gcp-project"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"gcpProject":       resource.NewStringProperty("difflab-io"),
				"gcpProjectNumber": resource.NewStringProperty("999000111"),
			}),
		}),
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
			"org":       resource.NewStringProperty("cloudvoyant"),
			"project":   resource.NewStringProperty("difflab-io"),
			"resources": resource.NewObjectProperty(resMap),
		}),
	})
}
