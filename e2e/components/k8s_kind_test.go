package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

func TestK8sKind(t *testing.T) {
	if os.Getenv("OPENBASE_TEST_KIND") != "1" && os.Getenv("OPENBASE_TEST_LIVE") != "1" {
		t.Skip("set OPENBASE_TEST_KIND=1 (or run `mise run e2e:k8s`) to execute live local kind Kubernetes E2E")
	}

	t.Run("given a live kind cluster with Calico, Envoy Gateway, Knative Serving, and agent-sandbox", func(t *testing.T) {
		// Arrange — setup output dir, structured logs, kind cluster, controllers, auth-stub, and Pulumi workspaces.
		env := setupKindE2EEnv(t)

		t.Run("when provisioning platform, provider-app, consumer-app, and unauthorized-app stacks", func(t *testing.T) {
			// Act — deploy platform + dev stacks + preview stacks via real OpenBase Pulumi programs.
			env.deployStack(t, "platform", "platform", nil)
			env.deployStack(t, "provider-app", "dev", []string{"OPENBASE_E2E_PROVIDER_REV=dev-a1b2"})
			env.deployStack(t, "provider-app", "preview-pr-99", []string{"OPENBASE_E2E_PROVIDER_REV=pr99-c3d4"})
			env.deployStack(t, "consumer-app", "dev", nil)
			env.deployStack(t, "consumer-app", "preview-pr-42", nil)
			env.deployStack(t, "unauthorized-app", "dev", nil)

			// Wait for Knative ksvc routes and dev pods to be Ready.
			env.waitKsvcReady(t, "provider-app-dev", "provider-api")
			env.waitKsvcReady(t, "provider-app-dev", "ops-internal")
			env.waitKsvcReady(t, "provider-app-preview-pr-99", "provider-api")
			env.waitKsvcReady(t, "consumer-app-dev", "web")
			env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
			env.waitKsvcReady(t, "unauthorized-app-dev", "web")

			// Start local port-forward to Envoy Gateway PublicGateway proxy Service.
			gwPort := env.startGatewayPortForward(t)

			// Assert — capture kubectl snapshots proving auto stack Namespace, LimitRange, ksvc, HTTPRoute, SecurityPolicy, NetworkPolicy, SandboxTemplate.
			t.Run("then kubectl snapshots show auto stack Namespace, LimitRange, ksvc, HTTPRoute, SecurityPolicy, NetworkPolicy, and SandboxTemplate", func(t *testing.T) {
				snap := env.captureKubectlSnapshot(t)
				env.writeArtifact(t, "kubectl-resources.txt", snap)
				require.Contains(t, snap, "provider-app-dev")
				require.Contains(t, snap, "openbase-defaults")
				require.Contains(t, snap, "provider-api")
				require.Contains(t, snap, "ops-internal")
				require.Contains(t, snap, "provider-app-dev-sandboxes")
				env.logEvent(t, "INFO", "k8s.resources.verified", map[string]any{
					"namespaces": "provider-app-dev,consumer-app-dev,consumer-app-preview-pr-42,provider-app-dev-sandboxes",
				})
			})

			t.Run("then Envoy Gateway enforces 302 OIDC / 401 invalid bypass vs 200 valid bypass and RS256 Bearer JWT on internal and preview-* services", func(t *testing.T) {
				// Arrange.
				opsHost := env.stackOutput(t, "provider-app", "dev", "opsInternalHost")
				previewHost := env.stackOutput(t, "consumer-app", "preview-pr-42", "webHost")
				jwtToken := env.mintJWT(t)

				// Act & Assert — ops-internal (VisibilityInternal).
				var trace strings.Builder
				opsUnauth := env.probeGateway(t, gwPort, opsHost, "/", nil)
				trace.WriteString(formatHTTPTrace("ops-internal (unauth)", opsHost, "/", opsUnauth))
				require.Equal(t, http.StatusFound, opsUnauth.StatusCode, "expected 302 OIDC redirect on unauthenticated internal route, got %d: %s", opsUnauth.StatusCode, opsUnauth.Body)
				require.Contains(t, opsUnauth.Location, "oauth2")

				opsWrong := env.probeGateway(t, gwPort, opsHost, "/", map[string]string{"x-openbase-protection-bypass": "wrong-token"})
				trace.WriteString(formatHTTPTrace("ops-internal (wrong bypass)", opsHost, "/", opsWrong))
				require.Equal(t, http.StatusUnauthorized, opsWrong.StatusCode)

				opsBypass := env.probeGateway(t, gwPort, opsHost, "/", map[string]string{"x-openbase-protection-bypass": env.bypassSecret})
				trace.WriteString(formatHTTPTrace("ops-internal (valid bypass)", opsHost, "/", opsBypass))
				require.Equal(t, http.StatusOK, opsBypass.StatusCode, "body=%s", opsBypass.Body)
				require.Contains(t, opsBypass.Body, "internal-ops-v1")

				opsJWT := env.probeGateway(t, gwPort, opsHost, "/", map[string]string{"Authorization": "Bearer " + jwtToken})
				trace.WriteString(formatHTTPTrace("ops-internal (valid RS256 JWT)", opsHost, "/", opsJWT))
				require.Equal(t, http.StatusOK, opsJWT.StatusCode, "body=%s", opsJWT.Body)
				require.Contains(t, opsJWT.Body, "internal-ops-v1")

				opsPublicPath := env.probeGateway(t, gwPort, opsHost, "/healthz", nil)
				trace.WriteString(formatHTTPTrace("ops-internal (PublicPath /healthz unauth)", opsHost, "/healthz", opsPublicPath))
				require.Equal(t, http.StatusOK, opsPublicPath.StatusCode)

				// Act & Assert — consumer-app/preview-pr-42 (VisibilityPublic auto-protected preview-*).
				prevUnauth := env.probeGateway(t, gwPort, previewHost, "/", nil)
				trace.WriteString(formatHTTPTrace("consumer-app/preview-pr-42 (unauth)", previewHost, "/", prevUnauth))
				require.Equal(t, http.StatusFound, prevUnauth.StatusCode)

				prevBypass := env.probeGateway(t, gwPort, previewHost, "/", map[string]string{"x-openbase-protection-bypass": env.bypassSecret})
				trace.WriteString(formatHTTPTrace("consumer-app/preview-pr-42 (valid bypass, wakes minScale=0)", previewHost, "/", prevBypass))
				require.Equal(t, http.StatusOK, prevBypass.StatusCode, "body=%s", prevBypass.Body)
				require.Contains(t, prevBypass.Body, "preview-pr-42")

				env.writeArtifact(t, "edge-auth-traces.txt", trace.String())
				env.logEvent(t, "INFO", "k8s.edge_auth.verified", map[string]any{
					"unauth_status":   opsUnauth.StatusCode,
					"bypass_status":   opsBypass.StatusCode,
					"jwt_status":      opsJWT.StatusCode,
					"preview_blocked": prevUnauth.StatusCode,
				})
			})

			t.Run("then the 5-case cross-project linking matrix passes and preview teardown leaves provider-app/dev healthy", func(t *testing.T) {
				// Arrange.
				consumerDevHost := env.stackOutput(t, "consumer-app", "dev", "webHost")
				consumerPreviewHost := env.stackOutput(t, "consumer-app", "preview-pr-42", "webHost")
				providerPreviewHost := env.stackOutput(t, "provider-app", "preview-pr-99", "providerApiHost")
				unauthDevHost := env.stackOutput(t, "unauthorized-app", "dev", "webHost")
				bypassHdr := map[string]string{"x-openbase-protection-bypass": env.bypassSecret}
				var matrix strings.Builder

				// Case 1: dev -> dev.
				c1 := env.probeGateway(t, gwPort, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "1. consumer-app/dev -> %d %s\n", c1.StatusCode, strings.TrimSpace(c1.Body))
				require.Equal(t, http.StatusOK, c1.StatusCode, "body=%s", c1.Body)
				require.Contains(t, c1.Body, "dev-a1b2")

				// Case 2: preview-pr-42 -> provider/dev (default fallback).
				c2 := env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
				fmt.Fprintf(&matrix, "2. consumer-app/preview-pr-42 (default fallback) -> %d %s\n", c2.StatusCode, strings.TrimSpace(c2.Body))
				require.Equal(t, http.StatusOK, c2.StatusCode, "body=%s", c2.Body)
				require.Contains(t, c2.Body, "dev-a1b2")

				// Case 3: coordinated cross-repo PR override via openbase.WithEnv("preview-pr-99").
				env.deployStack(t, "consumer-app", "preview-pr-42", []string{"OPENBASE_E2E_PROVIDER_ENV=preview-pr-99"})
				env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
				// Wake provider-app/preview-pr-99 (minScale=0) via its Gateway route so its direct pod endpoint is warm.
				wakeResp := env.probeGateway(t, gwPort, providerPreviewHost, "/", bypassHdr)
				require.Equal(t, http.StatusOK, wakeResp.StatusCode, "wake preview-pr-99 failed: %s", wakeResp.Body)
				c3 := env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
				fmt.Fprintf(&matrix, "3. consumer-app/preview-pr-42 (WithEnv=preview-pr-99) -> %d %s\n", c3.StatusCode, strings.TrimSpace(c3.Body))
				require.Equal(t, http.StatusOK, c3.StatusCode, "body=%s", c3.Body)
				require.Contains(t, c3.Body, "pr99-c3d4")

				// Case 4: unauthorized-app/dev blocked by Calico NetworkPolicy.
				c4 := env.probeGateway(t, gwPort, unauthDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "4. unauthorized-app/dev -> %d %s\n", c4.StatusCode, strings.TrimSpace(c4.Body))
				require.Equal(t, http.StatusBadGateway, c4.StatusCode, "expected 502 timeout from NetworkPolicy block, got %d: %s", c4.StatusCode, c4.Body)

				// Case 5: destroy preview stacks and verify dev stays healthy.
				env.destroyStack(t, "consumer-app", "preview-pr-42")
				env.destroyStack(t, "provider-app", "preview-pr-99")
				c5 := env.probeGateway(t, gwPort, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "5. after preview teardown, consumer-app/dev -> %d %s\n", c5.StatusCode, strings.TrimSpace(c5.Body))
				require.Equal(t, http.StatusOK, c5.StatusCode)
				require.Contains(t, c5.Body, "dev-a1b2")

				env.writeArtifact(t, "cross-project-matrix.txt", matrix.String())
				env.logEvent(t, "INFO", "k8s.cross_project.verified", map[string]any{
					"dev_to_dev":           c1.StatusCode,
					"preview_to_dev":       c2.StatusCode,
					"preview_override":     c3.StatusCode,
					"unauthorized_blocked": c4.StatusCode,
					"post_teardown_dev":    c5.StatusCode,
				})
			})

			t.Run("then SandboxPool enforces Sandbox execution, metadata and internal namespace egress blocks, RBAC denial, and ResourceQuota pod cap", func(t *testing.T) {
				// Arrange.
				sbNS := env.stackOutput(t, "provider-app", "dev", "sandboxNamespace")
				sbSA := env.stackOutput(t, "provider-app", "dev", "sandboxServiceAccount")
				var transcript strings.Builder

				// Act 1: create live agents.x-k8s.io/v1beta1 Sandbox and wait for Running pod.
				podName := env.createLiveSandboxAndWait(t, sbNS, sbSA)
				sbList := env.kubectl(t, "get", "sandboxtemplate,sandbox,pods", "-n", sbNS, "-o", "wide")
				transcript.WriteString("$ kubectl get sandboxtemplate,sandbox,pods -n " + sbNS + " -o wide\n" + sbList + "\n")
				require.Contains(t, sbList, "e2e-smoke-01")

				// Act 2: verify egress NetworkPolicy blocks 169.254.169.254 metadata IP.
				metaOut, metaErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://169.254.169.254/computeMetadata/v1/")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- curl -sS --max-time 3 http://169.254.169.254/computeMetadata/v1/\n" + metaOut + "\n")
				require.Error(t, metaErr, "expected 169.254.169.254 to be blocked by NetworkPolicy, got: %s", metaOut)

				// Act 3: verify egress NetworkPolicy blocks internal cluster namespace (provider-app-dev).
				intOut, intErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://provider-api-direct.provider-app-dev.svc.cluster.local/")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- curl -sS --max-time 3 http://provider-api-direct.provider-app-dev.svc.cluster.local/\n" + intOut + "\n")
				require.Error(t, intErr, "expected internal cluster service to be blocked by NetworkPolicy, got: %s", intOut)

				// Act 4: verify least-privilege RBAC denies reading secrets across namespaces.
				canIOut, _ := env.kubectlCombined("auth", "can-i", "list", "secrets", "--all-namespaces", "--as=system:serviceaccount:"+sbNS+":"+sbSA)
				transcript.WriteString("$ kubectl auth can-i list secrets --all-namespaces --as=system:serviceaccount:" + sbNS + ":" + sbSA + "\n" + canIOut + "\n")
				require.Equal(t, "no", strings.TrimSpace(canIOut))

				// Act 5: verify ResourceQuota (pods: 2) rejects creating pods above cap.
				quotaOut := env.verifyResourceQuotaCap(t, sbNS, sbSA)
				transcript.WriteString("$ kubectl apply (over-quota pod) -n " + sbNS + "\n" + quotaOut + "\n")
				require.Contains(t, quotaOut, "exceeded quota")

				// Act 6: delete live Sandbox cleanly.
				env.kubectl(t, "delete", "sandbox", "e2e-smoke-01", "-n", sbNS, "--wait=true")
				env.kubectl(t, "delete", "pod", "quota-fill-2", "-n", sbNS, "--ignore-not-found=true")

				env.writeArtifact(t, "sandbox-isolation.txt", transcript.String())
				env.logEvent(t, "INFO", "k8s.sandbox.verified", map[string]any{
					"namespace":        sbNS,
					"pod":              podName,
					"metadata_blocked": true,
					"internal_blocked": true,
					"rbac_secrets":     "no",
					"quota_enforced":   true,
				})
			})
		})
	})
}

