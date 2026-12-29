package k8s_test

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
	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/common/tokens"
	"github.com/pulumi/pulumi/sdk/v3/go/common/workspace"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// TestMain boots one shared local kind cluster when kind-labeled tests are not skipped, then tears it down on exit.
func TestMain(m *testing.M) {
	code := m.Run()
	if sharedKind != nil {
		sharedKind.teardown()
	}
	os.Exit(code)
}

// Private helpers ------------------------------------------------------------

var (
	sharedKindMu sync.Mutex
	sharedKind   *kindHarness
)

const (
	kindClusterName  = "openbase-k8s-int"
	kindAppImage     = "kind.local/openbase-k8s-int-app:e2e"
	kindBypassSecret = "openbase-int-bypass-secret-99"
	kindOIDCIssuer   = "https://accounts.google.com"
	kindOIDCRedirect = "https://auth.localtest.me/oauth2/callback"
	kindCookieDomain = "localtest.me"
	kindJWTIssuer    = "http://auth-stub.openbase-int-auth.svc.cluster.local"
)

type kindHarness struct {
	clusterName string
	kubeconfig  string
	kubeYAML    string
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

type gatewayResponse struct {
	StatusCode int
	Location   string
	Body       string
	Proto      string
}

func requireKindHarness(t *testing.T) *kindHarness {
	t.Helper()
	testutils.SkipIfLabeled(t, "kind")

	sharedKindMu.Lock()
	defer sharedKindMu.Unlock()
	if sharedKind != nil {
		return sharedKind
	}
	h := bootKindHarness(t)
	sharedKind = h
	return h
}

func bootKindHarness(t *testing.T) *kindHarness {
	t.Helper()
	repoRoot := testutils.RepoRoot(t)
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

	h := &kindHarness{
		clusterName: kindClusterName,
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
	h.kubeYAML = string(kcBytes)
	return h
}

func (h *kindHarness) ensureCluster(t *testing.T) {
	t.Helper()
	if existing := strings.TrimSpace(os.Getenv("OPENBASE_KIND_KUBECONFIG")); existing != "" {
		h.kubeconfig = existing
		h.reused = true
		return
	}
	h.kubeconfig = filepath.Join(h.tempRoot, "kind.kubeconfig")
	if os.Getenv("OPENBASE_KIND_REUSE") == "1" {
		if out, err := h.runRaw("kind", "get", "clusters"); err == nil && strings.Contains(out, h.clusterName) {
			kc, kcErr := h.runRaw("kind", "get", "kubeconfig", "--name", h.clusterName)
			require.NoError(t, kcErr)
			require.NoError(t, os.WriteFile(h.kubeconfig, []byte(kc), 0o600))
			h.reused = true
			h.cleanTestNamespaces()
			return
		}
	}
	cfgPath := filepath.Join(h.outputDir, "kind-config.yaml")
	cfgYAML := `kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
networking:
  disableDefaultCNI: true
  podSubnet: 192.168.0.0/16
nodes:
- role: control-plane
`
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfgYAML), 0o644))
	_, _ = h.runRaw("kind", "delete", "cluster", "--name", h.clusterName)
	out, err := h.runRaw("kind", "create", "cluster", "--name", h.clusterName, "--config", cfgPath, "--kubeconfig", h.kubeconfig)
	require.NoError(t, err, "kind create failed:\n%s", out)
}

func (h *kindHarness) cleanTestNamespaces() {
	_, _ = h.kubectlCombined("delete", "ns", "-l", "app.kubernetes.io/managed-by=openbase", "--ignore-not-found=true", "--wait=true")
}

func (h *kindHarness) buildAndLoadImage(t *testing.T) {
	t.Helper()
	imgDir := filepath.Join(h.workRoot, "app-image")
	require.NoError(t, os.MkdirAll(imgDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(imgDir, "main.go"), []byte(kindTestAppSource), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(imgDir, "Dockerfile"), []byte(kindTestAppDockerfile), 0o644))

	out, err := h.runRaw("docker", "build", "-t", kindAppImage, imgDir)
	require.NoError(t, err, "docker build failed:\n%s", out)
	out, err = h.runRaw("kind", "load", "docker-image", kindAppImage, "--name", h.clusterName)
	require.NoError(t, err, "kind load image failed:\n%s", out)
}

