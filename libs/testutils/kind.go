package testutils

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/auto"
	"github.com/pulumi/pulumi/sdk/v3/go/common/tokens"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils"
)

// Public API -----------------------------------------------------------------

const (
	// KindClusterName is the default local kind cluster name used by integration tests.
	KindClusterName = "openbase-k8s-int"
	// KindAppImage is the local test container image loaded into kind (HTTP/1.1, h2c, RS256 JWKS stub, sandbox sleep).
	KindAppImage = "kind.local/openbase-k8s-int-app:e2e"
	// KindBypassSecret is the fixed bypass header secret used in local kind integration tests.
	KindBypassSecret = "openbase-int-bypass-secret-99"
	// KindOIDCIssuer is the HTTPS OIDC issuer identifier used by Envoy Gateway SecurityPolicy in kind tests.
	KindOIDCIssuer = "https://auth-stub.openbase-int-auth.svc.cluster.local"
	// KindOIDCAuthEndpoint is the in-cluster authorization endpoint hosted by auth-stub for kind OIDC round-trip tests.
	KindOIDCAuthEndpoint = "http://auth-stub.openbase-int-auth.svc.cluster.local/authorize"
	// KindOIDCTokenEndpoint is the in-cluster token exchange endpoint hosted by auth-stub for kind OIDC round-trip tests.
	KindOIDCTokenEndpoint = "http://auth-stub.openbase-int-auth.svc.cluster.local/token"
	// KindOIDCRedirect is the fixed OAuth2 callback URL verified in kind OIDC redirect and round-trip tests.
	KindOIDCRedirect = "https://auth.localtest.me/oauth2/callback"
	// KindCookieDomain is the shared parent cookie domain verified in kind OIDC SecurityPolicy tests.
	KindCookieDomain = "localtest.me"
	// KindJWTIssuer is the in-cluster RS256 JWKS issuer URL hosted by the test auth-stub Deployment.
	KindJWTIssuer = "http://auth-stub.openbase-int-auth.svc.cluster.local"
)

// GatewayResponse captures an HTTP/1.1 or HTTP/2 cleartext response from the local Envoy Gateway proxy.
type GatewayResponse struct {
	// StatusCode is the returned HTTP status code.
	StatusCode int
	// Location is the HTTP Location response header (for OIDC 302 redirects).
	Location string
	// Body is the raw response body string.
	Body string
	// Proto is the negotiated HTTP protocol string (such as "HTTP/1.1" or "HTTP/2.0").
	Proto string
	// Cookies captures all Set-Cookie headers returned by Envoy Gateway or the upstream workload.
	Cookies []*http.Cookie
}

// KindHarness manages one shared disposable local kind cluster, inline Pulumi Automation API stacks, and Gateway probes.
type KindHarness struct {
	// KubeYAML holds the raw kubeconfig YAML for passing into k8s.ClusterArgs.Kubeconfig.
	KubeYAML string

	clusterName string
	kubeconfig  string
	backendURL  string
	pulumiHome  string
	workRoot    string
	tempRoot    string
	outputDir   string
	reused      bool
	keep        bool
	gwPort      int
	gwCancel    context.CancelFunc
	gwCmd       *exec.Cmd
	platformMu  sync.Mutex
	platformUp  bool
}

// RequireKind skips the test when "kind" is in OPENBASE_SKIP_LABELS, otherwise lazily boots and returns the shared KindHarness.
func RequireKind(t *testing.T) *KindHarness {
	t.Helper()
	SkipIfLabeled(t, "kind")

	sharedKindMu.Lock()
	defer sharedKindMu.Unlock()
	if sharedKind != nil {
		return sharedKind
	}
	sharedKind = bootKindHarness(t)
	return sharedKind
}

// TeardownSharedKind deletes the shared kind cluster and ephemeral workspace (call from TestMain after m.Run).
func TeardownSharedKind() {
	sharedKindMu.Lock()
	h := sharedKind
	sharedKind = nil
	sharedKindMu.Unlock()
	if h != nil {
		h.teardown()
	}
}