// Private helpers ------------------------------------------------------------

type kindE2EEnv struct {
	clusterName  string
	kubeconfig   string
	workspaceDir string
	backendURL   string
	pulumiHome   string
	outputDir    string
	image        string
	bypassSecret string
	oidcIssuer   string
	jwtIssuer    string
	reusedKind   bool
	keep         bool
	deployed     [][2]string
}

type gatewayResponse struct {
	StatusCode int
	Location   string
	Body       string
}

func setupKindE2EEnv(t *testing.T) *kindE2EEnv {
	t.Helper()
	repoRoot := repositoryRoot(t)
	outDir := filepath.Join(repoRoot, "e2e", "outputs", "components", "TestK8sKind")
	_ = os.RemoveAll(outDir)
	require.NoError(t, os.MkdirAll(outDir, 0o755))

	workspaceDir := testutils.CopyFixtureTo(t, "k8s-kind", filepath.Join(outDir, "workspace"))
	pulumiHome := filepath.Join(outDir, "pulumi-home")
	backendDir := filepath.Join(outDir, "pulumi-backend")
	require.NoError(t, os.MkdirAll(pulumiHome, 0o755))
	require.NoError(t, os.MkdirAll(backendDir, 0o755))

	env := &kindE2EEnv{
		clusterName:  "openbase-e2e-k8s",
		workspaceDir: workspaceDir,
		backendURL:   "file://" + filepath.ToSlash(backendDir),
		pulumiHome:   pulumiHome,
		outputDir:    outDir,
		image:        "kind.local/openbase-k8s-e2e-app:e2e",
		bypassSecret: "openbase-e2e-bypass-secret-99",
		oidcIssuer:   "https://accounts.google.com",
		jwtIssuer:    "http://auth-stub.openbase-e2e-auth.svc.cluster.local",
		keep:         os.Getenv("OPENBASE_E2E_KEEP") == "1",
	}

	if existing := strings.TrimSpace(os.Getenv("OPENBASE_KIND_KUBECONFIG")); existing != "" {
		env.kubeconfig = existing
		env.reusedKind = true
	} else {
		env.kubeconfig = filepath.Join(outDir, "kind.kubeconfig")
		env.createKindCluster(t)
	}
	env.buildAndLoadImage(t)
	env.installClusterAddons(t)
	env.deployAuthStub(t)

	t.Cleanup(func() { env.cleanup(t) })
	return env
}