func (h *kindHarness) installAddons(t *testing.T) {
	t.Helper()
	// 1. Calico CNI (Apache-2.0) for real L3/L4 NetworkPolicy enforcement.
	h.kubectl(t, "apply", "-f", "https://raw.githubusercontent.com/projectcalico/calico/v3.29.3/manifests/calico.yaml")
	h.kubectl(t, "rollout", "status", "daemonset/calico-node", "-n", "kube-system", "--timeout=240s")
	h.kubectl(t, "rollout", "status", "deployment/coredns", "-n", "kube-system", "--timeout=180s")

	// 2. Envoy Gateway v1.10.1 (Apache-2.0) with Backend CRD enabled + GatewayClass eg.
	h.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml")
	patch := `{"data":{"envoy-gateway.yaml":"apiVersion: gateway.envoyproxy.io/v1alpha1\nkind: EnvoyGateway\nextensionApis:\n  enableBackend: true\ngateway:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\nprovider:\n  type: Kubernetes\n"}}`
	h.kubectl(t, "patch", "configmap/envoy-gateway-config", "-n", "envoy-gateway-system", "--type=merge", "-p", patch)
	h.kubectl(t, "rollout", "restart", "deployment/envoy-gateway", "-n", "envoy-gateway-system")
	h.kubectl(t, "rollout", "status", "deployment/envoy-gateway", "-n", "envoy-gateway-system", "--timeout=240s")
	h.applyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
`)

	// 3. Knative Serving v1.24.2 + net-gateway-api v1.24.1 (Apache-2.0).
	h.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml")
	h.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml")
	h.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml")
	h.applyInlineManifest(t, `apiVersion: gateway.networking.k8s.io/v1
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
	localGwSvc := h.waitEnvoyProxyService(t, "knative-serving", "knative-local-gateway")
	h.kubectl(t, "patch", "configmap/config-network", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"ingress-class":"gateway-api.ingress.networking.knative.dev"}}`)
	gwPatch := fmt.Sprintf(`{"data":{"local-gateways":"- class: eg\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n"}}`, localGwSvc)
	h.kubectl(t, "patch", "configmap/config-gateway", "-n", "knative-serving", "--type=merge", "-p", gwPatch)
	h.kubectl(t, "patch", "configmap/config-defaults", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"max-revision-timeout-seconds":"3600","revision-timeout-seconds":"300"}}`)
	h.kubectl(t, "rollout", "status", "deployment/controller", "-n", "knative-serving", "--timeout=240s")
	h.kubectl(t, "rollout", "status", "deployment/activator", "-n", "knative-serving", "--timeout=240s")
	h.kubectl(t, "rollout", "status", "deployment/net-gateway-api-controller", "-n", "knative-serving", "--timeout=240s")

	// 4. kubernetes-sigs/agent-sandbox v1.0.15 (Apache-2.0).
	h.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml")
	h.kubectl(t, "rollout", "status", "deployment/agent-sandbox-controller", "-n", "agent-sandbox-system", "--timeout=240s")
}