// OutputStr extracts a string stack output from a Pulumi Automation API OutputMap.
func OutputStr(outs auto.OutputMap, key string) string {
	if v, ok := outs[key]; ok {
		if s, ok := v.Value.(string); ok {
			return s
		}
	}
	return ""
}

// EnsurePlatform runs deploy once per shared KindHarness and starts a local port-forward to Envoy Gateway.
func (h *KindHarness) EnsurePlatform(t *testing.T, deploy func()) {
	t.Helper()
	h.platformMu.Lock()
	defer h.platformMu.Unlock()
	if h.platformUp {
		return
	}
	deploy()
	h.platformUp = true
	h.startGatewayPortForward(t)
}

// UpStack runs pulumi up for an inline Go Pulumi program on the local file backend.
func (h *KindHarness) UpStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) auto.UpResult {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	res, err := s.Up(ctx)
	require.NoError(t, err, "pulumi up %s/%s failed\nstdout:\n%s\nstderr:\n%s", projectName, stackName, res.StdOut, res.StdErr)
	return res
}

// PreviewStackFail runs pulumi preview for an inline Go program and asserts that preview fails, returning combined output.
func (h *KindHarness) PreviewStackFail(t *testing.T, projectName, stackName string, program pulumi.RunFunc) string {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := s.Preview(ctx)
	require.Error(t, err, "expected preview %s/%s to fail", projectName, stackName)
	return err.Error() + "\n" + res.StdOut + "\n" + res.StdErr
}

// DestroyStack runs pulumi destroy for an inline Go Pulumi stack.
func (h *KindHarness) DestroyStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	res, err := s.Destroy(ctx)
	require.NoError(t, err, "pulumi destroy %s/%s failed\nstdout:\n%s\nstderr:\n%s", projectName, stackName, res.StdOut, res.StdErr)
}

// WaitKsvcReady polls until a Knative Service reaches observedGeneration == generation, latestCreated == latestReady, and Ready=True.
func (h *KindHarness) WaitKsvcReady(t *testing.T, ns, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	const jsonPath = "jsonpath={.metadata.generation}|{.status.observedGeneration}|{.status.latestCreatedRevisionName}|{.status.latestReadyRevisionName}|{.status.traffic[0].revisionName}|{.status.conditions[?(@.type=='Ready')].status}"
	for time.Now().Before(deadline) {
		out, err := h.KubectlCombined("get", "ksvc", name, "-n", ns, "-o", jsonPath)
		if err == nil && ksvcReadyMatches(out) {
			return
		}
		time.Sleep(1 * time.Second)
	}
	desc, _ := h.KubectlCombined("describe", "ksvc", name, "-n", ns)
	t.Fatalf("ksvc %s/%s did not become Ready:\n%s", ns, name, desc)
}

// WaitDeploymentReady waits for a Kubernetes Deployment rollout to complete.
func (h *KindHarness) WaitDeploymentReady(t *testing.T, ns, name string) {
	t.Helper()
	h.Kubectl(t, "rollout", "status", "deployment/"+name, "-n", ns, "--timeout=120s")
}

// ProbeGateway sends an HTTP/1.1 GET request through the port-forwarded Envoy Gateway with the given Host header.
func (h *KindHarness) ProbeGateway(t *testing.T, host, path string, headers map[string]string) GatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return h.doGatewayProbe(t, client, host, path, headers, nil)
}

// ProbeGatewayOnce sends a single HTTP/1.1 GET request with optional cookies through Envoy Gateway without retrying 404s.
func (h *KindHarness) ProbeGatewayOnce(t *testing.T, host, path string, headers map[string]string, cookies []*http.Cookie) GatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, ok := h.singleGatewayAttempt(t, client, host, path, headers, cookies)
	require.True(t, ok, "gateway request failed for host=%s path=%s", host, path)
	return resp
}