func (e *kindE2EEnv) createKindCluster(t *testing.T) {
	t.Helper()
	cfgPath := filepath.Join(e.outputDir, "kind-config.yaml")
	cfgYAML := `kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  disableDefaultCNI: true
  podSubnet: 192.168.0.0/16
nodes:
- role: control-plane
`
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfgYAML), 0o644))
	_, _ = e.runRaw("kind", "delete", "cluster", "--name", e.clusterName)
	out, err := e.runRaw("kind", "create", "cluster", "--name", e.clusterName, "--config", cfgPath, "--kubeconfig", e.kubeconfig)
	require.NoError(t, err, "kind create failed:\n%s", out)
}

func (e *kindE2EEnv) buildAndLoadImage(t *testing.T) {
	t.Helper()
	appDir := filepath.Join(e.workspaceDir, "app")
	out, err := e.runRaw("docker", "build", "-t", e.image, appDir)
	require.NoError(t, err, "docker build failed:\n%s", out)
	out, err = e.runRaw("kind", "load", "docker-image", e.image, "--name", e.clusterName)
	require.NoError(t, err, "kind load image failed:\n%s", out)
}

func (e *kindE2EEnv) installClusterAddons(t *testing.T) {
	t.Helper()
	// 1. Calico CNI for real NetworkPolicy enforcement.
	e.kubectl(t, "apply", "-f", "https://raw.githubusercontent.com/projectcalico/calico/v3.29.3/manifests/calico.yaml")
	e.kubectl(t, "rollout", "status", "daemonset/calico-node", "-n", "kube-system", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/coredns", "-n", "kube-system", "--timeout=180s")

	// 2. Envoy Gateway v1.10.1 with Backend extension enabled + GatewayClass eg.
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml")
	e.enableEnvoyBackendAPI(t)
	e.kubectl(t, "rollout", "status", "deployment/envoy-gateway", "-n", "envoy-gateway-system", "--timeout=240s")
	e.applyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
`)

	// 3. Knative Serving v1.24.2 + net-gateway-api v1.24.1 wired to Envoy Gateway local gateway.
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml")
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml")
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml")
	e.configureKnativeGatewayAPI(t)
	e.kubectl(t, "rollout", "status", "deployment/controller", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/activator", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/net-gateway-api-controller", "-n", "knative-serving", "--timeout=240s")

	// 4. kubernetes-sigs/agent-sandbox v1.0.15.
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml")
	e.kubectl(t, "rollout", "status", "deployment/agent-sandbox-controller", "-n", "agent-sandbox-system", "--timeout=240s")
}

func (e *kindE2EEnv) enableEnvoyBackendAPI(t *testing.T) {
	t.Helper()
	patch := `{"data":{"envoy-gateway.yaml":"apiVersion: gateway.envoyproxy.io/v1alpha1\nkind: EnvoyGateway\nextensionApis:\n  enableBackend: true\ngateway:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\nprovider:\n  type: Kubernetes\n"}}`
	e.kubectl(t, "patch", "configmap/envoy-gateway-config", "-n", "envoy-gateway-system", "--type=merge", "-p", patch)
	e.kubectl(t, "rollout", "restart", "deployment/envoy-gateway", "-n", "envoy-gateway-system")
}

func (e *kindE2EEnv) configureKnativeGatewayAPI(t *testing.T) {
	t.Helper()
	e.applyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: knative-local-gateway
  namespace: knative-serving
spec:
  gatewayClassName: eg
  listeners:
  - name: http
    protocol: HTTP
    port: 80
    allowedRoutes:
      namespaces:
        from: All
`)
	// Wait for Envoy Gateway to create the proxy Service for knative-local-gateway.
	svcName := e.waitEnvoyProxyService(t, "knative-serving", "knative-local-gateway")
	e.kubectl(t, "patch", "configmap/config-network", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"ingress-class":"gateway-api.ingress.networking.knative.dev"}}`)
	gwPatch := fmt.Sprintf(`{"data":{"local-gateways":"- class: eg\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n"}}`, svcName)
	e.kubectl(t, "patch", "configmap/config-gateway", "-n", "knative-serving", "--type=merge", "-p", gwPatch)
	e.kubectl(t, "patch", "configmap/config-defaults", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"max-revision-timeout-seconds":"3600","revision-timeout-seconds":"300"}}`)
}