func (h *kindHarness) deployAuthStub(t *testing.T) {
	t.Helper()
	h.applyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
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
`, kindAppImage, kindJWTIssuer))
	h.kubectl(t, "rollout", "status", "deployment/auth-stub", "-n", "openbase-int-auth", "--timeout=120s")
}

func (h *kindHarness) loginPulumiBackend(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := goutils.RunCommandCombined(ctx, h.workRoot, h.pulumiEnvMap(), "pulumi", "login", h.backendURL)
	require.NoError(t, err, "pulumi login failed:\n%s", out)
}

func (h *kindHarness) pulumiEnvMap() map[string]string {
	return map[string]string{
		"GOWORK":                   "off",
		"PULUMI_HOME":              h.pulumiHome,
		"PULUMI_BACKEND_URL":       h.backendURL,
		"PULUMI_CONFIG_PASSPHRASE": "",
		"PULUMI_SKIP_UPDATE_CHECK": "true",
	}
}

func (h *kindHarness) inlineStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) auto.Stack {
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

func (h *kindHarness) upStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) auto.UpResult {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	res, err := s.Up(ctx)
	require.NoError(t, err, "pulumi up %s/%s failed\nstdout:\n%s\nstderr:\n%s", projectName, stackName, res.StdOut, res.StdErr)
	return res
}

func (h *kindHarness) previewStackFail(t *testing.T, projectName, stackName string, program pulumi.RunFunc) string {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	res, err := s.Preview(ctx)
	require.Error(t, err, "expected preview %s/%s to fail", projectName, stackName)
	return err.Error() + "\n" + res.StdOut + "\n" + res.StdErr
}

func (h *kindHarness) destroyStack(t *testing.T, projectName, stackName string, program pulumi.RunFunc) {
	t.Helper()
	s := h.inlineStack(t, projectName, stackName, program)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	res, err := s.Destroy(ctx)
	require.NoError(t, err, "pulumi destroy %s/%s failed\nstdout:\n%s\nstderr:\n%s", projectName, stackName, res.StdOut, res.StdErr)
}

func (h *kindHarness) ensurePlatform(t *testing.T, deploy func()) {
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

func (h *kindHarness) startGatewayPortForward(t *testing.T) {
	t.Helper()
	if h.gwPort != 0 {
		return
	}
	gwSvc := h.waitEnvoyProxyService(t, "openbase-gateway", "k8s-public")
	h.kubectl(t, "rollout", "status", "deployment/"+gwSvc, "-n", "envoy-gateway-system", "--timeout=120s")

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

func (h *kindHarness) waitEnvoyProxyService(t *testing.T, gwNS, gwName string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	selector := fmt.Sprintf("gateway.envoyproxy.io/owning-gateway-namespace=%s,gateway.envoyproxy.io/owning-gateway-name=%s", gwNS, gwName)
	for time.Now().Before(deadline) {
		out, err := h.kubectlCombined("get", "svc", "-n", "envoy-gateway-system", "-l", selector, "-o", "jsonpath={.items[0].metadata.name}")
		if err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out)
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("Envoy proxy Service for Gateway %s/%s not found", gwNS, gwName)
	return ""
}

func (h *kindHarness) waitKsvcReady(t *testing.T, ns, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	const jsonPath = "jsonpath={.metadata.generation}|{.status.observedGeneration}|{.status.latestCreatedRevisionName}|{.status.latestReadyRevisionName}|{.status.traffic[0].revisionName}|{.status.conditions[?(@.type=='Ready')].status}"
	for time.Now().Before(deadline) {
		out, err := h.kubectlCombined("get", "ksvc", name, "-n", ns, "-o", jsonPath)
		if err == nil {
			parts := strings.Split(strings.TrimSpace(out), "|")
			if len(parts) == 6 &&
				parts[0] != "" && parts[0] == parts[1] &&
				parts[2] != "" && parts[2] == parts[3] &&
				parts[3] == parts[4] &&
				parts[5] == "True" {
				return
			}
		}
		time.Sleep(1 * time.Second)
	}
	desc, _ := h.kubectlCombined("describe", "ksvc", name, "-n", ns)
	t.Fatalf("ksvc %s/%s did not become Ready:\n%s", ns, name, desc)
}

func (h *kindHarness) waitDeploymentReady(t *testing.T, ns, name string) {
	t.Helper()
	h.kubectl(t, "rollout", "status", "deployment/"+name, "-n", ns, "--timeout=120s")
}

func (h *kindHarness) probeGateway(t *testing.T, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return h.doGatewayProbe(t, client, host, path, headers)
}

func (h *kindHarness) probeGatewayH2C(t *testing.T, host, path string, headers map[string]string) gatewayResponse {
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
	return h.doGatewayProbe(t, client, host, path, headers)
}

func (h *kindHarness) doGatewayProbe(t *testing.T, client *http.Client, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	var last gatewayResponse
	for attempt := 0; attempt < 30; attempt++ {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", h.gwPort, path), nil)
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
			Proto:      resp.Proto,
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusServiceUnavailable {
			return last
		}
		time.Sleep(2 * time.Second)
	}
	return last
}

func (h *kindHarness) mintJWT(t *testing.T) string {
	t.Helper()
	pod := strings.TrimSpace(h.kubectl(t, "get", "pod", "-n", "openbase-int-auth", "-l", "app=auth-stub", "-o", "jsonpath={.items[0].metadata.name}"))
	raw := h.kubectl(t, "exec", "-n", "openbase-int-auth", pod, "--", "curl", "-sf", "http://127.0.0.1:8080/mint-jwt")
	var parsed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
	require.NotEmpty(t, parsed.Token)
	return parsed.Token
}

func (h *kindHarness) applyInlineManifest(t *testing.T, manifest string) {
	t.Helper()
	tmp := filepath.Join(h.tempRoot, fmt.Sprintf("manifest-%d.yaml", time.Now().UnixNano()))
	require.NoError(t, os.WriteFile(tmp, []byte(manifest), 0o644))
	h.kubectl(t, "apply", "-f", tmp)
}

func (h *kindHarness) kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := h.kubectlCombined(args...)
	require.NoError(t, err, "kubectl %v failed:\n%s", args, out)
	return out
}

func (h *kindHarness) kubectlCombined(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	full := append([]string{"--kubeconfig", h.kubeconfig}, args...)
	return goutils.RunCommandCombined(ctx, h.outputDir, nil, "kubectl", full...)
}

func (h *kindHarness) runRaw(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return goutils.RunCommandCombined(ctx, h.outputDir, nil, name, args...)
}

func (h *kindHarness) writeArtifact(t *testing.T, filename, content string) {
	t.Helper()
	redacted := strings.ReplaceAll(content, kindBypassSecret, "<REDACTED_BYPASS_SECRET>")
	require.NoError(t, os.WriteFile(filepath.Join(h.outputDir, filename), []byte(redacted), 0o644))
}

func (h *kindHarness) logEvent(t *testing.T, level, message string, fields map[string]any) {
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
	appendTestFile(t, filepath.Join(h.outputDir, "events.log"), line)
	appendTestFile(t, filepath.Join(h.outputDir, "events.pretty.log"), testutils.FormatPrettyLogChunk(line))
}

func (h *kindHarness) teardown() {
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

func appendTestFile(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(content)
	require.NoError(t, err)
}

func outputStr(outs auto.OutputMap, key string) string {
	if v, ok := outs[key]; ok {
		if s, ok := v.Value.(string); ok {
			return s
		}
	}
	return ""
}

// Offline WithMocks helper shared by unit tests ------------------------------

type mockRecord struct {
	Type   string
	Name   string
	Inputs resource.PropertyMap
}

type k8sMocks struct {
	mu      sync.Mutex
	records []mockRecord
}

func newK8sMocks() *k8sMocks {
	return &k8sMocks{}
}

func (m *k8sMocks) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	m.records = append(m.records, mockRecord{
		Type:   args.TypeToken,
		Name:   args.Name,
		Inputs: args.Inputs.Copy(),
	})
	m.mu.Unlock()

	outs := args.Inputs.Copy()
	if args.TypeToken == "random:index/randomPassword:RandomPassword" {
		outs["result"] = resource.NewStringProperty("generated-random-password")
	}
	if strings.HasPrefix(args.TypeToken, "gcp:storage/bucket:Bucket") {
		name := args.Inputs["name"].StringValue()
		outs["name"] = resource.NewStringProperty(name)
		outs["url"] = resource.NewStringProperty("gs://" + name)
	}
	return args.Name + "-id", outs, nil
}

func (m *k8sMocks) Call(pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return resource.PropertyMap{}, nil
}

func (m *k8sMocks) count(typeToken string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.Type == typeToken {
			n++
		}
	}
	return n
}

func (m *k8sMocks) assertCount(t *testing.T, typeToken string, want int) {
	t.Helper()
	require.Equal(t, want, m.count(typeToken), "unexpected count for %s", typeToken)
}

func (m *k8sMocks) find(typeToken string) []mockRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mockRecord
	for _, r := range m.records {
		if r.Type == typeToken {
			out = append(out, r)
		}
	}
	return out
}

// Embedded tiny Go app (HTTP/1.1 + H2C + RS256 JWKS/OIDC stub + sandbox) -----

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
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	mode := envOr("APP_MODE", "provider")
	if mode == "sandbox" {
		select {}
	}
	port := envOr("PORT", "8080")
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "mode": mode, "proto": r.Proto})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "mode": mode, "proto": r.Proto})
	})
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

func registerAuthStubRoutes(mux *http.ServeMux) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	issuer := strings.TrimRight(envOr("OIDC_ISSUER", "http://auth-stub.openbase-int-auth.svc.cluster.local"), "/")
	kid := "openbase-e2e-key-1"

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                 issuer,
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
	mux.HandleFunc("/mint-jwt", func(w http.ResponseWriter, _ *http.Request) {
		tok, err := signRS256JWT(priv, kid, issuer, envOr("JWT_AUDIENCE", "openbase-e2e"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"token": tok})
	})
}

func signRS256JWT(priv *rsa.PrivateKey, kid, issuer, aud string) (string, error) {
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	now := time.Now().Unix()
	payJSON, _ := json.Marshal(map[string]any{
		"iss": issuer,
		"sub": "openbase-ci-bot",
		"aud": aud,
		"iat": now,
		"exp": now + 3600,
	})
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