// ProbeGatewayH2C sends an unencrypted HTTP/2 (h2c) GET request through the port-forwarded Envoy Gateway.
func (h *KindHarness) ProbeGatewayH2C(t *testing.T, host, path string, headers map[string]string) GatewayResponse {
	t.Helper()
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{
			Protocols:       &protos,
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // Local kind loopback h2c transport.
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return h.doGatewayProbe(t, client, host, path, headers, nil)
}

// AuthStubAuthorize invokes the in-cluster mock IdP /authorize endpoint and returns the 302 Location callback URL.
func (h *KindHarness) AuthStubAuthorize(t *testing.T, authorizeURL string) string {
	t.Helper()
	pod := strings.TrimSpace(h.Kubectl(t, "get", "pod", "-n", "openbase-int-auth", "-l", "app=auth-stub", "-o", "jsonpath={.items[0].metadata.name}"))
	raw := h.Kubectl(t, "exec", "-n", "openbase-int-auth", pod, "--", "curl", "-sS", "-D", "-", "-o", "/dev/null", authorizeURL)
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) > len("location:") && strings.EqualFold(trimmed[:len("location:")], "location:") {
			return strings.TrimSpace(trimmed[len("location:"):])
		}
	}
	t.Fatalf("auth-stub /authorize did not return a Location header for %s:\n%s", authorizeURL, raw)
	return ""
}

// MintJWT requests a freshly signed RS256 Bearer JWT from the in-cluster test auth-stub Deployment.
func (h *KindHarness) MintJWT(t *testing.T) string {
	t.Helper()
	pod := strings.TrimSpace(h.Kubectl(t, "get", "pod", "-n", "openbase-int-auth", "-l", "app=auth-stub", "-o", "jsonpath={.items[0].metadata.name}"))
	raw := h.Kubectl(t, "exec", "-n", "openbase-int-auth", pod, "--", "curl", "-sf", "http://127.0.0.1:8080/mint-jwt")
	var parsed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
	require.NotEmpty(t, parsed.Token)
	return parsed.Token
}

// ApplyInlineManifest writes a temporary YAML manifest inside the harness scratch directory and applies it via kubectl.
func (h *KindHarness) ApplyInlineManifest(t *testing.T, manifest string) {
	t.Helper()
	tmp := filepath.Join(h.tempRoot, fmt.Sprintf("manifest-%d.yaml", time.Now().UnixNano()))
	require.NoError(t, os.WriteFile(tmp, []byte(manifest), 0o644))
	h.Kubectl(t, "apply", "-f", tmp)
}

// WriteTempManifest writes a temporary YAML file in the harness scratch directory and returns its path.
func (h *KindHarness) WriteTempManifest(t *testing.T, filename, content string) string {
	t.Helper()
	p := filepath.Join(h.tempRoot, filename)
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
	return p
}

// Kubectl runs kubectl against the kind cluster kubeconfig and fails the test on error.
func (h *KindHarness) Kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := h.KubectlCombined(args...)
	require.NoError(t, err, "kubectl %v failed:\n%s", args, out)
	return out
}

// KubectlCombined runs kubectl against the kind cluster kubeconfig and returns combined stdout/stderr and any error.
func (h *KindHarness) KubectlCombined(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	full := append([]string{"--kubeconfig", h.kubeconfig}, args...)
	return goutils.RunCommandCombined(ctx, h.outputDir, nil, "kubectl", full...)
}

// WriteArtifact writes a redacted human-verifiable artifact file under e2e/outputs/components/TestK8sIntegration/.
func (h *KindHarness) WriteArtifact(t *testing.T, filename, content string) {
	t.Helper()
	redacted := strings.ReplaceAll(content, KindBypassSecret, "<REDACTED_BYPASS_SECRET>")
	require.NoError(t, os.WriteFile(filepath.Join(h.outputDir, filename), []byte(redacted), 0o644))
}

// LogEvent appends a paired JSONL (.log) and emoji-formatted pretty (.pretty.log) event under the artifact directory.
func (h *KindHarness) LogEvent(t *testing.T, level, message string, fields map[string]any) {
	t.Helper()
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      level,
		"logger":     "openbase.k8s.integration",
		"message":    message,
	}
	for k, v := range fields {
		rec[k] = v
	}
	raw, err := json.Marshal(rec)
	require.NoError(t, err)
	line := string(raw) + "\n"
	appendKindFile(t, filepath.Join(h.outputDir, "events.log"), line)
	appendKindFile(t, filepath.Join(h.outputDir, "events.pretty.log"), FormatPrettyLogChunk(line))
}