func (e *kindE2EEnv) deployAuthStub(t *testing.T) {
	t.Helper()
	e.applyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata:
  name: openbase-e2e-auth
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: auth-stub
  namespace: openbase-e2e-auth
spec:
  replicas: 1
  selector:
    matchLabels:
      app: auth-stub
  template:
    metadata:
      labels:
        app: auth-stub
    spec:
      containers:
      - name: auth-stub
        image: %s
        imagePullPolicy: Never
        env:
        - name: APP_MODE
          value: auth-stub
        - name: OIDC_ISSUER
          value: %s
        - name: JWT_AUDIENCE
          value: openbase-e2e
        ports:
        - containerPort: 8080
---
apiVersion: v1
kind: Service
metadata:
  name: auth-stub
  namespace: openbase-e2e-auth
spec:
  selector:
    app: auth-stub
  ports:
  - port: 80
    targetPort: 8080
`, e.image, e.jwtIssuer))
	e.kubectl(t, "rollout", "status", "deployment/auth-stub", "-n", "openbase-e2e-auth", "--timeout=120s")
}

func (e *kindE2EEnv) deployStack(t *testing.T, projectDir, stack string, extraEnv []string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", projectDir)
	baseEnv := e.pulumiEnv(extraEnv)
	e.runPulumi(t, dir, baseEnv, "login", e.backendURL)
	_, _ = e.runPulumiCombined(dir, baseEnv, "stack", "init", stack, "--non-interactive")
	e.runPulumi(t, dir, baseEnv, "up", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
	e.deployed = append(e.deployed, [2]string{projectDir, stack})
}

func (e *kindE2EEnv) destroyStack(t *testing.T, projectDir, stack string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", projectDir)
	baseEnv := e.pulumiEnv(nil)
	e.runPulumi(t, dir, baseEnv, "destroy", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
}

func (e *kindE2EEnv) stackOutput(t *testing.T, projectDir, stack, key string) string {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", projectDir)
	out := e.runPulumi(t, dir, e.pulumiEnv(nil), "stack", "output", key, "--stack", stack)
	return strings.TrimSpace(out)
}

func (e *kindE2EEnv) pulumiEnv(extra []string) []string {
	env := []string{
		"PULUMI_HOME=" + e.pulumiHome,
		"PULUMI_BACKEND_URL=" + e.backendURL,
		"PULUMI_CONFIG_PASSPHRASE=",
		"PULUMI_SKIP_UPDATE_CHECK=true",
		"OPENBASE_KIND_KUBECONFIG=" + e.kubeconfig,
		"OPENBASE_E2E_IMAGE=" + e.image,
		"OPENBASE_E2E_BYPASS_SECRET=" + e.bypassSecret,
		"OPENBASE_E2E_OIDC_ISSUER=" + e.oidcIssuer,
		"OPENBASE_E2E_JWT_ISSUER=" + e.jwtIssuer,
	}
	return append(env, extra...)
}

func (e *kindE2EEnv) waitKsvcReady(t *testing.T, ns, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		out, err := e.kubectlCombined("get", "ksvc", name, "-n", ns, "-o", "jsonpath={.status.conditions[?(@.type=='Ready')].status}")
		if err == nil && strings.TrimSpace(out) == "True" {
			return
		}
		time.Sleep(3 * time.Second)
	}
	desc, _ := e.kubectlCombined("describe", "ksvc", name, "-n", ns)
	t.Fatalf("ksvc %s/%s did not become Ready in time:\n%s", ns, name, desc)
}

func (e *kindE2EEnv) waitEnvoyProxyService(t *testing.T, gwNS, gwName string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	selector := fmt.Sprintf("gateway.envoyproxy.io/owning-gateway-namespace=%s,gateway.envoyproxy.io/owning-gateway-name=%s", gwNS, gwName)
	for time.Now().Before(deadline) {
		out, err := e.kubectlCombined("get", "svc", "-n", "envoy-gateway-system", "-l", selector, "-o", "jsonpath={.items[0].metadata.name}")
		if err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out)
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("Envoy proxy Service for Gateway %s/%s not found", gwNS, gwName)
	return ""
}

func (e *kindE2EEnv) startGatewayPortForward(t *testing.T) int {
	t.Helper()
	gwSvc := e.waitEnvoyProxyService(t, "openbase-gateway", "k8s-public")
	e.kubectl(t, "rollout", "status", "deployment/"+gwSvc, "-n", "envoy-gateway-system", "--timeout=120s")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	pfCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(pfCtx, "kubectl", "--kubeconfig", e.kubeconfig, "port-forward",
		"-n", "envoy-gateway-system", "svc/"+gwSvc, fmt.Sprintf("%d:80", localPort))
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), time.Second)
		if dialErr == nil {
			_ = conn.Close()
			return localPort
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("port-forward to envoy-gateway-system/%s failed to listen on %d", gwSvc, localPort)
	return 0
}

func (e *kindE2EEnv) probeGateway(t *testing.T, port int, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	var last gatewayResponse
	for attempt := 0; attempt < 10; attempt++ {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		require.NoError(t, err)
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		last = gatewayResponse{
			StatusCode: resp.StatusCode,
			Location:   resp.Header.Get("Location"),
			Body:       string(body),
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable {
			return last
		}
		time.Sleep(2 * time.Second)
	}
	return last
}

func (e *kindE2EEnv) mintJWT(t *testing.T) string {
	t.Helper()
	pod := strings.TrimSpace(e.kubectl(t, "get", "pod", "-n", "openbase-e2e-auth", "-l", "app=auth-stub", "-o", "jsonpath={.items[0].metadata.name}"))
	raw := e.kubectl(t, "exec", "-n", "openbase-e2e-auth", pod, "--", "curl", "-sf", "http://127.0.0.1:8080/mint-jwt")
	var parsed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
	require.NotEmpty(t, parsed.Token)
	return parsed.Token
}

func (e *kindE2EEnv) createLiveSandboxAndWait(t *testing.T, sbNS, sbSA string) string {
	t.Helper()
	e.applyInlineManifest(t, fmt.Sprintf(`apiVersion: agents.x-k8s.io/v1beta1
kind: Sandbox
metadata:
  name: e2e-smoke-01
  namespace: %s
spec:
  podTemplate:
    metadata:
      labels:
        openbase-sandbox: e2e-smoke-01
    spec:
      serviceAccountName: %s
      automountServiceAccountToken: false
      containers:
      - name: sandbox
        image: %s
        imagePullPolicy: Never
        command: ["/bin/sh", "-c", "sleep 3600"]
`, sbNS, sbSA, e.image))
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		pod, err := e.kubectlCombined("get", "pod", "-n", sbNS, "-l", "openbase-sandbox=e2e-smoke-01", "-o", "jsonpath={.items[0].metadata.name}")
		pod = strings.TrimSpace(pod)
		if err == nil && pod != "" {
			phase, _ := e.kubectlCombined("get", "pod", pod, "-n", sbNS, "-o", "jsonpath={.status.phase}")
			if strings.TrimSpace(phase) == "Running" {
				return pod
			}
		}
		time.Sleep(2 * time.Second)
	}
	out, _ := e.kubectlCombined("get", "sandbox,pods", "-n", sbNS, "-o", "wide")
	t.Fatalf("Sandbox pod in %s did not reach Running:\n%s", sbNS, out)
	return ""
}

func (e *kindE2EEnv) verifyResourceQuotaCap(t *testing.T, sbNS, sbSA string) string {
	t.Helper()
	// MaxSandboxes=2: pod 1 is the live Sandbox; pod 2 fills quota; pod 3 must be rejected by ResourceQuota.
	e.applyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: quota-fill-2
  namespace: %s
spec:
  serviceAccountName: %s
  automountServiceAccountToken: false
  containers:
  - name: sandbox
    image: %s
    imagePullPolicy: Never
    command: ["/bin/sh", "-c", "sleep 3600"]
`, sbNS, sbSA, e.image))
	overPath := filepath.Join(e.outputDir, "over-quota-pod.yaml")
	overYAML := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: over-quota-pod-3
  namespace: %s
