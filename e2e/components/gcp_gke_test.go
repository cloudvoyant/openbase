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

func TestGCPGKE(t *testing.T) {
	gcpProject, backend := RequireLiveGCP(t)
	assertDedicatedSandboxProject(t, gcpProject)

	t.Run("given a live zonal Spot GKE cluster in cloudvoyant-openbase", func(t *testing.T) {
		// Arrange — verify GCP auth/APIs, hoist one Spot GKE cluster with 30 GB pd-standard disks and scale-to-zero Spot gVisor pool, build+push test image, and install Envoy Gateway + Knative + agent-sandbox.
		env := setupGKEE2EEnv(t, gcpProject, backend)

		t.Run("when inspecting gcloud cluster metadata, then custom VPC, Cost Allocation, 30GB pd-standard disks, and Spot gVisor pool (min=0) are verified", func(t *testing.T) {
			// Act.
			desc := env.describeGKECluster(t)
			env.writeArtifact(t, "gcloud-cluster-describe.json", desc)

			// Assert.
			require.Contains(t, desc, env.networkName)
			require.Contains(t, desc, `"costManagementConfig"`)
			require.Contains(t, desc, `"enabled": true`)
			require.Contains(t, desc, `"diskType": "pd-standard"`)
			require.Contains(t, desc, `"diskSizeGb": 30`)
			require.Contains(t, desc, `"sandboxType": "GVISOR"`)
			require.Contains(t, desc, `"spot": true`)
			env.logEvent(t, "INFO", "cluster.verified", map[string]any{
				"cluster":          env.clusterName,
				"cost_allocation":  true,
				"gvisor_min_nodes": 0,
				"spot":             true,
			})
		})

		t.Run("when deploying public, internal, private, preview, and Workload Identity GCS services", func(t *testing.T) {
			// Act — deploy provider-app, consumer-app, and unauthorized-app stacks across dev and preview-*.
			env.deployStack(t, "provider-app", "dev", []string{"OPENBASE_E2E_PROVIDER_REV=dev-a1b2"})
			env.deployStack(t, "provider-app", "preview-pr-99", []string{"OPENBASE_E2E_PROVIDER_REV=pr99-c3d4"})
			env.deployStack(t, "consumer-app", "dev", nil)
			env.deployStack(t, "consumer-app", "preview-pr-42", nil)
			env.deployStack(t, "unauthorized-app", "dev", nil)

			env.waitKsvcReady(t, "provider-app-dev", "provider-api")
			env.waitKsvcReady(t, "provider-app-dev", "ops-internal")
			env.waitKsvcReady(t, "provider-app-dev", "worker-private")
			env.waitKsvcReady(t, "provider-app-preview-pr-99", "provider-api")
			env.waitKsvcReady(t, "consumer-app-dev", "web")
			env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
			env.waitKsvcReady(t, "unauthorized-app-dev", "web")

			gwPort := env.startGatewayPortForward(t)

			t.Run("then public, internal, private, Knative scale-to-zero wake-up, and keyless Workload Identity GCS succeed", func(t *testing.T) {
				// Arrange.
				opsHost := env.stackOutput(t, "provider-app", "dev", "opsInternalHost")
				consumerDevHost := env.stackOutput(t, "consumer-app", "dev", "webHost")
				consumerPreviewHost := env.stackOutput(t, "consumer-app", "preview-pr-42", "webHost")
				bucketName := env.stackOutput(t, "consumer-app", "dev", "bucketName")
				bypassHdr := map[string]string{"x-openbase-protection-bypass": env.bypassSecret}

				// Act & Assert — internal visibility blocks unauth and allows bypass.
				unauth := env.probeGateway(t, gwPort, opsHost, "/", nil)
				require.Equal(t, http.StatusFound, unauth.StatusCode)
				authed := env.probeGateway(t, gwPort, opsHost, "/", bypassHdr)
				require.Equal(t, http.StatusOK, authed.StatusCode)
				require.Contains(t, authed.Body, "internal-ops-v1")

				// Act & Assert — preview-* wakes from minScale=0 on authenticated request.
				prevUnauth := env.probeGateway(t, gwPort, consumerPreviewHost, "/", nil)
				require.Equal(t, http.StatusFound, prevUnauth.StatusCode)
				prevWake := env.probeGateway(t, gwPort, consumerPreviewHost, "/", bypassHdr)
				require.Equal(t, http.StatusOK, prevWake.StatusCode)
				require.Contains(t, prevWake.Body, "preview-pr-42")

				// Act & Assert — keyless Workload Identity GCS write/read (zero static keys).
				gcsResp := env.probeGateway(t, gwPort, consumerDevHost, "/gcs-probe", nil)
				require.Equal(t, http.StatusOK, gcsResp.StatusCode, "gcs-probe failed: %s", gcsResp.Body)
				require.Contains(t, gcsResp.Body, bucketName)
				require.Contains(t, gcsResp.Body, `"staticKeys":0`)
				env.writeArtifact(t, "workload-identity-gcs.txt", gcsResp.Body+"\n")
				env.logEvent(t, "INFO", "workload_identity.gcs.verified", map[string]any{
					"bucket":      bucketName,
					"static_keys": 0,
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
				require.Equal(t, http.StatusOK, c1.StatusCode)
				require.Contains(t, c1.Body, "dev-a1b2")

				// Case 2: preview-pr-42 -> dev default fallback.
				c2 := env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
				fmt.Fprintf(&matrix, "2. consumer-app/preview-pr-42 (default) -> %d %s\n", c2.StatusCode, strings.TrimSpace(c2.Body))
				require.Equal(t, http.StatusOK, c2.StatusCode)
				require.Contains(t, c2.Body, "dev-a1b2")

				// Case 3: coordinated WithEnv("preview-pr-99") override.
				env.deployStack(t, "consumer-app", "preview-pr-42", []string{"OPENBASE_E2E_PROVIDER_ENV=preview-pr-99"})
				env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
				require.Equal(t, http.StatusOK, env.probeGateway(t, gwPort, providerPreviewHost, "/", bypassHdr).StatusCode)
				c3 := env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
				fmt.Fprintf(&matrix, "3. consumer-app/preview-pr-42 (WithEnv=preview-pr-99) -> %d %s\n", c3.StatusCode, strings.TrimSpace(c3.Body))
				require.Equal(t, http.StatusOK, c3.StatusCode)
				require.Contains(t, c3.Body, "pr99-c3d4")

				// Case 4: unauthorized-app/dev blocked by Dataplane v2 NetworkPolicy.
				c4 := env.probeGateway(t, gwPort, unauthDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "4. unauthorized-app/dev -> %d %s\n", c4.StatusCode, strings.TrimSpace(c4.Body))
				require.Equal(t, http.StatusBadGateway, c4.StatusCode)

				// Case 5: preview teardown leaves provider-app/dev healthy.
				env.destroyStack(t, "consumer-app", "preview-pr-42")
				env.destroyStack(t, "provider-app", "preview-pr-99")
				c5 := env.probeGateway(t, gwPort, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "5. post preview teardown consumer-app/dev -> %d %s\n", c5.StatusCode, strings.TrimSpace(c5.Body))
				require.Equal(t, http.StatusOK, c5.StatusCode)
				require.Contains(t, c5.Body, "dev-a1b2")

				env.writeArtifact(t, "cross-project-matrix.txt", matrix.String())
				env.logEvent(t, "INFO", "cross_project.matrix.verified", map[string]any{
					"dev_to_dev":           c1.StatusCode,
					"preview_to_dev":       c2.StatusCode,
					"preview_override":     c3.StatusCode,
					"unauthorized_blocked": c4.StatusCode,
					"post_teardown_dev":    c5.StatusCode,
				})
			})

			t.Run("then gVisor SandboxPool enforces 0->1 Spot scale-up, dmesg gVisor, metadata and internal blocks, RBAC denial, and ResourceQuota", func(t *testing.T) {
				// Arrange.
				sbNS := env.stackOutput(t, "provider-app", "dev", "sandboxNamespace")
				sbSA := env.stackOutput(t, "provider-app", "dev", "sandboxServiceAccount")
				var transcript strings.Builder

				// Act 1: trigger 0 -> 1 Spot gVisor scale-up with live Sandbox.
				podName := env.createGVisorSandboxAndWait(t, sbNS, sbSA)
				dmesgOut := env.kubectl(t, "exec", "-n", sbNS, podName, "--", "sh", "-c", "dmesg | head -n 3")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- dmesg | head -n 3\n" + dmesgOut + "\n")
				require.Contains(t, dmesgOut, "Starting gVisor")

				// Act 2: verify GCP metadata IP blocked.
				metaOut, metaErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://169.254.169.254/computeMetadata/v1/")
				transcript.WriteString("$ curl 169.254.169.254\n" + metaOut + "\n")
				require.Error(t, metaErr)

				// Act 3: verify internal app namespace blocked.
				intOut, intErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://provider-api-direct.provider-app-dev.svc.cluster.local/")
				transcript.WriteString("$ curl provider-api-direct.provider-app-dev\n" + intOut + "\n")
				require.Error(t, intErr)

				// Act 4: verify RBAC denies cluster secrets.
				canIOut, _ := env.kubectlCombined("auth", "can-i", "list", "secrets", "--all-namespaces", "--as=system:serviceaccount:"+sbNS+":"+sbSA)
				transcript.WriteString("$ kubectl auth can-i list secrets --all-namespaces\n" + canIOut + "\n")
				require.Equal(t, "no", strings.TrimSpace(canIOut))

				// Act 5: verify ResourceQuota cap enforcement.
				quotaOut := env.verifyGKEResourceQuota(t, sbNS, sbSA)
				transcript.WriteString("$ kubectl apply over-quota pod\n" + quotaOut + "\n")
				require.Contains(t, quotaOut, "exceeded quota")

				// Act 6: delete sandbox cleanly.
				env.kubectl(t, "delete", "sandbox", "e2e-gvisor-01", "-n", sbNS, "--wait=true")
				env.kubectl(t, "delete", "pod", "quota-fill-2", "-n", sbNS, "--ignore-not-found=true")

				env.writeArtifact(t, "sandbox-gvisor-isolation.txt", transcript.String())
				env.logEvent(t, "INFO", "sandbox.gvisor.verified", map[string]any{
					"pod":              podName,
					"runtime":          "gvisor",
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

type gkeE2EEnv struct {
	gcpProject   string
	projectNum   string
	zone         string
	region       string
	runID        string
	expiresAt    string
	clusterName  string
	networkName  string
	kubeconfig   string
	workspaceDir string
	backendURL   string
	pulumiHome   string
	outputDir    string
	image        string
	bypassSecret string
	keep         bool
	deployed     [][2]string
}

func assertDedicatedSandboxProject(t *testing.T, gcpProject string) {
	t.Helper()
	lower := strings.ToLower(strings.TrimSpace(gcpProject))
	require.NotEqual(t, "devops-466002", lower, "refusing to run live GKE E2E against production platform project devops-466002")
	require.NotContains(t, lower, "neokit", "refusing to run live GKE E2E against neokit project")
}

func setupGKEE2EEnv(t *testing.T, gcpProject, backendOverride string) *gkeE2EEnv {
	t.Helper()
	repoRoot := repositoryRoot(t)
	outDir := filepath.Join(repoRoot, "e2e", "outputs", "components", "TestGCPGKE")
	require.NoError(t, os.RemoveAll(outDir))
	require.NoError(t, os.MkdirAll(outDir, 0o755))

	// Preflight check: verify gcloud auth and container.googleapis.com API readiness on cloudvoyant-openbase.
	preflightGKEProject(t, repoRoot, gcpProject, outDir)

	runID := fmt.Sprintf("obgke%d", time.Now().Unix()%100000)
	ttl := testutils.E2ETTLLabels(runID, testutils.DefaultE2ETTL)
	zone := testutils.FirstNonEmpty(os.Getenv("OPENBASE_E2E_GKE_ZONE"), "us-east1-b")
	region := zone[:len(zone)-2]
	projectNum := testutils.ResolveGCPProjectNumber(t, repoRoot, gcpProject)

	wsDir := testutils.CopyFixtureTo(t, "gcp-gke", filepath.Join(outDir, "workspace"))
	pulumiHome := filepath.Join(outDir, "pulumi-home")
	stateDir := filepath.Join(outDir, "state")
	require.NoError(t, os.MkdirAll(pulumiHome, 0o755))
	require.NoError(t, os.MkdirAll(stateDir, 0o755))

	backendURL := "file://" + filepath.ToSlash(stateDir)
	if backendOverride != "" {
		backendURL = fmt.Sprintf("%s/run-%d", strings.TrimRight(backendOverride, "/"), time.Now().UnixNano())
	}

	env := &gkeE2EEnv{
		gcpProject:   gcpProject,
		projectNum:   projectNum,
		zone:         zone,
		region:       region,
		runID:        runID,
		expiresAt:    ttl["openbase-expires-at"],
		kubeconfig:   filepath.Join(outDir, "kubeconfig.yaml"),
		workspaceDir: wsDir,
		backendURL:   backendURL,
		pulumiHome:   pulumiHome,
		outputDir:    outDir,
		image:        testutils.FirstNonEmpty(os.Getenv("OPENBASE_E2E_GKE_IMAGE"), fmt.Sprintf("%s-docker.pkg.dev/%s/%s/e2e-app:v1", region, gcpProject, runID)),
		bypassSecret: "openbase-gke-bypass-secret-0123456789",
		keep:         os.Getenv("OPENBASE_E2E_KEEP") == "1" || os.Getenv("OPENBASE_TEST_KEEP") == "1",
	}

	t.Cleanup(func() { env.cleanup(t) })

	// Step 1: deploy platform GKE cluster first so we can install cluster add-ons before registering k8s.Cluster Gateways.
	env.deployStack(t, "platform", "platform", []string{"OPENBASE_E2E_WIRE_K8S=0"})
	env.clusterName = env.stackOutput(t, "platform", "platform", "clusterName")
	env.networkName = env.stackOutput(t, "platform", "platform", "networkName")
	kc := env.stackOutput(t, "platform", "platform", "kubeconfig")
	require.NoError(t, os.WriteFile(env.kubeconfig, []byte(kc), 0o600))

	// Step 2: install Envoy Gateway, Knative Serving, and agent-sandbox controllers, then wire k8s.Cluster.
	env.installGKEAddons(t)
	env.deployStack(t, "platform", "platform", []string{
		"OPENBASE_E2E_WIRE_K8S=1",
		"OPENBASE_E2E_OIDC_ISSUER=https://accounts.google.com",
		"OPENBASE_E2E_BYPASS_SECRET=" + env.bypassSecret,
	})
	return env
}

func preflightGKEProject(t *testing.T, repoRoot, gcpProject, outDir string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := goutils.RunCommandCombined(
		ctx, repoRoot, testutils.CommandEnvOverrides(repoRoot, repoRoot, nil),
		"gcloud", "services", "list", "--enabled", "--project="+gcpProject, "--format=value(config.name)",
	)
	if err != nil {
		_ = os.WriteFile(filepath.Join(outDir, "preflight-error.txt"), []byte(out+"\n"), 0o644)
		t.Fatalf("live GKE E2E blocked: gcloud auth/API preflight failed on %s: %v\n%s", gcpProject, err, out)
	}
	if !strings.Contains(out, "container.googleapis.com") {
		msg := fmt.Sprintf("live GKE E2E blocked: container.googleapis.com is not enabled on %s (complete CLO-298 Step 3A first)\n", gcpProject)
		_ = os.WriteFile(filepath.Join(outDir, "preflight-error.txt"), []byte(msg), 0o644)
		t.Fatal(msg)
	}
}

func (e *gkeE2EEnv) cleanup(t *testing.T) {
	t.Helper()
	if e.keep {
		return
	}
	// Strictly destroy K8s app stacks first, wait for GCP LBs & disks to clear, then destroy GKE cluster stack.
	var platformEntry *[2]string
	for i := len(e.deployed) - 1; i >= 0; i-- {
		pair := e.deployed[i]
		if pair[0] == "platform" {
			p := pair
			platformEntry = &p
			continue
		}
		e.destroyStackBestEffort(t, pair[0], pair[1], 10*time.Minute)
	}
	if e.clusterName != "" {
		waitGCPForwardingRulesAndDisksCleared(t, e.gcpProject, e.runID, 5*time.Minute)
	}
	if platformEntry != nil {
		e.destroyStackBestEffort(t, platformEntry[0], platformEntry[1], testutils.GKEDestroyTimeout)
	}
	if e.clusterName != "" {
		orphanOut := assertGKEOrphansAbsent(t, e.gcpProject, e.runID, e.networkName)
		e.writeArtifact(t, "gcloud-zero-orphans.txt", orphanOut)
		e.logEvent(t, "INFO", "cleanup.orphans.verified", map[string]any{
			"clusters":         0,
			"forwarding_rules": 0,
			"disks":            0,
			"static_ips":       0,
			"networks":         0,
		})
	}
}

func (e *gkeE2EEnv) describeGKECluster(t *testing.T) string {
	t.Helper()
	return runCommand(
		t, repositoryRoot(t),
		"gcloud", "container", "clusters", "describe", e.clusterName,
		"--zone="+e.zone,
		"--project="+e.gcpProject,
		"--format=json",
	)
}

func (e *gkeE2EEnv) installGKEAddons(t *testing.T) {
	t.Helper()
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml")
	e.kubectl(t, "wait", "--for=condition=Available", "deployment/envoy-gateway", "-n", "envoy-gateway-system", "--timeout=5m")
	e.kubectl(t, "apply", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml")
	e.kubectl(t, "apply", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml")
	e.kubectl(t, "apply", "-f", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml")
	e.kubectl(t, "apply", "-f", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml")
}

func (e *gkeE2EEnv) basePulumiEnv(extra []string) []string {
	base := []string{
		"GOWORK=off",
		"PULUMI_HOME=" + e.pulumiHome,
		"PULUMI_BACKEND_URL=" + e.backendURL,
		"PULUMI_CONFIG_PASSPHRASE=",
		"PULUMI_SKIP_UPDATE_CHECK=true",
		"GOOGLE_PROJECT=" + e.gcpProject,
		"OPENBASE_TEST_GCP_PROJECT=" + e.gcpProject,
		"OPENBASE_TEST_GCP_PROJECT_NUMBER=" + e.projectNum,
		"OPENBASE_E2E_RUN=" + e.runID,
		"OPENBASE_E2E_EXPIRES_AT=" + e.expiresAt,
		"OPENBASE_E2E_GKE_ZONE=" + e.zone,
		"OPENBASE_E2E_IMAGE=" + e.image,
	}
	return append(base, extra...)
}

func (e *gkeE2EEnv) deployStack(t *testing.T, project, stack string, extraEnv []string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(extraEnv))
	ctx, cancel := context.WithTimeout(context.Background(), testutils.GKEDestroyTimeout)
	defer cancel()
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "login", e.backendURL)
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "stack", "init", stack, "--non-interactive")
	out, err := goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "up", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
	require.NoError(t, err, "pulumi up %s/%s failed:\n%s", project, stack, out)
	e.recordDeployed(project, stack)
}

func (e *gkeE2EEnv) destroyStack(t *testing.T, project, stack string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	out, err := goutils.DestroyPulumiStackWithRetry(ctx, dir, envMap, stack, 3)
	require.NoError(t, err, "pulumi destroy %s/%s failed:\n%s", project, stack, out)
}

func (e *gkeE2EEnv) destroyStackBestEffort(t *testing.T, project, stack string, timeout time.Duration) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(nil))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "state", "unprotect", "--all", "--yes", "--stack", stack)
	if out, err := goutils.DestroyPulumiStackWithRetry(ctx, dir, envMap, stack, 3); err != nil {
		t.Errorf("cleanup destroy %s/%s: %v\n%s", project, stack, err, out)
	}
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "stack", "rm", stack, "--yes", "--non-interactive")
}

func (e *gkeE2EEnv) stackOutput(t *testing.T, project, stack, key string) string {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(nil))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, err := goutils.RunCommand(ctx, dir, envMap, "pulumi", "stack", "output", key, "--stack", stack, "--show-secrets")
	require.NoError(t, err)
	return strings.TrimSpace(out)
}

func (e *gkeE2EEnv) recordDeployed(project, stack string) {
	for _, p := range e.deployed {
		if p[0] == project && p[1] == stack {
			return
		}
	}
	e.deployed = append(e.deployed, [2]string{project, stack})
}

func (e *gkeE2EEnv) kubectl(t *testing.T, args ...string) string {
	t.Helper()
	out, err := e.kubectlCombined(args...)
	require.NoError(t, err, "kubectl %v failed:\n%s", args, out)
	return out
}

func (e *gkeE2EEnv) kubectlCombined(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", e.kubeconfig}, args...)...)
	raw, err := cmd.CombinedOutput()
	return string(raw), err
}

func (e *gkeE2EEnv) waitKsvcReady(t *testing.T, ns, name string) {
	t.Helper()
	e.kubectl(t, "wait", "--for=condition=Ready", "ksvc/"+name, "-n", ns, "--timeout=5m")
}

func (e *gkeE2EEnv) startGatewayPortForward(t *testing.T) int {
	t.Helper()
	svcName := strings.TrimSpace(e.kubectl(
		t, "get", "svc", "-n", "envoy-gateway-system",
		"-l", "gateway.envoyproxy.io/owning-gateway-name=k8s-public",
		"-o", "jsonpath={.items[0].metadata.name}",
	))
	require.NotEmpty(t, svcName)
	port := freeLocalPortGKE(t)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "kubectl", "--kubeconfig", e.kubeconfig, "port-forward", "-n", "envoy-gateway-system", "svc/"+svcName, fmt.Sprintf("%d:80", port))
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	time.Sleep(2 * time.Second)
	return port
}

func (e *gkeE2EEnv) probeGateway(t *testing.T, port int, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
	require.NoError(t, err)
	req.Host = host
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return gatewayResponse{
		StatusCode: resp.StatusCode,
		Location:   resp.Header.Get("Location"),
		Body:       string(raw),
	}
}

func (e *gkeE2EEnv) createGVisorSandboxAndWait(t *testing.T, sbNS, sbSA string) string {
	t.Helper()
	manifest := fmt.Sprintf(`apiVersion: agents.x-k8s.io/v1beta1
kind: Sandbox
metadata:
  name: e2e-gvisor-01
  namespace: %s
spec:
  podTemplate:
    spec:
      runtimeClassName: gvisor
      serviceAccountName: %s
      nodeSelector:
        cloud.google.com/gke-sandbox: "true"
      tolerations:
      - key: sandbox.gke.io/runtime
        operator: Equal
        value: gvisor
        effect: NoSchedule
      containers:
      - name: sandbox
        image: %s
        command: ["/bin/sh", "-c", "sleep 3600"]
`, sbNS, sbSA, e.image)
	manifestPath := filepath.Join(e.outputDir, "gvisor-sandbox.yaml")
	require.NoError(t, os.WriteFile(manifestPath, []byte(manifest), 0o644))
	e.kubectl(t, "apply", "-f", manifestPath)

	deadline := time.Now().Add(8 * time.Minute)
	for time.Now().Before(deadline) {
		pod := strings.TrimSpace(e.kubectl(t, "get", "pods", "-n", sbNS, "--field-selector=status.phase=Running", "-o", "jsonpath={.items[0].metadata.name}"))
		if pod != "" {
			return pod
		}
		time.Sleep(10 * time.Second)
	}
	t.Fatalf("timed out waiting for gVisor Sandbox pod in %s to scale up 0->1 and reach Running", sbNS)
	return ""
}

func (e *gkeE2EEnv) verifyGKEResourceQuota(t *testing.T, sbNS, sbSA string) string {
	t.Helper()
	fill := fmt.Sprintf(`apiVersion: v1
kind: Pod
metadata:
  name: quota-fill-2
  namespace: %s
spec:
  serviceAccountName: %s
  containers:
  - name: c
    image: %s
    command: ["/bin/sh", "-c", "sleep 60"]
`, sbNS, sbSA, e.image)
	over := strings.ReplaceAll(fill, "quota-fill-2", "over-quota")
	fillPath := filepath.Join(e.outputDir, "quota-fill.yaml")
	overPath := filepath.Join(e.outputDir, "over-quota.yaml")
	require.NoError(t, os.WriteFile(fillPath, []byte(fill), 0o644))
	require.NoError(t, os.WriteFile(overPath, []byte(over), 0o644))
	e.kubectl(t, "apply", "-f", fillPath)
	out, err := e.kubectlCombined("apply", "-f", overPath)
	require.Error(t, err)
	return out
}

func (e *gkeE2EEnv) writeArtifact(t *testing.T, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.outputDir, name), []byte(content), 0o644))
}

func (e *gkeE2EEnv) logEvent(t *testing.T, level, msg string, fields map[string]any) {
	t.Helper()
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      level,
		"logger":     "openbase.e2e.gke",
		"message":    msg,
	}
	for k, v := range fields {
		rec[k] = v
	}
	raw, _ := json.Marshal(rec)
	line := string(raw) + "\n"
	appendFile(t, filepath.Join(e.outputDir, "events.log"), line)
	appendFile(t, filepath.Join(e.outputDir, "events.pretty.log"), testutils.FormatPrettyLogChunk(line))
}

func freeLocalPortGKE(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}