// Private helpers ------------------------------------------------------------

var (
	sharedKindMu sync.Mutex
	sharedKind   *KindHarness
)

func bootKindHarness(t *testing.T) *KindHarness {
	t.Helper()
	repoRoot := RepoRoot(t)
	outDir := filepath.Join(repoRoot, "e2e", "outputs", "components", "TestK8sIntegration")
	_ = os.RemoveAll(outDir)
	require.NoError(t, os.MkdirAll(outDir, 0o755))

	tempRoot, err := os.MkdirTemp("", "openbase-k8s-int-*")
	require.NoError(t, err)
	workRoot := filepath.Join(tempRoot, "work")
	pulumiHome := filepath.Join(tempRoot, "pulumi-home")
	backendDir := filepath.Join(tempRoot, "pulumi-backend")
	require.NoError(t, os.MkdirAll(workRoot, 0o755))
	require.NoError(t, os.MkdirAll(pulumiHome, 0o755))
	require.NoError(t, os.MkdirAll(backendDir, 0o755))

	h := &KindHarness{
		clusterName: KindClusterName,
		backendURL:  "file://" + filepath.ToSlash(backendDir),
		pulumiHome:  pulumiHome,
		workRoot:    workRoot,
		tempRoot:    tempRoot,
		outputDir:   outDir,
		keep:        os.Getenv("OPENBASE_KIND_KEEP") == "1",
	}
	h.ensureCluster(t)
	h.buildAndLoadImage(t)
	h.installAddons(t)
	h.deployAuthStub(t)
	h.loginPulumiBackend(t)

	kcBytes, err := os.ReadFile(h.kubeconfig)
	require.NoError(t, err)
	h.KubeYAML = string(kcBytes)
	return h
}

func (h *KindHarness) ensureCluster(t *testing.T) {
	t.Helper()
	if existing := strings.TrimSpace(os.Getenv("OPENBASE_KIND_KUBECONFIG")); existing != "" {
		h.kubeconfig = existing
		h.reused = true
		return
	}
	h.kubeconfig = filepath.Join(h.tempRoot, "kind.kubeconfig")
	if os.Getenv("OPENBASE_KIND_REUSE") == "1" && h.tryReuseCluster(t) {
		return
	}
	cfgPath := h.WriteTempManifest(t, "kind-config.yaml", `kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  disableDefaultCNI: true
  podSubnet: 192.168.0.0/16
nodes:
- role: control-plane
`)
	_, _ = h.runRaw("kind", "delete", "cluster", "--name", h.clusterName)
	out, err := h.runRaw("kind", "create", "cluster", "--name", h.clusterName, "--config", cfgPath, "--kubeconfig", h.kubeconfig)
	require.NoError(t, err, "kind create failed:\n%s", out)
}

func (h *KindHarness) tryReuseCluster(t *testing.T) bool {
	t.Helper()
	out, err := h.runRaw("kind", "get", "clusters")
	if err != nil || !strings.Contains(out, h.clusterName) {
		return false
	}
	kc, kcErr := h.runRaw("kind", "get", "kubeconfig", "--name", h.clusterName)
	require.NoError(t, kcErr)
	require.NoError(t, os.WriteFile(h.kubeconfig, []byte(kc), 0o600))
	h.reused = true
	_, _ = h.KubectlCombined("delete", "ns", "-l", "app.kubernetes.io/managed-by=openbase", "--ignore-not-found=true", "--wait=true")
	return true
}

func (h *KindHarness) buildAndLoadImage(t *testing.T) {
	t.Helper()
	imgDir := filepath.Join(h.workRoot, "app-image")
	require.NoError(t, os.MkdirAll(imgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(imgDir, "main.go"), []byte(kindTestAppSource), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(imgDir, "Dockerfile"), []byte(kindTestAppDockerfile), 0o644))

	out, err := h.runRaw("docker", "build", "-t", KindAppImage, imgDir)
	require.NoError(t, err, "docker build failed:\n%s", out)
	out, err = h.runRaw("kind", "load", "docker-image", KindAppImage, "--name", h.clusterName)
	require.NoError(t, err, "kind load image failed:\n%s", out)
}