spec:
  serviceAccountName: %s
  automountServiceAccountToken: false
  containers:
  - name: sandbox
    image: %s
    imagePullPolicy: Never
    command: ["/bin/sh", "-c", "sleep 3600"]
`, sbNS, sbSA, e.image)
	require.NoError(t, os.WriteFile(overPath, []byte(overYAML), 0o644))
	out, err := e.kubectlCombined("apply", "-f", overPath)
	require.Error(t, err, "expected over-quota pod to be rejected by ResourceQuota, got: %s", out)
	return out
}

func (e *kindE2EEnv) captureKubectlSnapshot(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	cmds := [][]string{
		{"get", "ns", "-l", "app.kubernetes.io/managed-by=openbase", "--show-labels"},
		{"get", "limitrange,ksvc,httproute,securitypolicy,networkpolicy", "-n", "provider-app-dev"},
		{"get", "limitrange,ksvc,httproute,securitypolicy", "-n", "consumer-app-preview-pr-42"},
		{"get", "resourcequota,networkpolicy,sandboxtemplate", "-n", "provider-app-dev-sandboxes"},
	}
	for _, args := range cmds {
		b.WriteString("$ kubectl " + strings.Join(args, " ") + "\n")
		b.WriteString(e.kubectl(t, args...))
		b.WriteString("\n")
	}
	return b.String()
}

func (e *kindE2EEnv) applyInlineManifest(t *testing.T, manifest string) {
	t.Helper()
	tmp := filepath.Join(e.outputDir, fmt.Sprintf("manifest-%d.yaml", time.Now().UnixNano()))
	require.NoError(t, os.WriteFile(tmp, []byte(manifest), 0o644))
	e.kubectl(t, "apply", "-f", tmp)
}

func (e *kindE2EEnv) kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.kubectlCombined(args...)
	require.NoError(t, err, "kubectl %v failed:\n%s", args, out)
	return out
}

func (e *kindE2EEnv) kubectlCombined(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	full := append([]string{"--kubeconfig", e.kubeconfig}, args...)
	return goutils.RunCommandCombined(ctx, e.outputDir, nil, "kubectl", full...)
}

func (e *kindE2EEnv) runPulumi(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	out, err := e.runPulumiCombined(dir, extraEnv, args...)
	require.NoError(t, err, "pulumi %v in %s failed:\n%s", args, dir, out)
	return out
}

func (e *kindE2EEnv) runPulumiCombined(dir string, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return goutils.RunCommandCombined(ctx, dir, testutils.CommandEnvOverrides("", dir, extraEnv), "pulumi", args...)
}

func (e *kindE2EEnv) runRaw(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return goutils.RunCommandCombined(ctx, e.outputDir, nil, name, args...)
}

func (e *kindE2EEnv) writeArtifact(t *testing.T, filename, content string) {
	t.Helper()
	redacted := strings.ReplaceAll(content, e.bypassSecret, "<REDACTED_BYPASS_SECRET>")
	require.NoError(t, os.WriteFile(filepath.Join(e.outputDir, filename), []byte(redacted), 0o644))
}

func (e *kindE2EEnv) logEvent(t *testing.T, level, message string, fields map[string]any) {
	t.Helper()
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      level,
		"logger":     "openbase.e2e.k8s",
		"message":    message,
	}
	for k, v := range fields {
		rec[k] = v
	}
	raw, err := json.Marshal(rec)
	require.NoError(t, err)
	line := string(raw) + "\n"
	appendFile(t, filepath.Join(e.outputDir, "events.log"), line)
	appendFile(t, filepath.Join(e.outputDir, "events.pretty.log"), testutils.FormatPrettyLogChunk(line))
}

func (e *kindE2EEnv) cleanup(t *testing.T) {
	if e.keep {
		return
	}
	if !e.reusedKind {
		_, _ = e.runRaw("kind", "delete", "cluster", "--name", e.clusterName)
	}
}

func formatHTTPTrace(label, host, path string, resp gatewayResponse) string {
	var b strings.Builder
	fmt.Fprintf(&b, "=== %s ===\n", label)
	fmt.Fprintf(&b, "GET http://%s%s -> HTTP %d\n", host, path, resp.StatusCode)
	if resp.Location != "" {
		fmt.Fprintf(&b, "Location: %s\n", resp.Location)
	}
	if strings.TrimSpace(resp.Body) != "" {
		b.WriteString(strings.TrimSpace(resp.Body) + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(content)
	require.NoError(t, err)
}
