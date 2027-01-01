package openbase_test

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

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Integration tests (live kind — label: "kind") ------------------------------

func TestServiceIntegration(t *testing.T) {
	h := testutils.RequireKind(t)
	ensurePlatformStack(t, h)

	// Deploy provider-app/dev once (hosts public provider-api, internal ops-internal, private private-api, authenticated auth-grpc, DisableKnative plain-web, and public h2c-api).
	providerDev := deployProviderStack(t, h, "dev", "dev-a1b2", true)
	providerPR99 := deployProviderStack(t, h, "preview-pr-99", "pr99-c3d4", false)
	consumerDev := deployConsumerStack(t, h, "consumer-app", "dev", "")
	consumerPR42 := deployConsumerStack(t, h, "consumer-app", "preview-pr-42", "")

	h.WaitKsvcReady(t, "provider-app-dev", "provider-api")
	h.WaitKsvcReady(t, "provider-app-dev", "ops-internal")
	h.WaitKsvcReady(t, "provider-app-dev", "private-api")
	h.WaitKsvcReady(t, "provider-app-dev", "auth-grpc")
	h.WaitKsvcReady(t, "provider-app-dev", "h2c-api")
	h.WaitDeploymentReady(t, "provider-app-dev", "plain-web")
	h.WaitKsvcReady(t, "provider-app-preview-pr-99", "provider-api")
	h.WaitKsvcReady(t, "consumer-app-dev", "web")
	h.WaitKsvcReady(t, "consumer-app-preview-pr-42", "web")

	t.Run("given multiple services deployed in one stack (dev)", func(t *testing.T) {
		t.Run("when provisioning provider-api and ops-internal", func(t *testing.T) {
			t.Run("then they share one stack-root Namespace with canonical OpenBase labels", func(t *testing.T) {
				ns := h.Kubectl(t, "get", "ns", "provider-app-dev", "--show-labels")
				require.Contains(t, ns, "openbase-project=provider-app")
				require.Contains(t, ns, "openbase-environment=dev")
				require.Contains(t, ns, "openbase-ephemeral=false")
			})

			t.Run("then one stack-root LimitRange enforces cluster default requests", func(t *testing.T) {
				lr := h.Kubectl(t, "get", "limitrange", "openbase-defaults", "-n", "provider-app-dev", "-o", "yaml")
				require.Contains(t, lr, "cpu: 50m")
				require.Contains(t, lr, "memory: 64Mi")
			})

			t.Run("then one stack-root baseline ServiceAccount and RoleBinding exist", func(t *testing.T) {
				sa := h.Kubectl(t, "get", "sa", "openbase-workload", "-n", "provider-app-dev")
				rb := h.Kubectl(t, "get", "rolebinding", "openbase-workload-binding", "-n", "provider-app-dev")
				require.Contains(t, sa, "openbase-workload")
				require.Contains(t, rb, "openbase-workload-binding")
			})

			t.Run("then the public service returns HTTP 200 via PublicGateway without Gateway auth", func(t *testing.T) {
				resp := h.ProbeGateway(t, testutils.OutputStr(providerDev.Outputs, "providerApiHost"), "/", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "dev-a1b2")
			})

			t.Run("then a >15s request through PublicGateway and knative-local-gateway completes with HTTP 200 instead of 504", func(t *testing.T) {
				btpStatus := strings.TrimSpace(h.Kubectl(t, "get", "backendtrafficpolicy", "knative-local-gateway-timeouts", "-n", "knative-serving",
					"-o", "jsonpath={.status.ancestors[0].conditions[?(@.type=='Accepted')].status}"))
				require.Equal(t, "True", btpStatus)

				resp := h.ProbeGatewayOnce(t, testutils.OutputStr(providerDev.Outputs, "providerApiHost"), "/slow?ms=16000", nil, nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "expected >15s Knative request to succeed without 504; body=%s", resp.Body)
				require.Contains(t, resp.Body, `"sleptMs":16000`)
			})

			t.Run("then a vanity hostname outside Cluster.BaseDomain (ExtraHostnames) also routes via PublicGateway", func(t *testing.T) {
				resp := h.ProbeGateway(t, "difflab.example", "/", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "dev-a1b2")
			})

			t.Run("then omitting HealthPath/ReadyPath injects no HTTP probes and passes readiness even without /healthz or /readyz", func(t *testing.T) {
				host := testutils.OutputStr(providerDev.Outputs, "providerApiHost")
				readyProbe := strings.TrimSpace(h.Kubectl(t, "get", "ksvc", "provider-api", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.template.spec.containers[0].readinessProbe.httpGet.path}"))
				liveProbe := strings.TrimSpace(h.Kubectl(t, "get", "ksvc", "provider-api", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.template.spec.containers[0].livenessProbe.httpGet.path}"))
				require.Empty(t, readyProbe, "default openbase.Service should not inject an HTTP readinessProbe")
				require.Empty(t, liveProbe, "default openbase.Service should not inject an HTTP livenessProbe")
				require.Equal(t, http.StatusNotFound, h.ProbeGateway(t, host, "/healthz", nil).StatusCode)
				require.Equal(t, http.StatusNotFound, h.ProbeGateway(t, host, "/readyz", nil).StatusCode)
			})

			t.Run("then opt-in HealthPath and ReadyPath wire explicit HTTP liveness and readiness probes", func(t *testing.T) {
				readyProbe := strings.TrimSpace(h.Kubectl(t, "get", "ksvc", "ops-internal", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.template.spec.containers[0].readinessProbe.httpGet.path}"))
				liveProbe := strings.TrimSpace(h.Kubectl(t, "get", "ksvc", "ops-internal", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.template.spec.containers[0].livenessProbe.httpGet.path}"))
				require.Equal(t, "/readyz", readyProbe)
				require.Equal(t, "/healthz", liveProbe)
			})
		})
	})

	t.Run("given an internal service with staff OIDC (OIDCRedirectURL + OIDCCookieDomain), RS256 JWT, bypass secret, and PublicPaths", func(t *testing.T) {
		opsHost := testutils.OutputStr(providerDev.Outputs, "opsInternalHost")
		var trace strings.Builder

		t.Run("when called unauthenticated", func(t *testing.T) {
			resp := h.ProbeGateway(t, opsHost, "/", nil)
			fmt.Fprintf(&trace, "ops-internal (unauth) -> HTTP %d Location: %s\n", resp.StatusCode, resp.Location)

			t.Run("then Envoy returns HTTP 302 redirecting to OIDC", func(t *testing.T) {
				require.Equal(t, http.StatusFound, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Location, testutils.KindOIDCAuthEndpoint)
			})

			t.Run("then the redirect uses the configured fixed OIDCRedirectURL callback", func(t *testing.T) {
				parsed, err := url.Parse(resp.Location)
				require.NoError(t, err)
				require.Equal(t, testutils.KindOIDCRedirect, parsed.Query().Get("redirect_uri"))
			})

			t.Run("then the browser SecurityPolicy sets cookieDomain and aligned cookieNames.suffix", func(t *testing.T) {
				cd := strings.TrimSpace(h.Kubectl(t, "get", "securitypolicy", "ops-internal-browser", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.oidc.cookieDomain}"))
				require.Equal(t, testutils.KindCookieDomain, cd)
				suffix := strings.TrimSpace(h.Kubectl(t, "get", "securitypolicy", "ops-internal-browser", "-n", "provider-app-dev",
					"-o", "jsonpath={.spec.oidc.cookieNames.suffix}"))
				require.Equal(t, openbase.DefaultOIDCCookieSuffix, suffix)
			})
		})

		t.Run("when called with an invalid bypass header, then Envoy returns HTTP 401", func(t *testing.T) {
			resp := h.ProbeGateway(t, opsHost, "/", map[string]string{openbase.DefaultBypassHeaderName: "wrong-token"})
			fmt.Fprintf(&trace, "ops-internal (wrong bypass) -> HTTP %d\n", resp.StatusCode)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		})

		t.Run("when called with a valid bypass header, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.ProbeGateway(t, opsHost, "/", map[string]string{openbase.DefaultBypassHeaderName: testutils.KindBypassSecret})
			fmt.Fprintf(&trace, "ops-internal (valid bypass) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "internal-ops-v1")
		})

		t.Run("when called with a valid RS256 Bearer JWT, then Envoy returns HTTP 200", func(t *testing.T) {
			tok := h.MintJWT(t)
			resp := h.ProbeGateway(t, opsHost, "/", map[string]string{"Authorization": "Bearer " + tok})
			fmt.Fprintf(&trace, "ops-internal (valid RS256 JWT) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "internal-ops-v1")
		})

		t.Run("when calling a PublicPath (/healthz) unauthenticated, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.ProbeGateway(t, opsHost, "/healthz", nil)
			fmt.Fprintf(&trace, "ops-internal (PublicPath /healthz) -> HTTP %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode)
		})

		h.WriteArtifact(t, "gateway-auth-traces.txt", trace.String())
		h.LogEvent(t, "INFO", "k8s.gateway_auth.verified", map[string]any{
			"oidc_redirect_url": testutils.KindOIDCRedirect,
			"cookie_domain":     testutils.KindCookieDomain,
		})
	})

	t.Run("given a public service on a preview-* stack", func(t *testing.T) {
		previewHost := testutils.OutputStr(consumerPR42.Outputs, "webHost")
		opsHost := testutils.OutputStr(providerDev.Outputs, "opsInternalHost")

		t.Run("when called unauthenticated, then Envoy returns HTTP 302 to staff OIDC", func(t *testing.T) {
			resp := h.ProbeGateway(t, previewHost, "/", nil)
			require.Equal(t, http.StatusFound, resp.StatusCode)
			require.Contains(t, resp.Location, testutils.KindOIDCAuthEndpoint)
		})

		t.Run("when completing a full cross-subdomain OIDC login via auth.<baseDomain>/oauth2/callback with zero bypass header", func(t *testing.T) {
			// Arrange — start unauthenticated on previewHost, collecting OAuth2 pre-auth cookies scoped to cookieDomain.
			jar := map[string]*http.Cookie{}
			mergeCookies := func(incoming []*http.Cookie) {
				for _, c := range incoming {
					if c.MaxAge < 0 {
						delete(jar, c.Name)
						continue
					}
					jar[c.Name] = c
				}
			}
			cookiesForHost := func(host string) []*http.Cookie {
				var out []*http.Cookie
				for _, c := range jar {
					dom := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(c.Domain)), ".")
					hLower := strings.ToLower(host)
					if dom == "" || hLower == dom || strings.HasSuffix(hLower, "."+dom) {
						out = append(out, c)
					}
				}
				return out
			}

			// Act 1: hit previewHost unauthenticated -> 302 to IdP /authorize with redirect_uri=https://auth.localtest.me/oauth2/callback.
			initResp := h.ProbeGateway(t, previewHost, "/", nil)
			require.Equal(t, http.StatusFound, initResp.StatusCode, "body=%s", initResp.Body)
			require.Contains(t, initResp.Location, testutils.KindOIDCAuthEndpoint)
			mergeCookies(initResp.Cookies)
			require.Contains(t, jar, "OauthNonce-"+openbase.DefaultOIDCCookieSuffix, "expected aligned OauthNonce cookie")
			require.Equal(t, testutils.KindCookieDomain, strings.TrimPrefix(jar["OauthNonce-"+openbase.DefaultOIDCCookieSuffix].Domain, "."))

			// Act 2: complete authorization on the in-cluster IdP -> 302 to https://auth.localtest.me/oauth2/callback?code=...&state=...
			cbLocation := h.AuthStubAuthorize(t, initResp.Location)
			cbParsed, err := url.Parse(cbLocation)
			require.NoError(t, err)
			require.Equal(t, "auth.localtest.me", cbParsed.Hostname())
			require.Equal(t, "/oauth2/callback", cbParsed.Path)

			// Act 3: deliver callback to auth.localtest.me through Envoy Gateway (must NOT 404; must exchange code and mint cookieDomain session cookies).
			cbResp := h.ProbeGatewayOnce(t, cbParsed.Hostname(), cbParsed.RequestURI(), nil, cookiesForHost(cbParsed.Hostname()))
			require.Equal(t, http.StatusFound, cbResp.StatusCode, "callback on %s returned %d body=%s", cbParsed.Hostname(), cbResp.StatusCode, cbResp.Body)
			mergeCookies(cbResp.Cookies)
			require.Contains(t, jar, "IdToken-"+openbase.DefaultOIDCCookieSuffix, "expected aligned IdToken cookie from callback")
			require.Contains(t, jar, "OauthHMAC-"+openbase.DefaultOIDCCookieSuffix, "expected aligned OauthHMAC cookie from callback")
			require.Equal(t, testutils.KindCookieDomain, strings.TrimPrefix(jar["IdToken-"+openbase.DefaultOIDCCookieSuffix].Domain, "."))
			require.Contains(t, cbResp.Location, previewHost)

			// Assert 1: replay previewHost with ONLY the cookieDomain session cookies (zero bypass header, zero Authorization header) -> 200 OK.
			authedResp := h.ProbeGatewayOnce(t, previewHost, "/", nil, cookiesForHost(previewHost))
			require.Equal(t, http.StatusOK, authedResp.StatusCode, "authenticated preview request failed: location=%s body=%s", authedResp.Location, authedResp.Body)
			require.Contains(t, authedResp.Body, "preview-pr-42")

			// Assert 2: reuse the exact same cookieDomain session cookies on a second protected subdomain (opsHost) -> 200 OK with zero re-login.
			ssoResp := h.ProbeGatewayOnce(t, opsHost, "/", nil, cookiesForHost(opsHost))
			require.Equal(t, http.StatusOK, ssoResp.StatusCode, "cross-subdomain SSO request to %s failed: location=%s body=%s", opsHost, ssoResp.Location, ssoResp.Body)
			require.Contains(t, ssoResp.Body, "internal-ops-v1")

			h.LogEvent(t, "INFO", "k8s.oidc_roundtrip.verified", map[string]any{
				"preview_host":  previewHost,
				"callback_host": cbParsed.Hostname(),
				"sso_host":      opsHost,
				"cookie_suffix": openbase.DefaultOIDCCookieSuffix,
			})
		})

		t.Run("when called with a valid bypass header, then the minScale=0 service wakes and returns HTTP 200", func(t *testing.T) {
			minScale := strings.TrimSpace(h.Kubectl(t, "get", "ksvc", "web", "-n", "consumer-app-preview-pr-42",
				"-o", `jsonpath={.spec.template.metadata.annotations.autoscaling\.knative\.dev/min-scale}`))
			require.Equal(t, "0", minScale)

			resp := h.ProbeGateway(t, previewHost, "/", map[string]string{openbase.DefaultBypassHeaderName: testutils.KindBypassSecret})
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "preview-pr-42")
		})
	})

	t.Run("given VisibilityPrivate, DisableKnative, and Protocol=h2c modes", func(t *testing.T) {
		t.Run("when VisibilityPrivate is set", func(t *testing.T) {
			t.Run("then no HTTPRoute is created", func(t *testing.T) {
				_, err := h.KubectlCombined("get", "httproute", "private-api-route", "-n", "provider-app-dev")
				require.Error(t, err, "expected private-api to have no external HTTPRoute")
			})

			t.Run("then a linked same-cluster service reaches it over cluster-local DNS", func(t *testing.T) {
				resp := h.ProbeGateway(t, testutils.OutputStr(consumerDev.Outputs, "webHost"), "/call-private", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "private-v1")
			})
		})

		t.Run("when DisableKnative is true", func(t *testing.T) {
			t.Run("then an apps/v1 Deployment and ClusterIP Service are created instead of a Knative ksvc", func(t *testing.T) {
				dep := h.Kubectl(t, "get", "deployment", "plain-web", "-n", "provider-app-dev")
				svc := h.Kubectl(t, "get", "svc", "plain-web", "-n", "provider-app-dev")
				_, ksvcErr := h.KubectlCombined("get", "ksvc", "plain-web", "-n", "provider-app-dev")
				require.Contains(t, dep, "plain-web")
				require.Contains(t, svc, "ClusterIP")
				require.Error(t, ksvcErr, "expected no Knative ksvc when DisableKnative=true")
			})

			t.Run("then Envoy Gateway routes traffic to the Deployment with HTTP 200", func(t *testing.T) {
				resp := h.ProbeGateway(t, testutils.OutputStr(providerDev.Outputs, "plainWebHost"), "/", nil)
				require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
				require.Contains(t, resp.Body, "plain-deploy-v1")
			})
		})

		t.Run("when Protocol is h2c, then HTTP/2 cleartext requests succeed", func(t *testing.T) {
			resp := h.ProbeGatewayH2C(t, testutils.OutputStr(providerDev.Outputs, "h2cHost"), "/", nil)
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"proto":"HTTP/2.0"`)
			require.Contains(t, resp.Body, "h2c-v1")
		})
	})

	t.Run("given a VisibilityAuthenticated h2c service configured with JWT auth and PublicPaths", func(t *testing.T) {
		authGRPCHost := testutils.OutputStr(providerDev.Outputs, "authGrpcHost")

		t.Run("then only a single JWT SecurityPolicy is created without OIDC browser policy or bypass Secret", func(t *testing.T) {
			jwtPol := h.Kubectl(t, "get", "securitypolicy", "auth-grpc-jwt", "-n", "provider-app-dev")
			require.Contains(t, jwtPol, "auth-grpc-jwt")
			_, browserErr := h.KubectlCombined("get", "securitypolicy", "auth-grpc-browser", "-n", "provider-app-dev")
			_, bypassErr := h.KubectlCombined("get", "securitypolicy", "auth-grpc-bypass", "-n", "provider-app-dev")
			_, oidcSecErr := h.KubectlCombined("get", "secret", "auth-grpc-oidc-auth", "-n", "provider-app-dev")
			require.Error(t, browserErr, "JWT-only authenticated service should not create a browser OIDC policy")
			require.Error(t, bypassErr, "JWT-only authenticated service should not inherit cluster bypass policy")
			require.Error(t, oidcSecErr, "JWT-only authenticated service should not create an OIDC client secret")
		})

		t.Run("when called unauthenticated over h2c, then Envoy returns HTTP 401 without an OIDC 302 redirect", func(t *testing.T) {
			resp := h.ProbeGatewayH2C(t, authGRPCHost, "/", nil)
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "body=%s location=%s", resp.Body, resp.Location)
			require.Empty(t, resp.Location)
		})

		t.Run("when called with an invalid Bearer JWT over h2c, then Envoy returns HTTP 401", func(t *testing.T) {
			resp := h.ProbeGatewayH2C(t, authGRPCHost, "/", map[string]string{"Authorization": "Bearer not-a-valid-jwt"})
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "body=%s", resp.Body)
		})

		t.Run("when called with a valid RS256 Bearer JWT over h2c, then Envoy returns HTTP 200 over HTTP/2.0", func(t *testing.T) {
			token := h.MintJWT(t)
			resp := h.ProbeGatewayH2C(t, authGRPCHost, "/", map[string]string{"Authorization": "Bearer " + token})
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"proto":"HTTP/2.0"`)
			require.Contains(t, resp.Body, "auth-grpc-v1")
		})

		t.Run("when calling a PublicPath (/healthz) unauthenticated over h2c, then Envoy returns HTTP 200", func(t *testing.T) {
			resp := h.ProbeGatewayH2C(t, authGRPCHost, "/healthz", nil)
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Equal(t, "HTTP/2.0", resp.Proto)
			require.Contains(t, resp.Body, `"status":"ok"`)
		})
	})

	t.Run("given cross-project LookupEnv + LookupService (provider-app and consumer-app)", func(t *testing.T) {
		consumerDevHost := testutils.OutputStr(consumerDev.Outputs, "webHost")
		consumerPR42Host := testutils.OutputStr(consumerPR42.Outputs, "webHost")
		providerPR99Host := testutils.OutputStr(providerPR99.Outputs, "providerApiHost")
		bypassHdr := map[string]string{openbase.DefaultBypassHeaderName: testutils.KindBypassSecret}
		var matrix strings.Builder

		t.Run("when consumer-app/dev calls provider-app, then it reaches provider-app/dev (200)", func(t *testing.T) {
			resp := h.ProbeGateway(t, consumerDevHost, "/call-upstream", nil)
			fmt.Fprintf(&matrix, "1. consumer-app/dev -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "dev-a1b2")
		})

		t.Run("when consumer-app/preview-pr-42 calls provider-app by default, then it falls back to provider-app/dev (200)", func(t *testing.T) {
			resp := h.ProbeGateway(t, consumerPR42Host, "/call-upstream", bypassHdr)
			fmt.Fprintf(&matrix, "2. consumer-app/preview-pr-42 (default fallback) -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
			require.Equal(t, http.StatusOK, resp.StatusCode, "body=%s", resp.Body)
			require.Contains(t, resp.Body, "dev-a1b2")
		})

		t.Run("when consumer-app/preview-pr-42 sets WithEnv(preview-pr-99), then it reaches provider-app/preview-pr-99 (200)", func(t *testing.T) {
			updated := deployConsumerStack(t, h, "consumer-app", "preview-pr-42", "preview-pr-99")
			require.Contains(t, testutils.OutputStr(updated.Outputs, "linkedProviderUrl"), "provider-app-preview-pr-99")
			h.WaitKsvcReady(t, "consumer-app-preview-pr-42", "web")
			wake := h.ProbeGateway(t, providerPR99Host, "/", bypassHdr)
			require.Equal(t, http.StatusOK, wake.StatusCode, "wake preview-pr-99 failed: %s", wake.Body)

			var resp testutils.GatewayResponse
			deadline := time.Now().Add(30 * time.Second)
			for {
				resp = h.ProbeGateway(t, consumerPR42Host, "/call-upstream", bypassHdr)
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

		t.Run("when preview stacks are destroyed", func(t *testing.T) {
			h.DestroyStack(t, "consumer-app", "preview-pr-42", consumerProgram("preview-pr-99"))
			h.DestroyStack(t, "provider-app", "preview-pr-99", providerProgram("pr99-c3d4", false))

			t.Run("then preview namespaces are removed", func(t *testing.T) {
				_, err1 := h.KubectlCombined("get", "ns", "consumer-app-preview-pr-42")
				_, err2 := h.KubectlCombined("get", "ns", "provider-app-preview-pr-99")
				require.Error(t, err1)
				require.Error(t, err2)
			})

			t.Run("then consumer-app/dev still reaches provider-app/dev (200)", func(t *testing.T) {
				resp := h.ProbeGateway(t, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "4. post-teardown consumer-app/dev -> %d %s\n", resp.StatusCode, strings.TrimSpace(resp.Body))
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Contains(t, resp.Body, "dev-a1b2")
			})
		})

		h.WriteArtifact(t, "cross-project-matrix.txt", matrix.String())
		h.LogEvent(t, "INFO", "k8s.cross_project.verified", map[string]any{"cases": 4})
	})

	t.Run("given two cluster aliases with distinct clusterIds", func(t *testing.T) {
		t.Run("when linking a public service across clusters, then Links injects the external Gateway URL", func(t *testing.T) {
			res := h.UpStack(t, "cross-cluster-consumer", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				provEnv, err := openbase.LookupEnv(ctx, "provider-app")
				if err != nil {
					return err
				}
				pubAPI := openbase.LookupService(provEnv, "provider-api")
				svc, err := openbase.NewService(ctx, "caller", &openbase.ServiceArgs{
					Cluster:        openbase.LookupManagedCluster(plat, "k8s-secondary"),
					Image:          pulumi.String(testutils.KindAppImage),
					DisableKnative: true,
					Links:          []core.Resource{pubAPI},
				})
				if err != nil {
					return err
				}
				ctx.Export("linkedProviderUrl", svc.ResolvedEnv["PROVIDER_API_URL"])
				return nil
			})
			require.Equal(t, "http://provider-app-provider-api-dev.localtest.me", testutils.OutputStr(res.Outputs, "linkedProviderUrl"))
		})

		t.Run("when linking a private service across clusters, then pulumi preview fails with ErrCrossClusterPrivateLink", func(t *testing.T) {
			failOut := h.PreviewStackFail(t, "cross-cluster-private-fail", "dev", func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				provEnv, err := openbase.LookupEnv(ctx, "provider-app")
				if err != nil {
					return err
				}
				privAPI := openbase.LookupService(provEnv, "private-api")
				_, err = openbase.NewService(ctx, "caller", &openbase.ServiceArgs{
					Cluster:        openbase.LookupManagedCluster(plat, "k8s-secondary"),
					Image:          pulumi.String(testutils.KindAppImage),
					DisableKnative: true,
					Links:          []core.Resource{privAPI},
				})
				return err
			})
			require.Contains(t, failOut, openbase.ErrCrossClusterPrivateLink.Error())
		})
	})

	// Capture consolidated kubectl resource snapshot for human verification.
	snap := h.Kubectl(t, "get", "ns", "-l", "app.kubernetes.io/managed-by=openbase", "--show-labels") + "\n" +
		h.Kubectl(t, "get", "limitrange,ksvc,deploy,svc,httproute,securitypolicy", "-n", "provider-app-dev")
	h.WriteArtifact(t, "kubectl-resources.txt", snap)
}

// Unit tests (security & robustness) -----------------------------------------

func TestServiceUnit(t *testing.T) {
	t.Run("given openbase.NewService with memoized DefaultPlatform and DefaultShared", func(t *testing.T) {
		t.Run("when Cluster is omitted on a multi-cluster platform with one Default: true cluster and Links include a gcp.Bucket, then it places on the default cluster and auto-brokers keyless GKE Workload Identity IAM", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			clusterIDCh := make(chan string, 1)
			urlCh := make(chan string, 1)
			var hasKnativeService bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				bkt, err := gcp.NewBucket(ctx, "uploads", nil)
				if err != nil {
					return err
				}
				svc, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
					Links: []core.Resource{bkt},
				})
				if err != nil {
					return err
				}
				hasKnativeService = svc.KnativeService != nil
				svc.ClusterID.ApplyT(func(v string) string { clusterIDCh <- v; return v })
				svc.URL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasKnativeService)
			require.Equal(t, "cloudvoyant-gcp-shared", <-clusterIDCh)
			require.Equal(t, "https://difflab-io-api-dev.based.cloudvoyant.io", <-urlCh)

			iamRec, ok := mocks.findFirst("gcp:storage/bucketIAMMember:BucketIAMMember")
			require.True(t, ok)
			require.Equal(t, "roles/storage.objectAdmin", iamRec.inputs["role"].StringValue())
			require.Equal(
				t,
				"principal://iam.googleapis.com/projects/486452932134/locations/global/workloadIdentityPools/devops-466002.svc.id.goog/subject/ns/difflab-io-dev/sa/openbase-workload",
				iamRec.inputs["member"].StringValue(),
			)
		})

		t.Run("when ClusterName selects a non-default platform cluster, then that service targets it while omitting ClusterName lands on the default cluster", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			defaultClusterCh := make(chan string, 1)
			overrideClusterCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				api, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
				})
				if err != nil {
					return err
				}
				worker, err := openbase.NewService(ctx, "worker", &openbase.ServiceArgs{
					ClusterName: "aws-prod",
					Image:       pulumi.String("ghcr.io/cloudvoyant/worker:v1"),
				})
				if err != nil {
					return err
				}
				api.ClusterID.ApplyT(func(v string) string { defaultClusterCh <- v; return v })
				worker.ClusterID.ApplyT(func(v string) string { overrideClusterCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "cloudvoyant-gcp-shared", <-defaultClusterCh)
			require.Equal(t, "cloudvoyant-aws-prod", <-overrideClusterCh)
		})

		t.Run("when multiple platform clusters exist with no Default: true, then NewService fails fast with core.ErrAmbiguousResource", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			mocks.platformStackOutputs = defaultPlatformManifestOutputs("gcp-shared", false, "aws-prod", false)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Image: pulumi.String("ghcr.io/cloudvoyant/api:v1"),
				})
				return err
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.ErrorIs(t, err, core.ErrAmbiguousResource)
		})
	})

	t.Run("given invalid or insecure ServiceArgs", func(t *testing.T) {
		t.Run("when Image is missing, then it fails with ErrImageRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("app", "dev", testutils.NewPulumiMocks()))
			require.ErrorIs(t, err, openbase.ErrImageRequired)
		})

		t.Run("when Protocol is invalid, then it fails with ErrInvalidProtocol", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Cluster:  cl,
					Image:    pulumi.String("nginx:latest"),
					Protocol: "ftp",
				})
				return err
			}, pulumi.WithMocks("app", "dev", testutils.NewPulumiMocks()))
			require.ErrorIs(t, err, openbase.ErrInvalidProtocol)
		})

		t.Run("when VisibilityInternal lacks Auth and Cluster.InternalAuth, then it fails closed with ErrInternalAuthRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "ops", &openbase.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					Visibility: openbase.VisibilityInternal,
				})
				return err
			}, pulumi.WithMocks("app", "dev", testutils.NewPulumiMocks()))
			require.ErrorIs(t, err, openbase.ErrInternalAuthRequired)
		})

		t.Run("when VisibilityAuthenticated lacks ServiceArgs.Auth even when Cluster.InternalAuth is set, then it fails closed with ErrAuthRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
					InternalAuth: &openbase.AuthConfig{
						OIDC: &openbase.OIDCAuthConfig{
							IssuerURL:    pulumi.String("https://accounts.google.com"),
							ClientID:     pulumi.String("staff"),
							ClientSecret: pulumi.String("secret"),
						},
					},
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "grpc", &openbase.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					Protocol:   openbase.ProtocolH2C,
					Visibility: openbase.VisibilityAuthenticated,
				})
				return err
			}, pulumi.WithMocks("app", "dev", testutils.NewPulumiMocks()))
			require.ErrorIs(t, err, openbase.ErrAuthRequired)
		})
	})

	t.Run("given a gcp.Bucket linked via cloud-agnostic IdentityFederations and ServiceAccountAnnotations", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()
		bktEnvCh := make(chan string, 1)

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				SkipAddons: true,
			})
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
			fid, err := gcp.NewFederatedIdentity(ctx, "web-id", &gcp.FederatedIdentityArgs{
				ProjectName: "difflab-io",
				Environment: "dev",
				GCPProject:  pulumi.String("cloudvoyant-openbase"),
			})
			if err != nil {
				return err
			}
			web, err := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
				ProjectName: "difflab-io",
				Environment: "dev",
				Cluster:     cl,
				Image:       pulumi.String("ghcr.io/cloudvoyant/web:dev"),
				ServiceAccountAnnotations: map[string]pulumi.StringInput{
					"iam.gke.io/gcp-service-account": fid.ServiceAccountEmail,
				},
				IdentityFederations: []core.IdentityBroker{fid},
				Links:               []core.Resource{bkt},
			})
			if err != nil {
				return err
			}
			web.ResolvedEnv["STORAGE_BUCKET"].ApplyT(func(v string) string { bktEnvCh <- v; return v })
			return nil
		}, pulumi.WithMocks("difflab-io", "dev", mocks))
		require.NoError(t, err)

		// Assert.
		t.Run("then the ServiceAccount carries the configured Workload Identity annotation", func(t *testing.T) {
			sas := mocks.Find("kubernetes:core/v1:ServiceAccount")
			foundWI := false
			for _, sa := range sas {
				ann := sa.Inputs["metadata"].ObjectValue()["annotations"]
				if ann.IsObject() && ann.ObjectValue()["iam.gke.io/gcp-service-account"].IsString() &&
					strings.Contains(ann.ObjectValue()["iam.gke.io/gcp-service-account"].StringValue(), "@cloudvoyant-openbase.iam.gserviceaccount.com") {
					foundWI = true
				}
			}
			require.True(t, foundWI)
		})

		t.Run("then a BucketIAMMember grants access to the brokered cloud identity", func(t *testing.T) {
			mocks.AssertCount(t, "gcp:storage/bucketIAMMember:BucketIAMMember", 1)
		})

		t.Run("then STORAGE_BUCKET is bound into ResolvedEnv", func(t *testing.T) {
			require.Equal(t, "difflab-io-dev-artifacts", <-bktEnvCh)
		})
	})

	t.Run("given Envoy Gateway OIDC default callback fallback when RedirectURL and CookieDomain are omitted", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "cloudvoyant",
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				BaseDomain: "gcp.cloudvoyant.io",
				SkipAddons: true,
				Gateway:    &openbase.GatewayConfig{TLSSecretName: pulumi.String("wildcard-tls")},
				InternalAuth: &openbase.AuthConfig{
					OIDC: &openbase.OIDCAuthConfig{
						IssuerURL:    pulumi.String("https://staff.cloudvoyant.io"),
						ClientID:     pulumi.String("staff-client"),
						ClientSecret: pulumi.String("staff-secret"),
					},
					Bypass: &openbase.BypassAuthConfig{
						Secret: pulumi.String("bypass-123"),
					},
				},
			})
			if err != nil {
				return err
			}
			_, err = openbase.NewService(ctx, "web", &openbase.ServiceArgs{
				Cluster:    cl,
				Image:      pulumi.String("ghcr.io/cloudvoyant/web:pr-42"),
				Visibility: openbase.VisibilityPublic,
			})
			return err
		}, pulumi.WithMocks("difflab-io", "preview-pr-42", mocks))
		require.NoError(t, err)

		// Assert.
		oidc := findBrowserOIDCSpec(t, mocks)
		t.Run("then redirectURL defaults to the service externalURL /oauth2/callback", func(t *testing.T) {
			require.Equal(t, "https://difflab-io-pr-42.gcp.cloudvoyant.io/oauth2/callback", oidc["redirectURL"].StringValue())
		})
		t.Run("then cookieDomain is omitted and cookieNames.suffix defaults to openbase", func(t *testing.T) {
			_, hasCookieDomain := oidc["cookieDomain"]
			require.False(t, hasCookieDomain)
			require.Equal(t, openbase.DefaultOIDCCookieSuffix, oidc["cookieNames"].ObjectValue()["suffix"].StringValue())
		})
	})

	t.Run("given a custom OIDC CookieSuffix configured on ManagedCluster", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "cloudvoyant",
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				BaseDomain: "based.cloudvoyant.io",
				SkipAddons: true,
				InternalAuth: &openbase.AuthConfig{
					OIDC: &openbase.OIDCAuthConfig{
						IssuerURL:    pulumi.String("https://accounts.google.com"),
						ClientID:     pulumi.String("staff-client"),
						ClientSecret: pulumi.String("staff-secret"),
						RedirectURL:  pulumi.String("https://auth.based.cloudvoyant.io/oauth2/callback"),
						CookieDomain: pulumi.String("based.cloudvoyant.io"),
						CookieSuffix: "staff",
					},
				},
			})
			if err != nil {
				return err
			}
			_, err = openbase.NewService(ctx, "web", &openbase.ServiceArgs{
				Cluster:    cl,
				Image:      pulumi.String("ghcr.io/cloudvoyant/web:pr-42"),
				Visibility: openbase.VisibilityPublic,
			})
			return err
		}, pulumi.WithMocks("difflab-io", "preview-pr-42", mocks))
		require.NoError(t, err)

		// Assert.
		oidc := findBrowserOIDCSpec(t, mocks)
		t.Run("then both the callback SecurityPolicy and service SecurityPolicy align on the custom cookieNames.suffix", func(t *testing.T) {
			require.Equal(t, "staff", oidc["cookieNames"].ObjectValue()["suffix"].StringValue())
			var cbSuffix string
			for _, pol := range mocks.Find("kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy") {
				if pol.Name == "k8s-oidc-callback-policy" {
					cbSuffix = pol.Inputs["spec"].ObjectValue()["oidc"].ObjectValue()["cookieNames"].ObjectValue()["suffix"].StringValue()
				}
			}
			require.Equal(t, "staff", cbSuffix)
		})
	})

	t.Run("given HTTPRoute timeout propagation (CLO-323) and Knative terminationGracePeriodSeconds omission (CLO-321)", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "cloudvoyant",
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				BaseDomain: "based.cloudvoyant.io",
				SkipAddons: true,
				InternalAuth: &openbase.AuthConfig{
					Bypass: &openbase.BypassAuthConfig{Secret: pulumi.String("bypass-123")},
				},
			})
			if err != nil {
				return err
			}
			if _, err := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
				Cluster:                    cl,
				Image:                      pulumi.String("ghcr.io/cloudvoyant/web:dev"),
				Visibility:                 openbase.VisibilityPublic,
				TerminationGracePeriodSecs: 45,
			}); err != nil {
				return err
			}
			if _, err := openbase.NewService(ctx, "slow-api", &openbase.ServiceArgs{
				Cluster:                    cl,
				Image:                      pulumi.String("ghcr.io/cloudvoyant/api:dev"),
				Visibility:                 openbase.VisibilityInternal,
				Scale:                      &openbase.ScaleConfig{TimeoutSecs: 120},
				TerminationGracePeriodSecs: 45,
				DisableKnative:             true,
			}); err != nil {
				return err
			}
			return nil
		}, pulumi.WithMocks("difflab-io", "preview-pr-99", mocks))
		require.NoError(t, err)

		// Assert.
		t.Run("then HTTPRoute rules propagate default 3600s and custom Scale.TimeoutSecs into request and backendRequest timeouts", func(t *testing.T) {
			routes := mocks.Find("kubernetes:gateway.networking.k8s.io/v1:HTTPRoute")
			require.Len(t, routes, 2)
			byName := map[string]testutils.MockRecord{}
			for _, r := range routes {
				byName[r.Name] = r
			}
			for _, tc := range []struct {
				name, want string
			}{
				{"web-httproute", "3600s"},
				{"slow-api-httproute", "120s"},
			} {
				rules := byName[tc.name].Inputs["spec"].ObjectValue()["rules"].ArrayValue()
				require.NotEmpty(t, rules)
				for _, ruleVal := range rules {
					timeouts := ruleVal.ObjectValue()["timeouts"].ObjectValue()
					require.Equal(t, tc.want, timeouts["request"].StringValue())
					require.Equal(t, tc.want, timeouts["backendRequest"].StringValue())
				}
			}
		})

		t.Run("then Knative Service omits unsupported terminationGracePeriodSeconds while DisableKnative Deployment retains it", func(t *testing.T) {
			ksvcs := mocks.Find("kubernetes:serving.knative.dev/v1:Service")
			require.Len(t, ksvcs, 1)
			ksvcPodSpec := ksvcs[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()
			_, hasTermGrace := ksvcPodSpec["terminationGracePeriodSeconds"]
			require.False(t, hasTermGrace, "serving.knative.dev/v1 Service CRD rejects terminationGracePeriodSeconds")

			deps := mocks.Find("kubernetes:apps/v1:Deployment")
			require.Len(t, deps, 1)
			depPodSpec := deps[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()
			require.Equal(t, float64(45), depPodSpec["terminationGracePeriodSeconds"].NumberValue())
		})
	})

	t.Run("given opt-in HealthPath and ReadyPath probe configuration", func(t *testing.T) {
		t.Run("when HealthPath and ReadyPath are omitted or set to '-'", func(t *testing.T) {
			// Arrange.
			mocks := testutils.NewPulumiMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				if _, err := openbase.NewService(ctx, "default-ksvc", &openbase.ServiceArgs{
					Cluster: cl,
					Image:   pulumi.String("nginx:latest"),
				}); err != nil {
					return err
				}
				if _, err := openbase.NewService(ctx, "dash-ksvc", &openbase.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					HealthPath: "-",
					ReadyPath:  "-",
				}); err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "default-dep", &openbase.ServiceArgs{
					Cluster:        cl,
					Image:          pulumi.String("nginx:latest"),
					DisableKnative: true,
				})
				return err
			}, pulumi.WithMocks("app", "dev", mocks))
			require.NoError(t, err)

			// Assert.
			t.Run("then Knative containers omit HTTP readinessProbe and livenessProbe", func(t *testing.T) {
				ksvcs := mocks.Find("kubernetes:serving.knative.dev/v1:Service")
				require.Len(t, ksvcs, 2)
				for _, ks := range ksvcs {
					c := findKnativeContainer(t, ks)
					_, hasReady := c["readinessProbe"]
					_, hasLive := c["livenessProbe"]
					require.False(t, hasReady, "expected no readinessProbe on %s", ks.Name)
					require.False(t, hasLive, "expected no livenessProbe on %s", ks.Name)
				}
			})

			t.Run("then DisableKnative Deployment containers omit HTTP readinessProbe and livenessProbe", func(t *testing.T) {
				deps := mocks.Find("kubernetes:apps/v1:Deployment")
				require.Len(t, deps, 1)
				c := deps[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()
				_, hasReady := c["readinessProbe"]
				_, hasLive := c["livenessProbe"]
				require.False(t, hasReady)
				require.False(t, hasLive)
			})
		})

		t.Run("when explicit HealthPath and ReadyPath are provided", func(t *testing.T) {
			// Arrange.
			mocks := testutils.NewPulumiMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				if _, err := openbase.NewService(ctx, "probed-ksvc", &openbase.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("nginx:latest"),
					Port:       3000,
					HealthPath: "/api/healthz",
					ReadyPath:  "/api/readyz",
				}); err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "probed-dep", &openbase.ServiceArgs{
					Cluster:        cl,
					Image:          pulumi.String("nginx:latest"),
					Port:           3000,
					DisableKnative: true,
					HealthPath:     "/api/healthz",
					ReadyPath:      "/api/readyz",
				})
				return err
			}, pulumi.WithMocks("app", "dev", mocks))
			require.NoError(t, err)

			// Assert.
			t.Run("then Knative containers wire HTTP livenessProbe and readinessProbe on the configured port", func(t *testing.T) {
				ksvcs := mocks.Find("kubernetes:serving.knative.dev/v1:Service")
				require.Len(t, ksvcs, 1)
				c := findKnativeContainer(t, ksvcs[0])
				require.Equal(t, "/api/readyz", c["readinessProbe"].ObjectValue()["httpGet"].ObjectValue()["path"].StringValue())
				require.Equal(t, float64(3000), c["readinessProbe"].ObjectValue()["httpGet"].ObjectValue()["port"].NumberValue())
				require.Equal(t, "/api/healthz", c["livenessProbe"].ObjectValue()["httpGet"].ObjectValue()["path"].StringValue())
				require.Equal(t, float64(3000), c["livenessProbe"].ObjectValue()["httpGet"].ObjectValue()["port"].NumberValue())
			})

			t.Run("then DisableKnative Deployment containers wire HTTP livenessProbe and readinessProbe", func(t *testing.T) {
				deps := mocks.Find("kubernetes:apps/v1:Deployment")
				require.Len(t, deps, 1)
				c := deps[0].Inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()
				require.Equal(t, "/api/readyz", c["readinessProbe"].ObjectValue()["httpGet"].ObjectValue()["path"].StringValue())
				require.Equal(t, "/api/healthz", c["livenessProbe"].ObjectValue()["httpGet"].ObjectValue()["path"].StringValue())
			})
		})
	})

	t.Run("given a product graduating from the shared platform cluster to a named cluster alias", func(t *testing.T) {
		t.Run("when swapping one line from openbase.LookupManagedCluster(plat, \"k8s\") to openbase.LookupManagedCluster(plat, \"k8s-difflab\"), then linked service URL switches from cluster-local DNS to cross-cluster HTTPS", func(t *testing.T) {
			// Arrange.
			sharedURLCh := make(chan string, 1)
			graduatedURLCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				sharedCluster, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kc-shared")),
					BaseDomain: "gcp.cloudvoyant.io",
					SkipAddons: true,
					Gateway:    &openbase.GatewayConfig{TLSSecretName: pulumi.String("tls-shared")},
				})
				if err != nil {
					return err
				}
				dedicatedCluster, err := openbase.NewManagedCluster(ctx, "k8s-difflab", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     openbase.Kubeconfig(pulumi.String("kc-difflab")),
					BaseDomain: "difflab.gcp.cloudvoyant.io",
					SkipAddons: true,
					Gateway:    &openbase.GatewayConfig{TLSSecretName: pulumi.String("tls-difflab")},
				})
				if err != nil {
					return err
				}
				platScope := core.NewLocalAccountScopeRef("cloudvoyant/platform/platform", map[string]core.AccountResource{
					"k8s":         sharedCluster,
					"k8s-difflab": dedicatedCluster,
				})
				premiseAPI, err := openbase.NewService(ctx, "premise-api", &openbase.ServiceArgs{
					ProjectName: "premise-io",
					Environment: "dev",
					Cluster:     openbase.LookupManagedCluster(platScope, "k8s"),
					Image:       pulumi.String("ghcr.io/cloudvoyant/premise:dev"),
					Visibility:  openbase.VisibilityPublic,
				})
				if err != nil {
					return err
				}
				premiseEnv := core.NewLocalResourceScopeRef("cloudvoyant/premise-io/dev", map[string]core.Resource{
					"premise-api": premiseAPI,
				})
				webShared, err := openbase.NewService(ctx, "web-stage1", &openbase.ServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Cluster:     openbase.LookupManagedCluster(platScope, "k8s"),
					Image:       pulumi.String("ghcr.io/cloudvoyant/difflab:dev"),
					Links:       []core.Resource{openbase.LookupService(premiseEnv, "premise-api")},
				})
				if err != nil {
					return err
				}
				webGraduated, err := openbase.NewService(ctx, "web-stage2", &openbase.ServiceArgs{
					ProjectName: "difflab-io",
					Environment: "dev",
					Cluster:     openbase.LookupManagedCluster(platScope, "k8s-difflab"),
					Image:       pulumi.String("ghcr.io/cloudvoyant/difflab:dev"),
					Links:       []core.Resource{openbase.LookupService(premiseEnv, "premise-api")},
				})
				if err != nil {
					return err
				}
				webShared.ResolvedEnv["PREMISE_API_URL"].ApplyT(func(v string) string { sharedURLCh <- v; return v })
				webGraduated.ResolvedEnv["PREMISE_API_URL"].ApplyT(func(v string) string { graduatedURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", testutils.NewPulumiMocks()))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "http://premise-api.premise-io-dev.svc.cluster.local", <-sharedURLCh)
			require.Equal(t, "https://premise-io-premise-api-dev.gcp.cloudvoyant.io", <-graduatedURLCh)
		})
	})
}