func (h *KindHarness) installAddons(t *testing.T) {
	t.Helper()
	h.installCalico(t)
	h.installEnvoyGateway(t)
	h.installKnativeServing(t)
	h.installAgentSandbox(t)
}

func (h *KindHarness) installCalico(t *testing.T) {
	t.Helper()
	h.Kubectl(t, "apply", "-f", "https://raw.githubusercontent.com/projectcalico/calico/v3.29.3/manifests/calico.yaml")
	h.Kubectl(t, "rollout", "status", "daemonset/calico-node", "-n", "kube-system", "--timeout=360s")
	h.Kubectl(t, "rollout", "status", "deployment/coredns", "-n", "kube-system", "--timeout=180s")
}

func (h *KindHarness) installEnvoyGateway(t *testing.T) {
	t.Helper()
	h.Kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml")
	patch := `{"data":{"envoy-gateway.yaml":"apiVersion: gateway.envoyproxy.io/v1alpha1\nkind: EnvoyGateway\nextensionApis:\n  enableBackend: true\ngateway:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\nprovider:\n  type: Kubernetes\n"}}`
	h.Kubectl(t, "patch", "configmap/envoy-gateway-config", "-n", "envoy-gateway-system", "--type=merge", "-p", patch)
	h.Kubectl(t, "rollout", "restart", "deployment/envoy-gateway", "-n", "envoy-gateway-system")
	h.Kubectl(t, "rollout", "status", "deployment/envoy-gateway", "-n", "envoy-gateway-system", "--timeout=240s")
	h.ApplyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
`)
}

func (h *KindHarness) installKnativeServing(t *testing.T) {
	t.Helper()
	h.Kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml")
	h.Kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml")
	h.Kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml")
	h.ApplyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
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
---
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: BackendTrafficPolicy
metadata:
  name: knative-local-gateway-timeouts
  namespace: knative-serving
spec:
  targetRefs:
  - group: gateway.networking.k8s.io
    kind: Gateway
    name: knative-local-gateway
  timeout:
    http:
      requestTimeout: "0s"
      maxStreamDuration: "0s"
      streamIdleTimeout: "3600s"
`)
	localGwSvc := h.waitEnvoyProxyService(t, "knative-serving", "knative-local-gateway")
	h.Kubectl(t, "rollout", "status", "deployment/webhook", "-n", "knative-serving", "--timeout=240s")
	h.kubectlRetry(t, 90*time.Second, "patch", "configmap/config-network", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"ingress-class":"gateway-api.ingress.networking.knative.dev"}}`)
	gwPatch := fmt.Sprintf(`{"data":{"local-gateways":"- class: eg\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n"}}`, localGwSvc)
	h.kubectlRetry(t, 90*time.Second, "patch", "configmap/config-gateway", "-n", "knative-serving", "--type=merge", "-p", gwPatch)
	h.kubectlRetry(t, 90*time.Second, "patch", "configmap/config-defaults", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"max-revision-timeout-seconds":"3600","revision-timeout-seconds":"300"}}`)
	h.Kubectl(t, "rollout", "status", "deployment/controller", "-n", "knative-serving", "--timeout=240s")
	h.Kubectl(t, "rollout", "status", "deployment/activator", "-n", "knative-serving", "--timeout=240s")
	h.Kubectl(t, "rollout", "status", "deployment/net-gateway-api-controller", "-n", "knative-serving", "--timeout=240s")
}

func (h *KindHarness) installAgentSandbox(t *testing.T) {
	t.Helper()
	h.Kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml")
	h.Kubectl(t, "rollout", "status", "deployment/agent-sandbox-controller", "-n", "agent-sandbox-system", "--timeout=240s")
}

