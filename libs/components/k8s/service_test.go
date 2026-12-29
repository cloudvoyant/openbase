package k8s_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Integration tests (live kind — label: "kind") ------------------------------

func TestServiceIntegration(t *testing.T) {
	h := requireKindHarness(t)
	ensurePlatformStack(t, h)

	// Deploy provider-app/dev once (hosts public provider-api, internal ops-internal, private private-api, authenticated auth-grpc, DisableKnative plain-web, and public h2c-api).
	providerDev := deployProviderStack(t, h, "dev", "dev-a1b2", true)
	providerPR99 := deployProviderStack(t, h, "preview-pr-99", "pr99-c3d4", false)
	consumerDev := deployConsumerStack(t, h, "consumer-app", "dev", "")
	consumerPR42 := deployConsumerStack(t, h, "consumer-app", "preview-pr-42", "")
	unauthDev := deployConsumerStack(t, h, "unauthorized-app", "dev", "")

	h.waitKsvcReady(t, "provider-app-dev", "provider-api")
	h.waitKsvcReady(t, "provider-app-dev", "ops-internal")
	h.waitKsvcReady(t, "provider-app-dev", "private-api")
	h.waitKsvcReady(t, "provider-app-dev", "auth-grpc")
	h.waitKsvcReady(t, "provider-app-dev", "h2c-api")
	h.waitDeploymentReady(t, "provider-app-dev", "plain-web")
	h.waitKsvcReady(t, "provider-app-preview-pr-99", "provider-api")
	h.waitKsvcReady(t, "consumer-app-dev", "web")
	h.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
	h.waitKsvcReady(t, "unauthorized-app-dev", "web")

	t.Run("given multiple services deployed in one stack (dev)", func(t *testing.T) {
		t.Run("when provisioning provider-api and ops-internal", func(t *testing.T) {
			t.Run("then they share one stack-root Namespace with canonical OpenBase labels", func(t *testing.T) {
				ns := h.kubectl(t, "get", "ns", "provider-app-dev", "--show-labels")
				require.Contains(t, ns, "openbase-project=provider-app")
				require.Contains(t, ns, "openbase-environment=dev")
				require.Contains(t, ns, "openbase-ephemeral=false")
			})

			t.Run("then one stack-root LimitRange enforces cluster default requests", func(t *testing.T) {
				lr := h.kubectl(t, "get", "limitrange", "openbase-defaults", "-n", "provider-app-dev", "-o", "yaml")
				require.Contains(t, lr, "cpu: 50m")
				require.Contains(t, lr, "memory: 64Mi")
			})

			t.Run("then one stack-root baseline ServiceAccount and RoleBinding exist", func(t *testing.T) {
				sa := h.kubectl(t, "get", "sa", "openbase-workload", "-n", "provider-app-dev")
				rb := h.kubectl(t, "get", "rolebinding", "openbase-workload-binding", "-n", "provider-app-dev")
				require.Contains(t, sa, "openbase-workload")
				require.Contains(t, rb, "openbase-workload-binding")
			})

			t.Run("then the public service returns HTTP 200 via PublicGateway without Gateway auth", func(t *testing.T) {
				resp := h.probeGateway(t, outputStr(providerDev.Outputs, "providerApiHost"), "/", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "dev-a1b2")
			})
		})
	})

	t.Run("given an internal service with staff OIDC (OIDCRedirectURL + OIDCCookieDomain), RS256 JWT, bypass secret, and PublicPaths", func(t *testing.T) {
		opsHost := outputStr(providerDev.Outputs, "opsInternalHost")
		var trace strings.Builder

		t.Run("when called unauthenticated", func(t *testing.T) {
			resp := h.probeGateway(t, opsHost, "/", nil)
			fmt.Fprintf(&trace, "ops-internal (unauth) -> HTTP %d Location: %s\n", resp.StatusCode, resp.Location)

			t.Run("then Envoy returns HTTP 302 redirecting to OIDC", func(t *testing.T) {
				require.Equal(t, http.StatusFound, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Location, "accounts.google.com")
			})

			t.Run("then the redirect uses the configured fixed OIDCRedirectURL callback", func(t *testing.T) {
				parsed, err := url.Parse(resp.Location)
				require.NoError(t, err)
				require.Equal(t, kindOIDCRedirect, parsed.Query().Get("redirect_uri"))
			})

			t.Run("then the browser SecurityPolicy sets cookieDomain", func(t *testing.T) {
				cd := strings.TrimSpace(h.kubectl(t, "get", "securitypolicy", "ops-internal-browser", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.oidc.cookieDomain}"))
				require.Equal(t, kindCookieDomain, cd)
			})
		})

		t.Run("when called with an invalid bypass header, then Envoy returns HTTP 401", func(t *testing.T) {
			resp := h.probeGateway(t, opsHost, "/", map[string]string{k8s.DefaultBypassHeaderName: "wrong-token"})
			fmt.Fprintf(&trace, "ops-internal (wrong bypass) -> HTTP %d\n", resp.StatusCode)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		})

		t.Run("when called with a valid bypass header, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.probeGateway(t, opsHost, "/", map[string]string{k8s.DefaultBypassHeaderName: kindBypassSecret})
			fmt.Fprintf(&trace, "ops-internal (valid bypass) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "internal-ops-v1")
		})

		t.Run("when called with a valid RS256 Bearer JWT, then Envoy returns HTTP 200", func(t *testing.T) {
			tok := h.mintJWT(t)
			resp := h.probeGateway(t, opsHost, "/", map[string]string{"Authorization": "Bearer " + tok})
			fmt.Fprintf(&trace, "ops-internal (valid RS256 JWT) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "internal-ops-v1")
		})

		t.Run("when calling a PublicPath (/healthz) unauthenticated, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.probeGateway(t, opsHost, "/healthz", nil)
			fmt.Fprintf(&trace, "ops-internal (PublicPath /healthz) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
		})

		h.writeArtifact(t, "gateway-auth-traces.txt", trace.String())
		h.logEvent(t, "INFO", "k8s.gateway_auth.verified", map[string]any{
			"oidc_redirect_url": kindOIDCRedirect,
			"cookie_domain":     kindCookieDomain,
		})
	})

	t.Run("given a public service on a preview-* stack", func(t *testing.T) {
		previewHost := outputStr(consumerPR42.Outputs, "webHost")

		t.Run("when called unauthenticated, then Envoy returns HTTP 302 to staff OIDC", func(t *testing.T) {
			resp := h.probeGateway(t, previewHost, "/", nil)
			require.Equal(t, http.StatusFound, resp.StatusCode)
			require.Contains(t, resp.Location, "accounts.google.com")
		})

		t.Run("when called with a valid bypass header, then the minScale=0 service wakes and returns HTTP 200", func(t *testing.T) {
			minScale := strings.TrimSpace(h.kubectl(t, "get", "ksvc", "web", "-n", "consumer-app-preview-pr-42",
				"-o", `jsonpath={.spec.template.metadata.annotations.autoscaling\.knative\.dev/min-scale}`))
			require.Equal(t, "0", minScale)

			resp := h.probeGateway(t, previewHost, "/", map[string]string{k8s.DefaultBypassHeaderName: kindBypassSecret})
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "preview-pr-42")
		})
	})

	t.Run("given VisibilityPrivate, DisableKnative, and Protocol=h2c modes", func(t *testing.T) {
		t.Run("when VisibilityPrivate is set", func(t *testing.T) {
			t.Run("then no HTTPRoute is created", func(t *testing.T) {
				_, err := h.kubectlCombined("get", "httproute", "private-api-route", "-n", "provider-app-dev")
				require.Error(t, err, "expected private-api to have no external HTTPRoute")
			})

			t.Run("then an authorized project reaches it over cluster-local DNS", func(t *testing.T) {
				resp := h.probeGateway(t, outputStr(consumerDev.Outputs, "webHost"), "/call-private", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "private-v1")
			})

			t.Run("then an unauthorized project is blocked by Calico NetworkPolicy", func(t *testing.T) {
				resp := h.probeGateway(t, outputStr(unauthDev.Outputs, "webHost"), "/call-private", nil)
				require.Equal(t, http.StatusBadGateway, resp.StatusCode, "expected 502 timeout, got %d: %s", resp.StatusCode, resp.Body)
			})
		})

		t.Run("when DisableKnative is true", func(t *testing.T) {
			t.Run("then an apps/v1 Deployment and ClusterIP Service are created instead of a Knative ksvc", func(t *testing.T) {
				dep := h.kubectl(t, "get", "deployment", "plain-web", "-n", "provider-app-dev")
				svc := h.kubectl(t, "get", "svc", "plain-web", "-n", "provider-app-dev")
				_, ksvcErr := h.kubectlCombined("get", "ksvc", "plain-web", "-n", "provider-app-dev")
				require.Contains(t, dep, "plain-web")
				require.Contains(t, svc, "ClusterIP")
				require.Error(t, ksvcErr, "expected no Knative ksvc when DisableKnative=true")
			})

			t.Run("then Envoy Gateway routes traffic to the Deployment with HTTP 200", func(t *testing.T) {
				resp := h.probeGateway(t, outputStr(providerDev.Outputs, "plainWebHost"), "/", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "plain-deploy-v1")
			})
		})

		t.Run("when Protocol is h2c, then HTTP/2 cleartext requests succeed", func(t *testing.T) {
			resp := h.probeGatewayH2C(t, outputStr(providerDev.Outputs, "h2cHost"), "/", nil)
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"proto":"HTTP/2.0"`)
			require.Contains(t, resp.Body, "h2c-v1")
		})
	})

	t.Run("given a VisibilityAuthenticated h2c service configured with JWT auth and PublicPaths", func(t *testing.T) {
		authGRPCHost := outputStr(providerDev.Outputs, "authGrpcHost")

		t.Run("then only a single JWT SecurityPolicy is created without OIDC browser policy or bypass Secret", func(t *testing.T) {
			jwtPol := h.kubectl(t, "get", "securitypolicy", "auth-grpc-jwt", "-n", "provider-app-dev")
			require.Contains(t, jwtPol, "auth-grpc-jwt")
			_, browserErr := h.kubectlCombined("get", "securitypolicy", "auth-grpc-browser", "-n", "provider-app-dev")
			_, bypassErr := h.kubectlCombined("get", "securitypolicy", "auth-grpc-bypass", "-n", "provider-app-dev")
			_, oidcSecErr := h.kubectlCombined("get", "secret", "auth-grpc-oidc-auth", "-n", "provider-app-dev")
			require.Error(t, browserErr, "JWT-only authenticated service should not create a browser OIDC policy")
			require.Error(t, bypassErr, "JWT-only authenticated service should not inherit cluster bypass policy")
			require.Error(t, oidcSecErr, "JWT-only authenticated service should not create an OIDC client secret")
		})

		t.Run("when called unauthenticated over h2c, then Envoy returns HTTP 401 without an OIDC 302 redirect", func(t *testing.T) {
			resp := h.probeGatewayH2C(t, authGRPCHost, "/", nil)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "body=%s location=%s", resp.Body, resp.Location)
			require.Empty(t, resp.Location)
		})

		t.Run("when called with an invalid Bearer JWT over h2c, then Envoy returns HTTP 401", func(t *testing.T) {
			resp := h.probeGatewayH2C(t, authGRPCHost, "/", map[string]string{"Authorization": "Bearer not-a-valid-jwt"})
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "body=%s", resp.Body)
		})

		t.Run("when called with a valid RS256 Bearer JWT over h2c, then Envoy returns HTTP 200 over HTTP/2.0", func(t *testing.T) {
			token := h.mintJWT(t)
			resp := h.probeGatewayH2C(t, authGRPCHost, "/", map[string]string{"Authorization": "Bearer " + token})
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"proto":"HTTP/2.0"`)
			require.Contains(t, resp.Body, "auth-grpc-v1")
		})

		t.Run("when calling a PublicPath (/healthz) unauthenticated over h2c, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.probeGatewayH2C(t, authGRPCHost, "/healthz", nil)
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"status":"ok"`)
		})
	})

	t.Run("given cross-project LookupEnv + LookupService (provider-app, consumer-app, unauthorized-app)", func(t *testing.T) {
		consumerDevHost := outputStr(consumerDev.Outputs, "webHost")
		consumerPR42Host := outputStr(consumerPR42.Outputs, "webHost")
		providerPR99Host := outputStr(providerPR99.Outputs, "providerApiHost")
		unauthDevHost := outputStr(unauthDev.Outputs, "webHost")
		bypassHdr := map[string]string{k8s.DefaultBypassHeaderName: kindBypassSecret}
		var matrix strings.Builder

		t.Run("when consumer-app/dev calls provider-app, then it reaches provider-app/dev (200)", func(t *testing.T) {
			resp := h.probeGateway(t, consumerDevHost, "/call-upstream", nil)
			fmt.Fprintf(&matrix, "1. consumer-app/dev -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "dev-a1b2")
		})

		t.Run("when consumer-app/preview-pr-42 calls provider-app by default, then it falls back to provider-app/dev (200)", func(t *testing.T) {
			resp := h.probeGateway(t, consumerPR42Host, "/call-upstream", bypassHdr)
			fmt.Fprintf(&matrix, "2. consumer-app/preview-pr-42 (default fallback) -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "dev-a1b2")
		})

		t.Run("when consumer-app/preview-pr-42 sets WithEnv(preview-pr-99), then it reaches provider-app/preview-pr-99 (200)", func(t *testing.T) {
			updated := deployConsumerStack(t, h, "consumer-app", "preview-pr-42", "preview-pr-99")
			require.Contains(t, outputStr(updated.Outputs, "linkedProviderUrl"), "provider-app-preview-pr-99")
			h.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
			wake := h.probeGateway(t, providerPR99Host, "/", bypassHdr)
			require.Equal(t, http.StatusOK, wake.StatusCode, "wake preview-pr-99 failed: %s", wake.Body)

			var resp gatewayResponse
			deadline := time.Now().Add(30 * time.Second)
			for {
				resp = h.probeGateway(t, consumerPR42Host, "/call-upstream", bypassHdr)
				if resp.StatusCode == http.StatusOK && strings.Contains(resp.Body, "pr99-c3d4") {
					break
				}
				if time.Now().After(deadline) {
					break
				}
				time.Sleep(1 * time.Second)
			}
			fmt.Fprintf(&matrix, "3. consumer-app/preview-pr-42 (WithEnv=preview-pr-99) -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "pr99-c3d4")
		})

		t.Run("when unauthorized-app/dev calls provider-app, then Calico NetworkPolicy blocks it (502 timeout)", func(t *testing.T) {
			resp := h.probeGateway(t, unauthDevHost, "/call-upstream", nil)
			fmt.Fprintf(&matrix, "4. unauthorized-app/dev -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusBadGateway, resp.StatusCode, "expected 502 timeout, got %d: %s", resp.StatusCode, resp.Body)
		})

		t.Run("when preview stacks are destroyed", func(t *testing.T) {
			h.destroyStack(t, "consumer-app", "preview-pr-42", consumerProgram("preview-pr-99"))
			h.destroyStack(t, "provider-app", "preview-pr-99", providerProgram("pr99-c3d4", false))

			t.Run("then preview namespaces are removed", func(t *testing.T) {
				_, err1 := h.kubectlCombined("get", "ns", "consumer-app-preview-pr-42")
				_, err2 := h.kubectlCombined("get", "ns", "provider-app-preview-pr-99")
				require.Error(t, err1)
				require.Error(t, err2)
			})

			t.Run("then consumer-app/dev still reaches provider-app/dev (200)", func(t *testing.T) {
				resp := h.probeGateway(t, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "5. post-teardown consumer-app/dev -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, resp.Body, "dev-a1b2")
			})
		})

		h.writeArtifact(t, "cross-project-matrix.txt", matrix.String())
		h.logEvent(t, "INFO", "k8s.cross_project.verified", map[string]any{"cases": 5})
	})

	t.Run("given two cluster aliases with distinct clusterIds", func(t *testing.T) {
		t.Run("when linking a public service across clusters, then Links injects the external Gateway URL", func(t *testing.T) {
			res := h.upStack(t, "cross-cluster-consumer", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				provEnv, err := openbase.LookupEnv(ctx, "provider-app")
				if err != nil {
					return err
				}
				pubAPI := k8s.LookupService(provEnv, "provider-api")
				svc, err := k8s.NewService(ctx, "caller", &k8s.ServiceArgs{
					Cluster:        k8s.LookupCluster(plat, "k8s-secondary"),
					Image:          pulumi.String(kindAppImage),
					DisableKnative: true,
					Links:          []core.Resource{pubAPI},
				})
				if err != nil {
					return err
				}
				ctx.Export("linkedProviderUrl", svc.ResolvedEnv["PROVIDER_API_URL"])
				return nil
			})
			require.Equal(t, "http://provider-app-provider-api-dev.localtest.me", outputStr(res.Outputs, "linkedProviderUrl"))
		})

		t.Run("when linking a private service across clusters, then pulumi preview fails with ErrCrossClusterPrivateLink", func(t *testing.T) {
			failOut := h.previewStackFail(t, "cross-cluster-private-fail", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				provEnv, err := openbase.LookupEnv(ctx, "provider-app")
				if err != nil {
					return err
				}
				privAPI := k8s.LookupService(provEnv, "private-api")
				_, err = k8s.NewService(ctx, "caller", &k8s.ServiceArgs{
					Cluster:        k8s.LookupCluster(plat, "k8s-secondary"),
					Image:          pulumi.String(kindAppImage),
					DisableKnative: true,
					Links:          []core.Resource{privAPI},
				})
				return err
			})
			require.Contains(t, failOut, k8s.ErrCrossClusterPrivateLink.Error())
		})
	})

	// Capture consolidated kubectl resource snapshot for human verification.
	snap := h.kubectl(t, "get", "ns", "-l", "app.kubernetes.io/managed-by=openbase", "--show-labels") + "\n" +
		h.kubectl(t, "get", "limitrange,ksvc,deploy,svc,httproute,securitypolicy,networkpolicy", "-n", "provider-app-dev")
	h.writeArtifact(t, "kubectl-resources.txt", snap)
}

// Unit tests (security & robustness) -----------------------------------------

func TestServiceUnit(t *testing.T) {
	t.Run("given invalid or insecure ServiceArgs", func(t *testing.T) {
		t.Run("when Cluster is missing, then it fails with ErrClusterRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewService(ctx, "api", &k8s.ServiceArgs{Image: pulumi.String("nginx:latest")})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))
			require.ErrorIs(t, err, k8s.ErrClusterRequired)
		})

		t.Run("when Image is missing, then it fails with ErrImageRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "api", &k8s.ServiceArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))
			require.ErrorIs(t, err, k8s.ErrImageRequired)
		})

		t.Run("when Protocol is invalid, then it fails with ErrInvalidProtocol", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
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
			require.ErrorIs(t, err, k8s.ErrInvalidProtocol)
		})

		t.Run("when VisibilityInternal lacks Auth and Cluster.InternalAuth, then it fails closed with ErrInternalAuthRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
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
			require.ErrorIs(t, err, k8s.ErrInternalAuthRequired)
		})

		t.Run("when VisibilityAuthenticated lacks ServiceArgs.Auth even when Cluster.InternalAuth is set, then it fails closed with ErrAuthRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Kubeconfig: pulumi.String("kc"),
					InternalAuth: &k8s.AuthConfig{
						OIDC: &k8s.OIDCAuthConfig{
							IssuerURL:    pulumi.String("https://accounts.google.com"),
							ClientID:     pulumi.String("staff"),
							ClientSecret: pulumi.String("secret"),
						},
					},
				})
				if err != nil {
					return err
				}
				_, err = k8s.NewService(ctx, "grpc", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					Protocol:   k8s.ProtocolH2C,
					Visibility: k8s.VisibilityAuthenticated,
				})
				return err
			}, pulumi.WithMocks("app", "dev", newK8sMocks()))
			require.ErrorIs(t, err, k8s.ErrAuthRequired)
		})
	})

	t.Run("given a gcp.Bucket linked with GCPServiceAccount Workload Identity (cloud-only)", func(t *testing.T) {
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
		require.NoError(t, err)

		// Assert.
		t.Run("then the ServiceAccount carries the iam.gke.io/gcp-service-account annotation", func(t *testing.T) {
			sas := mocks.find("kubernetes:core/v1:ServiceAccount")
			foundWI := false
			for _, sa := range sas {
				ann := sa.Inputs["metadata"].ObjectValue()["annotations"]
				if ann.IsObject() && ann.ObjectValue()["iam.gke.io/gcp-service-account"] == resource.NewStringProperty("difflab-web@cloudvoyant-openbase.iam.gserviceaccount.com") {
					foundWI = true
				}
			}
			require.True(t, foundWI)
		})

		t.Run("then a BucketIAMMember grants access to the GCP service account", func(t *testing.T) {
			mocks.assertCount(t, "gcp:storage/bucketIAMMember:BucketIAMMember", 1)
		})

		t.Run("then STORAGE_BUCKET is bound into ResolvedEnv", func(t *testing.T) {
			require.Equal(t, "difflab-io-dev-artifacts", <-bktEnvCh)
		})
	})

	t.Run("given Envoy Gateway OIDC default callback fallback when OIDCRedirectURL and OIDCCookieDomain are omitted", func(t *testing.T) {
		// Arrange.
		mocks := newK8sMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
				Org:           "cloudvoyant",
				Kubeconfig:    pulumi.String("kc"),
				BaseDomain:    pulumi.String("gcp.cloudvoyant.io"),
				TLSSecretName: pulumi.String("wildcard-tls"),
				InternalAuth: &k8s.AuthConfig{
					OIDC: &k8s.OIDCAuthConfig{
						IssuerURL:    pulumi.String("https://staff.cloudvoyant.io"),
						ClientID:     pulumi.String("staff-client"),
						ClientSecret: pulumi.String("staff-secret"),
					},
					Bypass: &k8s.BypassAuthConfig{
						Secret: pulumi.String("bypass-123"),
					},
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
		require.NoError(t, err)

		// Assert.
		oidc := findBrowserOIDCSpec(t, mocks)
		t.Run("then redirectURL defaults to the service externalURL /oauth2/callback", func(t *testing.T) {
			require.Equal(t, "https://difflab-io-pr-42.gcp.cloudvoyant.io/oauth2/callback", oidc["redirectURL"].StringValue())
		})
		t.Run("then cookieDomain is omitted", func(t *testing.T) {
			_, hasCookieDomain := oidc["cookieDomain"]
			require.False(t, hasCookieDomain)
		})
	})
}

// Private helpers ------------------------------------------------------------

func deployProviderStack(t *testing.T, h *kindHarness, stack, rev string, fullServices bool) auto.UpResult {
	t.Helper()
	return h.upStack(t, "provider-app", stack, providerProgram(rev, fullServices))
}

func deployConsumerStack(t *testing.T, h *kindHarness, project, stack, providerEnvOverride string) auto.UpResult {
	t.Helper()
	return h.upStack(t, project, stack, consumerProgram(providerEnvOverride))
}

func providerProgram(rev string, fullServices bool) pulumi.RunFunc {
	return func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := k8s.LookupCluster(plat, "k8s")

		api, err := k8s.NewService(ctx, "provider-api", &k8s.ServiceArgs{
			Cluster:         cluster,
			Image:           pulumi.String(kindAppImage),
			Port:            8080,
			Visibility:      k8s.VisibilityPublic,
			AllowedProjects: []string{"consumer-app"},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("provider-api"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String(rev),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("providerApiHost", api.Hostname)
		ctx.Export("providerApiUrl", api.URL)

		if !fullServices {
			return nil
		}

		ops, err := k8s.NewService(ctx, "ops-internal", &k8s.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(kindAppImage),
			Port:       8080,
			Visibility: k8s.VisibilityInternal,
			Auth:       &k8s.AuthConfig{PublicPaths: []string{"/healthz"}},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("ops-internal"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String("internal-ops-v1"),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("opsInternalHost", ops.Hostname)

		priv, err := k8s.NewService(ctx, "private-api", &k8s.ServiceArgs{
			Cluster:         cluster,
			Image:           pulumi.String(kindAppImage),
			Port:            8080,
			Visibility:      k8s.VisibilityPrivate,
			AllowedProjects: []string{"consumer-app"},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("private-api"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String("private-v1"),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("privateApiUrl", priv.InternalURL)

		plain, err := k8s.NewService(ctx, "plain-web", &k8s.ServiceArgs{
			Cluster:        cluster,
			Image:          pulumi.String(kindAppImage),
			Port:           8080,
			Visibility:     k8s.VisibilityPublic,
			DisableKnative: true,
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("plain-web"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String("plain-deploy-v1"),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("plainWebHost", plain.Hostname)

		h2c, err := k8s.NewService(ctx, "h2c-api", &k8s.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(kindAppImage),
			Port:       8080,
			Protocol:   k8s.ProtocolH2C,
			Visibility: k8s.VisibilityPublic,
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("h2c-api"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String("h2c-v1"),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("h2cHost", h2c.Hostname)

		authGRPC, err := k8s.NewService(ctx, "auth-grpc", &k8s.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(kindAppImage),
			Port:       8080,
			Protocol:   k8s.ProtocolH2C,
			Visibility: k8s.VisibilityAuthenticated,
			Auth: &k8s.AuthConfig{
				JWT: &k8s.JWTAuthConfig{
					IssuerURL: pulumi.String(kindJWTIssuer),
					Audiences: []string{"openbase-e2e"},
				},
				PublicPaths: []string{"/healthz"},
			},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("auth-grpc"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String("auth-grpc-v1"),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("authGrpcHost", authGRPC.Hostname)
		return nil
	}
}

func consumerProgram(providerEnvOverride string) pulumi.RunFunc {
	return func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := k8s.LookupCluster(plat, "k8s")
		provEnv, err := openbase.LookupEnv(ctx, "provider-app", openbase.WithEnv(providerEnvOverride))
		if err != nil {
			return err
		}
		links := []core.Resource{k8s.LookupService(provEnv, "provider-api")}
		if ctx.Stack() == "dev" && providerEnvOverride == "" {
			links = append(links, k8s.LookupService(provEnv, "private-api"))
		}
		web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(kindAppImage),
			Port:       8080,
			Visibility: k8s.VisibilityPublic,
			Auth:       &k8s.AuthConfig{PublicPaths: []string{"/healthz"}},
			Links:      links,
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("consumer"),
				"APP_SERVICE": pulumi.String(ctx.Project() + "-web"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("webHost", web.Hostname)
		ctx.Export("linkedProviderUrl", web.ResolvedEnv["PROVIDER_API_URL"])
		return nil
	}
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