// Private helpers ------------------------------------------------------------

func deployProviderStack(t *testing.T, h *testutils.KindHarness, stack, rev string, fullServices bool) auto.UpResult {
	t.Helper()
	return h.UpStack(t, "provider-app", stack, providerProgram(rev, fullServices))
}

func deployConsumerStack(t *testing.T, h *testutils.KindHarness, project, stack, providerEnvOverride string) auto.UpResult {
	t.Helper()
	return h.UpStack(t, project, stack, consumerProgram(providerEnvOverride))
}

func providerProgram(rev string, fullServices bool) pulumi.RunFunc {
	return func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := openbase.LookupManagedCluster(plat, "k8s")

		var extraHosts []string
		if fullServices {
			extraHosts = []string{"difflab.example"}
		}
		api, err := openbase.NewService(ctx, "provider-api", &openbase.ServiceArgs{
			Cluster:        cluster,
			Image:          pulumi.String(testutils.KindAppImage),
			Port:           8080,
			Visibility:     openbase.VisibilityPublic,
			ExtraHostnames: extraHosts,
			Env: map[string]pulumi.StringInput{
				"APP_MODE":                 pulumi.String("provider"),
				"APP_SERVICE":              pulumi.String("provider-api"),
				"APP_ENV":                  pulumi.String(ctx.Stack()),
				"APP_REV":                  pulumi.String(rev),
				"DISABLE_HEALTH_ENDPOINTS": pulumi.String("1"),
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

		ops, err := openbase.NewService(ctx, "ops-internal", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(testutils.KindAppImage),
			Port:       8080,
			Visibility: openbase.VisibilityInternal,
			HealthPath: "/healthz",
			ReadyPath:  "/readyz",
			Auth:       &openbase.AuthConfig{PublicPaths: []string{"/healthz"}},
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

		priv, err := openbase.NewService(ctx, "private-api", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(testutils.KindAppImage),
			Port:       8080,
			Visibility: openbase.VisibilityPrivate,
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

		plain, err := openbase.NewService(ctx, "plain-web", &openbase.ServiceArgs{
			Cluster:        cluster,
			Image:          pulumi.String(testutils.KindAppImage),
			Port:           8080,
			Visibility:     openbase.VisibilityPublic,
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

		h2c, err := openbase.NewService(ctx, "h2c-api", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(testutils.KindAppImage),
			Port:       8080,
			Protocol:   openbase.ProtocolH2C,
			Visibility: openbase.VisibilityPublic,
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

		authGRPC, err := openbase.NewService(ctx, "auth-grpc", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(testutils.KindAppImage),
			Port:       8080,
			Protocol:   openbase.ProtocolH2C,
			Visibility: openbase.VisibilityAuthenticated,
			Auth: &openbase.AuthConfig{
				JWT: &openbase.JWTAuthConfig{
					IssuerURL: pulumi.String(testutils.KindJWTIssuer),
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
		cluster := openbase.LookupManagedCluster(plat, "k8s")
		provEnv, err := openbase.LookupEnv(ctx, "provider-app", openbase.WithEnv(providerEnvOverride))
		if err != nil {
			return err
		}
		links := []core.Resource{openbase.LookupService(provEnv, "provider-api")}
		if ctx.Stack() == "dev" && providerEnvOverride == "" {
			links = append(links, openbase.LookupService(provEnv, "private-api"))
		}
		web, err := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(testutils.KindAppImage),
			Port:       8080,
			Visibility: openbase.VisibilityPublic,
			Auth:       &openbase.AuthConfig{PublicPaths: []string{"/healthz"}},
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

func findKnativeContainer(t *testing.T, ks testutils.MockRecord) resource.PropertyMap {
	t.Helper()
	return ks.Inputs["spec"].ObjectValue()["template"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()[0].ObjectValue()
}

func findBrowserOIDCSpec(t *testing.T, mocks *testutils.PulumiMocks) resource.PropertyMap {
	t.Helper()
	policies := mocks.Find("kubernetes:gateway.envoyproxy.io/v1alpha1:SecurityPolicy")
	for _, pol := range policies {
		if pol.Name == "web-browser-policy" {
			return pol.Inputs["spec"].ObjectValue()["oidc"].ObjectValue()
		}
	}
	t.Fatalf("web-browser-policy SecurityPolicy not found in %d policies", len(policies))
	return nil
}