func (h *KindHarness) deployAuthStub(t *testing.T) {
	t.Helper()
	h.ApplyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata:
  name: openbase-int-auth
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: auth-stub
  namespace: openbase-int-auth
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
        - name: OIDC_ID_TOKEN_ISSUER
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
  namespace: openbase-int-auth
spec:
  selector:
    app: auth-stub
  ports:
  - port: 80
    targetPort: 8080
`, KindAppImage, KindJWTIssuer, KindOIDCIssuer))
	h.Kubectl(t, "rollout", "status", "deployment/auth-stub", "-n", "openbase-int-auth", "--timeout=120s")
}

func (h *KindHarness) loginPulumiBackend(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := goutils.RunCommandCombined(ctx, h.workRoot, h.pulumiEnvMap(), "pulumi", "login", h.backendURL)
	require.NoError(t, err, "pulumi login failed:\n%s", out)
}

func (h *KindHarness) pulumiEnvMap() map[string]string {
	return map[string]string{
		"GOWORK":                   "off",
		"PULUMI_HOME":              h.pulumiHome,
		"PULUMI_BACKEND_URL":       h.backendURL,
		"PULUMI_CONFIG_PASSPHRASE": "",
		"PULUMI_SKIP_UPDATE_CHECK": "true",
	}
}

func (h *KindHarness) inlineStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) auto.Stack {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dir := filepath.Join(h.workRoot, "stacks", projectName)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	s, err := auto.UpsertStackInlineSource(ctx, stackName, projectName, program,
		auto.WorkDir(dir),
		auto.Project(workspace.Project{
			Name:    tokens.PackageName(projectName),
			Runtime: workspace.NewProjectRuntimeInfo("go", nil),
		}),
		auto.EnvVars(h.pulumiEnvMap()),
	)
	require.NoError(t, err, "upsert inline stack %s/%s failed", projectName, stackName)
	return s
}

func (h *KindHarness) startGatewayPortForward(t *testing.T) {
	t.Helper()
	if h.gwPort != 0 {
		return
	}
	gwSvc := h.waitEnvoyProxyService(t, "openbase-gateway", "k8s-public")
	h.Kubectl(t, "rollout", "status", "deployment/"+gwSvc, "-n", "envoy-gateway-system", "--timeout=120s")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	localPort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	pfCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(pfCtx, "kubectl", "--kubeconfig", h.kubeconfig, "port-forward",
		"-n", "envoy-gateway-system", "svc/"+gwSvc, fmt.Sprintf("%d:80", localPort))
	require.NoError(t, cmd.Start())
	h.gwCancel = cancel
	h.gwCmd = cmd

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", localPort), time.Second)
		if dialErr == nil {
			_ = conn.Close()
			h.gwPort = localPort
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("port-forward to envoy-gateway-system/%s failed to listen on %d", gwSvc, localPort)
}

func (h *KindHarness) waitEnvoyProxyService(t *testing.T, gwNS, gwName string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	selector := fmt.Sprintf("gateway.envoyproxy.io/owning-gateway-namespace=%s,gateway.envoyproxy.io/owning-gateway-name=%s", gwNS, gwName)
	for time.Now().Before(deadline) {
		out, err := h.KubectlCombined("get", "svc", "-n", "envoy-gateway-system", "-l", selector, "-o", "jsonpath={.items[0].metadata.name}")
		if err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out)
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("Envoy proxy Service for Gateway %s/%s not found", gwNS, gwName)
	return ""
}

func ksvcReadyMatches(raw string) bool {
	parts := strings.Split(strings.TrimSpace(raw), "|")
	return len(parts) == 6 &&
		parts[0] != "" && parts[0] == parts[1] &&
		parts[2] != "" && parts[2] == parts[3] &&
		parts[3] == parts[4] &&
		parts[5] == "True"
}

func (h *KindHarness) doGatewayProbe(t *testing.T, client *http.Client, host, path string, headers map[string]string, cookies []*http.Cookie) GatewayResponse {
	t.Helper()
	var last GatewayResponse
	for attempt := 0; attempt < 30; attempt++ {
		resp, ok := h.singleGatewayAttempt(t, client, host, path, headers, cookies)
		if !ok {
			time.Sleep(time.Second)
			continue
		}
		last = resp
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable {
			return last
		}
		time.Sleep(2 * time.Second)
	}
	return last
}

func (h *KindHarness) singleGatewayAttempt(
	t *testing.T,
	client *http.Client,
	host, path string,
	headers map[string]string,
	cookies []*http.Cookie,
) (GatewayResponse, bool) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", h.gwPort, path), nil)
	require.NoError(t, err)
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		return GatewayResponse{}, false
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return GatewayResponse{
		StatusCode: resp.StatusCode,
		Location:   resp.Header.Get("Location"),
		Body:       string(body),
		Proto:      resp.Proto,
		Cookies:    resp.Cookies(),
	}, true
}

func (h *KindHarness) kubectlRetry(t *testing.T, timeout time.Duration, args ...string) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var out string
	var err error
	for {
		out, err = h.KubectlCombined(args...)
		if err == nil {
			return out
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	require.NoError(t, err, "kubectl %v failed after %s:\n%s", args, timeout, out)
	return ""
}

func (h *KindHarness) runRaw(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return goutils.RunCommandCombined(ctx, h.outputDir, nil, name, args...)
}

func (h *KindHarness) teardown() {
	if h.gwCancel != nil {
		h.gwCancel()
	}
	if h.gwCmd != nil {
		_ = h.gwCmd.Wait()
	}
	if h.keep || h.reused {
		return
	}
	_, _ = h.runRaw("kind", "delete", "cluster", "--name", h.clusterName)
	if h.tempRoot != "" {
		_ = os.RemoveAll(h.tempRoot)
	}
}

func appendKindFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(content)
	require.NoError(t, err)
}

const kindTestAppDockerfile = `FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY main.go .
RUN CGO_ENABLED=0 go build -o /out/e2e-app main.go

FROM alpine:3.21
RUN apk add --no-cache curl
COPY --from=builder /out/e2e-app /usr/local/bin/e2e-app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/e2e-app"]
`

const kindTestAppSource = `package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

func main() {
	mode := envOr("APP_MODE", "provider")
	if mode == "sandbox" {
		select {}
	}
	port := envOr("PORT", "8080")
	mux := http.NewServeMux()
	if os.Getenv("DISABLE_HEALTH_ENDPOINTS") == "1" {
		mux.HandleFunc("/healthz", http.NotFound)
		mux.HandleFunc("/readyz", http.NotFound)
	} else {
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "mode": mode, "proto": r.Proto})
		})
		mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "mode": mode, "proto": r.Proto})
		})
	}
	switch mode {
	case "auth-stub":
		registerAuthStubRoutes(mux)
	case "consumer":
		registerConsumerRoutes(mux)
	default:
		registerProviderRoutes(mux)
	}
	var protos http.Protocols
	protos.SetHTTP1(true)
	protos.SetUnencryptedHTTP2(true)
	srv := &http.Server{Addr: ":" + port, Handler: mux, Protocols: &protos}
	log.Printf("listening on :%s (mode=%s, http1+h2c)", port, mode)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

func registerProviderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.URL.Query().Get("ms"))
		if ms < 0 {
			ms = 0
		}
		if ms > 25000 {
			ms = 25000
		}
		time.Sleep(time.Duration(ms) * time.Millisecond)
		writeJSON(w, http.StatusOK, map[string]any{
			"upstream": envOr("APP_SERVICE", "provider-api"),
			"sleptMs":  ms,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"upstream": envOr("APP_SERVICE", "provider-api"),
			"env":      envOr("APP_ENV", "dev"),
			"rev":      envOr("APP_REV", "dev-v1"),
			"proto":    r.Proto,
		})
	})
}

func registerConsumerRoutes(mux *http.ServeMux) {
	client := &http.Client{Timeout: 3 * time.Second}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"service":     envOr("APP_SERVICE", "web"),
			"env":         envOr("APP_ENV", "dev"),
			"proto":       r.Proto,
			"upstreamUrl": os.Getenv("PROVIDER_API_URL"),
			"privateUrl":  os.Getenv("PRIVATE_API_URL"),
			"sandboxNs":   os.Getenv("SANDBOX_NAMESPACE"),
			"sandboxTmpl": os.Getenv("SANDBOX_TEMPLATE_NAME"),
		})
	})
	mux.HandleFunc("/call-upstream", func(w http.ResponseWriter, _ *http.Request) {
		proxyTarget(w, client, os.Getenv("PROVIDER_API_URL"))
	})
	mux.HandleFunc("/call-private", func(w http.ResponseWriter, _ *http.Request) {
		proxyTarget(w, client, os.Getenv("PRIVATE_API_URL"))
	})
}

func proxyTarget(w http.ResponseWriter, client *http.Client, raw string) {
	target := strings.TrimRight(raw, "/")
	if target == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "target URL not set"})
		return
	}
	resp, err := client.Get(target + "/")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error(), "target": target})
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(body)
}

type authCodeRecord struct {
	clientID      string
	redirectURI   string
	nonce         string
	codeChallenge string
}

func registerAuthStubRoutes(mux *http.ServeMux) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	issuer := strings.TrimRight(envOr("OIDC_ISSUER", "http://auth-stub.openbase-int-auth.svc.cluster.local"), "/")
	idTokenIssuer := strings.TrimRight(envOr("OIDC_ID_TOKEN_ISSUER", issuer), "/")
	kid := "openbase-e2e-key-1"
	var codeMu sync.Mutex
	codes := map[string]authCodeRecord{}

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                 idTokenIssuer,
			"authorization_endpoint": issuer + "/authorize",
			"token_endpoint":         issuer + "/token",
			"jwks_uri":               issuer + "/.well-known/jwks.json",
		})
	})
	mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": kid,
					"n":   base64.RawURLEncoding.EncodeToString(priv.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(priv.E)).Bytes()),
				},
			},
		})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
		if redirectURI == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing redirect_uri"})
			return
		}
		buf := make([]byte, 16)
		_, _ = rand.Read(buf)
		code := hex.EncodeToString(buf)
		codeMu.Lock()
		codes[code] = authCodeRecord{
			clientID:      q.Get("client_id"),
			redirectURI:   redirectURI,
			nonce:         q.Get("nonce"),
			codeChallenge: q.Get("code_challenge"),
		}
		codeMu.Unlock()
		dest, err := url.Parse(redirectURI)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		dq := dest.Query()
		dq.Set("code", code)
		if st := q.Get("state"); st != "" {
			dq.Set("state", st)
		}
		dest.RawQuery = dq.Encode()
		http.Redirect(w, r, dest.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		code := strings.TrimSpace(r.FormValue("code"))
		codeMu.Lock()
		rec, ok := codes[code]
		delete(codes, code)
		codeMu.Unlock()
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
			return
		}
		if rec.codeChallenge != "" {
			verifier := r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != rec.codeChallenge {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_pkce_verifier"})
				return
			}
		}
		aud := rec.clientID
		if cid, _, hasBasic := r.BasicAuth(); hasBasic && cid != "" {
			aud = cid
		} else if fc := r.FormValue("client_id"); fc != "" {
			aud = fc
		}
		idTok, err := signRS256JWT(priv, kid, idTokenIssuer, aud, rec.nonce)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		accessTok, err := signRS256JWT(priv, kid, idTokenIssuer, aud, "")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": accessTok,
			"id_token":     idTok,
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	})
	mux.HandleFunc("/mint-jwt", func(w http.ResponseWriter, _ *http.Request) {
		tok, err := signRS256JWT(priv, kid, issuer, envOr("JWT_AUDIENCE", "openbase-e2e"), "")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"token": tok})
	})
}

func signRS256JWT(priv *rsa.PrivateKey, kid, issuer, aud, nonce string) (string, error) {
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	now := time.Now().Unix()
	claims := map[string]any{
		"iss": issuer,
		"sub": "openbase-ci-bot",
		"aud": aud,
		"iat": now,
		"exp": now + 3600,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	payJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s.%s", signingInput, base64.RawURLEncoding.EncodeToString(sig)), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
`
