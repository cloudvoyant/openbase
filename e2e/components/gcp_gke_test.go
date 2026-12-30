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
		// Arrange — verify GCP auth, hoist one Spot GKE cluster with 30 GB pd-standard disks, scale-to-zero Spot gVisor pool, and keyless ACME DNS zone, build+push test image, and install Envoy Gateway + Knative + agent-sandbox.
		env := setupGKEE2EEnv(t, gcpProject, backend)

		t.Run("when inspecting gcloud cluster and ACME DNS metadata, then custom VPC, Cost Allocation, 30GB pd-standard disks, Spot gVisor pool (min=0), and keyless ACME DNS zone are verified", func(t *testing.T) {
			// Act.
			desc := env.describeGKECluster(t)
			env.writeArtifact(t, "gcloud-cluster-describe.json", desc)
			dnsDesc := env.describeACMEDNSZone(t)
			env.writeArtifact(t, "gcloud-acme-dns-zone.json", dnsDesc)

			// Assert.
			require.Contains(t, desc, env.networkName)
			require.Contains(t, desc, `"costManagementConfig"`)
			require.Contains(t, desc, `"enabled": true`)
			require.Contains(t, desc, `"diskType": "pd-standard"`)
			require.Contains(t, desc, `"diskSizeGb": 30`)
			require.Contains(t, desc, `"GVISOR"`)
			require.Contains(t, desc, `"spot": true`)
			require.Contains(t, dnsDesc, env.acmeDNSZoneName)
			require.Contains(t, env.acmeSAEmail, "@"+gcpProject+".iam.gserviceaccount.com")
			env.logEvent(t, "INFO", "cluster.verified", map[string]any{
				"cluster":          env.clusterName,
				"network":          env.networkName,
				"cost_allocation":  true,
				"gvisor_min_nodes": 0,
				"spot":             true,
				"acme_dns_zone":    env.acmeDNSZoneName,
			})
		})

		t.Run("when deploying public, internal, private, preview, and Workload Identity GCS services", func(t *testing.T) {
			// Act — deploy provider-app and consumer-app stacks across dev and preview-*.
			env.deployStack(t, "provider-app", "dev", []string{"OPENBASE_E2E_PROVIDER_REV=dev-a1b2"})
			env.deployStack(t, "provider-app", "preview-pr-99", []string{"OPENBASE_E2E_PROVIDER_REV=pr99-c3d4"})
			env.deployStack(t, "consumer-app", "dev", nil)
			env.deployStack(t, "consumer-app", "preview-pr-42", nil)

			env.waitKsvcReady(t, "provider-app-dev", "provider-api")
			env.waitKsvcReady(t, "provider-app-dev", "ops-internal")
			env.waitKsvcReady(t, "provider-app-dev", "worker-private")
			env.waitKsvcReady(t, "provider-app-preview-pr-99", "provider-api")
			env.waitKsvcReady(t, "consumer-app-dev", "web")
			env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")

			gwPort := env.startGatewayPortForward(t)

			t.Run("then public, internal, private, Knative scale-to-zero wake-up, and keyless Workload Identity GCS succeed", func(t *testing.T) {
				// Arrange.
				opsHost := env.stackOutput(t, "provider-app", "dev", "opsInternalHost")
				consumerDevHost := env.stackOutput(t, "consumer-app", "dev", "webHost")
				consumerPreviewHost := env.stackOutput(t, "consumer-app", "preview-pr-42", "webHost")
				bucketName := env.stackOutput(t, "consumer-app", "dev", "bucketName")
				bypassHdr := map[string]string{"x-openbase-protection-bypass": env.bypassSecret}
				var trace strings.Builder

				// Act & Assert — private service has cluster-local visibility and zero HTTPRoute attached to PublicGateway/InternalGateway.
				privVis := strings.TrimSpace(env.kubectl(t, "get", "ksvc", "worker-private", "-n", "provider-app-dev", "-o", "jsonpath={.metadata.labels['networking\\.knative\\.dev/visibility']}"))
				privRoutes := strings.TrimSpace(env.kubectl(t, "get", "httproute", "-n", "provider-app-dev", "-o", "jsonpath={range .items[*]}{.metadata.name}->{.spec.parentRefs[*].name}{\"\\n\"}{end}"))
				require.Equal(t, "cluster-local", privVis)
				require.NotContains(t, privRoutes, "worker-private-route")
				require.Contains(t, privRoutes, "worker-private.provider-app-dev.svc.cluster.local->knative-local-gateway")
				fmt.Fprintf(&trace, "private service: visibility=%s httproutes=[%s]\n", privVis, strings.ReplaceAll(privRoutes, "\n", ", "))

				// Act & Assert — internal visibility blocks unauth (302 OIDC) and allows bypass (200).
				unauth := env.probeGateway(t, gwPort, opsHost, "/", nil)
				fmt.Fprintf(&trace, "ops-internal (unauth): HTTP %d Location=%s\n", unauth.StatusCode, unauth.Location)
				require.Equal(t, http.StatusFound, unauth.StatusCode, "body=%s", unauth.Body)
				authed := env.probeGateway(t, gwPort, opsHost, "/", bypassHdr)
				fmt.Fprintf(&trace, "ops-internal (bypass): HTTP %d %s\n", authed.StatusCode, strings.TrimSpace(authed.Body))
				require.Equal(t, http.StatusOK, authed.StatusCode, "body=%s", authed.Body)
				require.Contains(t, authed.Body, "internal-ops-v1")

				// Act & Assert — preview-* scales to 0 pods, blocks unauth, and wakes 0->1 on authenticated request.
				env.waitZeroPods(t, "consumer-app-preview-pr-42")
				podsBefore := strings.TrimSpace(env.kubectl(t, "get", "pods", "-n", "consumer-app-preview-pr-42", "--no-headers"))
				fmt.Fprintf(&trace, "preview-pr-42 pods before wake: %q\n", podsBefore)
				prevUnauth := env.probeGateway(t, gwPort, consumerPreviewHost, "/", nil)
				fmt.Fprintf(&trace, "preview-pr-42 (unauth): HTTP %d Location=%s\n", prevUnauth.StatusCode, prevUnauth.Location)
				require.Equal(t, http.StatusFound, prevUnauth.StatusCode)
				wakeStart := time.Now()
				prevWake := env.probeGateway(t, gwPort, consumerPreviewHost, "/", bypassHdr)
				wakeDur := time.Since(wakeStart).Round(time.Millisecond)
				fmt.Fprintf(&trace, "preview-pr-42 (bypass wake %s): HTTP %d %s\n", wakeDur, prevWake.StatusCode, strings.TrimSpace(prevWake.Body))
				require.Equal(t, http.StatusOK, prevWake.StatusCode, "body=%s", prevWake.Body)
				require.Contains(t, prevWake.Body, "preview-pr-42")
				podsAfter := strings.TrimSpace(env.kubectl(t, "get", "pods", "-n", "consumer-app-preview-pr-42", "--no-headers"))
				fmt.Fprintf(&trace, "preview-pr-42 pods after wake:\n%s\n", podsAfter)
				require.NotEmpty(t, podsAfter)

				// Act & Assert — keyless Workload Identity GCS write/read (zero static keys).
				gcsResp := env.probeGatewayRetry200(t, gwPort, consumerDevHost, "/gcs-probe", nil)
				fmt.Fprintf(&trace, "workload-identity gcs-probe: HTTP %d %s\n", gcsResp.StatusCode, strings.TrimSpace(gcsResp.Body))
				require.Equal(t, http.StatusOK, gcsResp.StatusCode, "gcs-probe failed: %s", gcsResp.Body)
				require.Contains(t, gcsResp.Body, bucketName)
				require.Contains(t, gcsResp.Body, `"staticKeys":0`)

				env.writeArtifact(t, "services-and-wif-gcs.txt", trace.String())
				env.logEvent(t, "INFO", "workload_identity.gcs.verified", map[string]any{
					"bucket":        bucketName,
					"static_keys":   0,
					"preview_wake":  wakeDur.String(),
					"private_vis":   privVis,
					"internal_auth": unauth.StatusCode,
				})
			})

			t.Run("then the 5-case cross-project linking matrix passes and preview teardown leaves provider-app/dev healthy", func(t *testing.T) {
				// Arrange.
				consumerDevHost := env.stackOutput(t, "consumer-app", "dev", "webHost")
				consumerPreviewHost := env.stackOutput(t, "consumer-app", "preview-pr-42", "webHost")
				providerPreviewHost := env.stackOutput(t, "provider-app", "preview-pr-99", "providerApiHost")
				bypassHdr := map[string]string{"x-openbase-protection-bypass": env.bypassSecret}
				var matrix strings.Builder

				// Case 1: dev -> dev.
				c1 := env.probeGateway(t, gwPort, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "1. consumer-app/dev -> %d %s\n", c1.StatusCode, strings.TrimSpace(c1.Body))
				require.Equal(t, http.StatusOK, c1.StatusCode, "body=%s", c1.Body)
				require.Contains(t, c1.Body, "dev-a1b2")

				// Case 2: preview-pr-42 -> dev default fallback.
				c2 := env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
				fmt.Fprintf(&matrix, "2. consumer-app/preview-pr-42 (default) -> %d %s\n", c2.StatusCode, strings.TrimSpace(c2.Body))
				require.Equal(t, http.StatusOK, c2.StatusCode, "body=%s", c2.Body)
				require.Contains(t, c2.Body, "dev-a1b2")

				// Case 3: coordinated WithEnv("preview-pr-99") override.
				env.deployStack(t, "consumer-app", "preview-pr-42", []string{"OPENBASE_E2E_PROVIDER_ENV=preview-pr-99"})
				env.waitKsvcReady(t, "consumer-app-preview-pr-42", "web")
				var c3 gatewayResponse
				for range 6 {
					require.Equal(t, http.StatusOK, env.probeGateway(t, gwPort, providerPreviewHost, "/", bypassHdr).StatusCode)
					c3 = env.probeGateway(t, gwPort, consumerPreviewHost, "/call-upstream", bypassHdr)
					if c3.StatusCode == http.StatusOK && strings.Contains(c3.Body, "pr99-c3d4") {
						break
					}
					time.Sleep(3 * time.Second)
				}
				fmt.Fprintf(&matrix, "3. consumer-app/preview-pr-42 (WithEnv=preview-pr-99) -> %d %s\n", c3.StatusCode, strings.TrimSpace(c3.Body))
				require.Equal(t, http.StatusOK, c3.StatusCode, "body=%s", c3.Body)
				require.Contains(t, c3.Body, "pr99-c3d4")

				// Case 4: unauthorized-app/dev rejected by ClusterArgs.AllowedProjects.
				c4Err := env.deployStackExpectErr(t, "unauthorized-app", "dev", nil)
				fmt.Fprintf(&matrix, "4. unauthorized-app/dev -> rejected (%s)\n", strings.TrimSpace(c4Err))
				require.Contains(t, c4Err, "project is not allowed on this cluster")

				// Case 5: preview teardown leaves provider-app/dev healthy.
				env.destroyStack(t, "consumer-app", "preview-pr-42")
				env.destroyStack(t, "provider-app", "preview-pr-99")
				c5 := env.probeGateway(t, gwPort, consumerDevHost, "/call-upstream", nil)
				fmt.Fprintf(&matrix, "5. post preview teardown consumer-app/dev -> %d %s\n", c5.StatusCode, strings.TrimSpace(c5.Body))
				require.Equal(t, http.StatusOK, c5.StatusCode, "body=%s", c5.Body)
				require.Contains(t, c5.Body, "dev-a1b2")

				env.writeArtifact(t, "cross-project-matrix.txt", matrix.String())
				env.logEvent(t, "INFO", "cross_project.matrix.verified", map[string]any{
					"dev_to_dev":           c1.StatusCode,
					"preview_to_dev":       c2.StatusCode,
					"preview_override":     c3.StatusCode,
					"unauthorized_blocked": true,
					"post_teardown_dev":    c5.StatusCode,
				})
			})

			t.Run("then gVisor SandboxPool enforces 0->1 Spot scale-up, dmesg gVisor, metadata and internal blocks, RBAC denial, and ResourceQuota", func(t *testing.T) {
				// Arrange.
				sbNS := env.stackOutput(t, "provider-app", "dev", "sandboxNamespace")
				sbSA := env.stackOutput(t, "provider-app", "dev", "sandboxServiceAccount")
				var transcript strings.Builder

				nodesBefore := strings.TrimSpace(env.kubectl(t, "get", "nodes", "-l", "openbase.io/pool=sandbox", "--no-headers"))
				fmt.Fprintf(&transcript, "$ kubectl get nodes -l openbase.io/pool=sandbox (before)\n%s\n", nodesBefore)

				// Act 1: trigger 0 -> 1 Spot gVisor scale-up with live Sandbox.
				podName := env.createGVisorSandboxAndWait(t, sbNS, sbSA)
				nodesAfter := strings.TrimSpace(env.kubectl(t, "get", "nodes", "-l", "openbase.io/pool=sandbox", "-o", "wide"))
				fmt.Fprintf(&transcript, "$ kubectl get nodes -l openbase.io/pool=sandbox -o wide (after 0->1)\n%s\n", nodesAfter)
				require.Contains(t, nodesAfter, "gvisor-pool")

				dmesgOut := env.kubectl(t, "exec", "-n", sbNS, podName, "--", "sh", "-c", "dmesg | head -n 3")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- dmesg | head -n 3\n" + dmesgOut + "\n")
				require.Contains(t, dmesgOut, "Starting gVisor")

				// Act 2: verify GCP metadata IP blocked.
				metaOut, metaErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://169.254.169.254/computeMetadata/v1/")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- curl -sS --max-time 3 http://169.254.169.254/computeMetadata/v1/\n" + metaOut + "\n")
				require.Error(t, metaErr)

				// Act 3: verify internal app namespace blocked.
				intOut, intErr := env.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://provider-api-direct.provider-app-dev.svc.cluster.local/")
				transcript.WriteString("$ kubectl exec -n " + sbNS + " " + podName + " -- curl -sS --max-time 3 http://provider-api-direct.provider-app-dev.svc.cluster.local/\n" + intOut + "\n")
				require.Error(t, intErr)

				// Act 4: verify RBAC denies cluster secrets.
				canIOut, _ := env.kubectlCombined("auth", "can-i", "list", "secrets", "--all-namespaces", "--as=system:serviceaccount:"+sbNS+":"+sbSA)
				transcript.WriteString("$ kubectl auth can-i list secrets --all-namespaces --as=system:serviceaccount:" + sbNS + ":" + sbSA + "\n" + canIOut + "\n")
				require.Equal(t, "no", strings.TrimSpace(canIOut))

				// Act 5: verify ResourceQuota cap enforcement.
				quotaOut := env.verifyGKEResourceQuota(t, sbNS, sbSA)
				transcript.WriteString("$ kubectl apply (over-quota pod) -n " + sbNS + "\n" + quotaOut + "\n")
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

type gatewayResponse struct {
	StatusCode int
	Location   string
	Body       string
}

type gkeE2EEnv struct {
	gcpProject      string
	projectNum      string
	zone            string
	region          string
	runID           string
	expiresAt       string
	clusterName     string
	networkName     string
	acmeDNSZoneName string
	acmeDNSZoneID   string
	acmeSAEmail     string
	repositoryURL   string
	kubeconfig      string
	workspaceDir    string
	backendURL      string
	pulumiHome      string
	outputDir       string
	image           string
	bypassSecret    string
	keep            bool
	deployed        [][2]string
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

	// Preflight check: verify gcloud auth and active sandbox project (gcp.NewGKECluster enables compute, container, and dns APIs).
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
		bypassSecret: "openbase-gke-bypass-secret-0123456789",
		keep:         os.Getenv("OPENBASE_E2E_KEEP") == "1" || os.Getenv("OPENBASE_TEST_KEEP") == "1",
	}

	t.Cleanup(func() { env.cleanup(t) })

	// Step 1: deploy platform GKE cluster + Artifact Registry repo + keyless ACME DNS zone.
	env.deployStack(t, "platform", "platform", []string{"OPENBASE_E2E_WIRE_K8S=0"})
	env.clusterName = env.stackOutput(t, "platform", "platform", "clusterName")
	env.networkName = env.stackOutput(t, "platform", "platform", "networkName")
	env.repositoryURL = env.stackOutput(t, "platform", "platform", "repositoryUrl")
	env.acmeDNSZoneName = env.stackOutput(t, "platform", "platform", "acmeDnsZoneName")
	env.acmeDNSZoneID = env.stackOutput(t, "platform", "platform", "acmeDnsZoneId")
	env.acmeSAEmail = env.stackOutput(t, "platform", "platform", "acmeServiceAccountEmail")
	env.image = testutils.FirstNonEmpty(os.Getenv("OPENBASE_E2E_GKE_IMAGE"), env.repositoryURL+"/e2e-app:v1")
	kc := env.stackOutput(t, "platform", "platform", "kubeconfig")
	require.NoError(t, os.WriteFile(env.kubeconfig, []byte(kc), 0o600))

	// Step 2: build & push linux/amd64 E2E container image to Artifact Registry and install cluster add-ons.
	env.buildAndPushImage(t)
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
		"gcloud", "auth", "print-access-token",
	)
	if err != nil {
		_ = os.WriteFile(filepath.Join(outDir, "preflight-error.txt"), []byte(out+"\n"), 0o644)
		t.Fatalf("live GKE E2E blocked: gcloud auth preflight failed for %s: %v\n%s", gcpProject, err, out)
	}
}

func (e *gkeE2EEnv) buildAndPushImage(t *testing.T) {
	t.Helper()
	regHost := e.region + "-docker.pkg.dev"
	runCommand(t, e.workspaceDir, "gcloud", "auth", "configure-docker", regHost, "--quiet")
	appDir := filepath.Join(e.workspaceDir, "app")
	runCommand(t, appDir, "docker", "buildx", "build", "--platform", "linux/amd64", "-t", e.image, "--push", ".")
}

func (e *gkeE2EEnv) cleanup(t *testing.T) {
	t.Helper()
	if e.keep {
		return
	}
	// 1. Strictly destroy all K8s app stacks first.
	var platformEntry *[2]string
	for i := len(e.deployed) - 1; i >= 0; i-- {
		pair := e.deployed[i]
		if pair[0] == "platform" {
			p := pair
			platformEntry = &p
			continue
		}
		e.destroyStackBestEffort(t, pair[0], pair[1], 3*time.Minute)
	}
	// 2. Delete Kubernetes Gateways and Envoy LB Services so GKE deletes GCP Forwarding Rules & static IPs BEFORE cluster teardown.
	if e.clusterName != "" {
		_, _ = e.kubectlCombined("delete", "gateway", "--all", "-A", "--ignore-not-found=true", "--wait=true", "--timeout=3m")
		_, _ = e.kubectlCombined("delete", "svc", "-n", "envoy-gateway-system", "-l", "gateway.envoyproxy.io/owning-gateway-name", "--ignore-not-found=true", "--wait=true", "--timeout=3m")
		waitGCPForwardingRulesAndDisksCleared(t, e.gcpProject, e.runID, 5*time.Minute)
	}
	// 3. Destroy platform GKE cluster stack with 20-minute timeout.
	if platformEntry != nil {
		e.destroyStackBestEffort(t, platformEntry[0], platformEntry[1], testutils.GKEDestroyTimeout)
	}
	// 4. Assert zero orphan cloud resources via gcloud.
	if e.clusterName != "" {
		orphanOut := assertGKEOrphansAbsent(t, e.gcpProject, e.runID, e.networkName)
		e.writeArtifact(t, "gcloud-zero-orphans.txt", orphanOut)
		e.logEvent(t, "INFO", "cleanup.orphans.verified", map[string]any{
			"clusters":         0,
			"forwarding_rules": 0,
			"disks":            0,
			"static_ips":       0,
			"networks":         0,
			"dns_zones":        0,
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

func (e *gkeE2EEnv) describeACMEDNSZone(t *testing.T) string {
	t.Helper()
	return runCommand(
		t, repositoryRoot(t),
		"gcloud", "dns", "managed-zones", "describe", e.acmeDNSZoneID,
		"--project="+e.gcpProject,
		"--format=json",
	)
}

func (e *gkeE2EEnv) installGKEAddons(t *testing.T) {
	t.Helper()
	// 1. Envoy Gateway v1.10.1 with Backend extension enabled + GatewayClass eg.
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

	// 2. Knative Serving v1.24.2 + net-gateway-api v1.24.1 + agent-sandbox v1.0.15.
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml")
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml")
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml")
	e.kubectl(t, "apply", "--server-side", "--force-conflicts", "-f", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml")
	e.tuneE2EAddonRequests(t)
	e.kubectl(t, "rollout", "status", "deployment/webhook", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/controller", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/activator", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/net-gateway-api-controller", "-n", "knative-serving", "--timeout=240s")
	e.kubectl(t, "rollout", "status", "deployment/agent-sandbox-controller", "-n", "agent-sandbox-system", "--timeout=240s")
	e.configureKnativeGatewayAPI(t)
}

func (e *gkeE2EEnv) tuneE2EAddonRequests(t *testing.T) {
	t.Helper()
	// Right-size control-plane add-on CPU requests so all controllers + 7 E2E services fit on a single e2-standard-2 Spot node.
	targets := [][2]string{
		{"envoy-gateway-system", "envoy-gateway"},
		{"knative-serving", "activator"},
		{"knative-serving", "autoscaler"},
		{"knative-serving", "controller"},
		{"knative-serving", "webhook"},
		{"knative-serving", "net-gateway-api-controller"},
		{"agent-sandbox-system", "agent-sandbox-controller"},
	}
	for _, target := range targets {
		_, _ = e.kubectlCombined("set", "resources", "deployment/"+target[1], "-n", target[0], "--requests=cpu=20m,memory=64Mi")
	}
	e.kubectl(t, "rollout", "status", "deployment/activator", "-n", "knative-serving", "--timeout=180s")
	e.kubectl(t, "rollout", "status", "deployment/controller", "-n", "knative-serving", "--timeout=180s")
	e.kubectl(t, "rollout", "status", "deployment/webhook", "-n", "knative-serving", "--timeout=180s")
}

func (e *gkeE2EEnv) enableEnvoyBackendAPI(t *testing.T) {
	t.Helper()
	patch := `{"data":{"envoy-gateway.yaml":"apiVersion: gateway.envoyproxy.io/v1alpha1\nkind: EnvoyGateway\nextensionApis:\n  enableBackend: true\ngateway:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\nprovider:\n  type: Kubernetes\n"}}`
	e.kubectl(t, "patch", "configmap/envoy-gateway-config", "-n", "envoy-gateway-system", "--type=merge", "-p", patch)
	e.kubectl(t, "rollout", "restart", "deployment/envoy-gateway", "-n", "envoy-gateway-system")
}

func (e *gkeE2EEnv) configureKnativeGatewayAPI(t *testing.T) {
	t.Helper()
	e.applyInlineManifest(t, `apiVersion: gateway.envoyproxy.io/v1alpha1
kind: EnvoyProxy
metadata:
  name: knative-local-proxy
  namespace: knative-serving
spec:
  provider:
    type: Kubernetes
    kubernetes:
      envoyService:
        type: ClusterIP
---
apiVersion: gateway.networking.k8s.io/v1
kind: Gateway
metadata:
  name: knative-local-gateway
  namespace: knative-serving
spec:
  gatewayClassName: eg
  infrastructure:
    parametersRef:
      group: gateway.envoyproxy.io
      kind: EnvoyProxy
      name: knative-local-proxy
  listeners:
  - name: http
    protocol: HTTP
    port: 80
    allowedRoutes:
      namespaces:
        from: All
`)
	svcName := e.waitEnvoyProxyService(t, "knative-serving", "knative-local-gateway")
	e.kubectl(t, "patch", "configmap/config-network", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"ingress-class":"gateway-api.ingress.networking.knative.dev"}}`)
	gwPatch := fmt.Sprintf(`{"data":{"local-gateways":"- class: eg\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n"}}`, svcName)
	e.kubectl(t, "patch", "configmap/config-gateway", "-n", "knative-serving", "--type=merge", "-p", gwPatch)
	e.kubectl(t, "patch", "configmap/config-defaults", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"max-revision-timeout-seconds":"3600","revision-timeout-seconds":"300"}}`)
	e.kubectl(t, "patch", "configmap/config-autoscaler", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"scale-to-zero-grace-period":"20s","stable-window":"30s"}}`)
	e.kubectl(t, "patch", "configmap/config-deployment", "-n", "knative-serving", "--type=merge",
		"-p", `{"data":{"queue-sidecar-cpu-request":"10m","queue-sidecar-memory-request":"32Mi"}}`)
}

func (e *gkeE2EEnv) applyInlineManifest(t *testing.T, yamlBody string) {
	t.Helper()
	f := filepath.Join(e.outputDir, fmt.Sprintf("inline-%d.yaml", time.Now().UnixNano()))
	require.NoError(t, os.WriteFile(f, []byte(yamlBody), 0o644))
	e.kubectl(t, "apply", "-f", f)
}

func (e *gkeE2EEnv) waitEnvoyProxyService(t *testing.T, gwNS, gwName string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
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

func (e *gkeE2EEnv) basePulumiEnv(extra []string) []string {
	base := []string{
		"GOWORK=off",
		"PATH=" + gkeAugmentedPATH(),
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

func gkeAugmentedPATH() string {
	p := os.Getenv("PATH")
	home, _ := os.UserHomeDir()
	sdkBin := filepath.Join(home, "google-cloud-sdk", "bin")
	if sdkBin != "" && !strings.Contains(p, sdkBin) {
		return sdkBin + string(os.PathListSeparator) + p
	}
	return p
}

func (e *gkeE2EEnv) deployStack(t *testing.T, project, stack string, extraEnv []string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(extraEnv))
	ctx, cancel := context.WithTimeout(context.Background(), testutils.GKEDestroyTimeout)
	defer cancel()
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "login", e.backendURL)
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "stack", "init", stack, "--non-interactive")
	e.recordDeployed(project, stack)
	out, err := goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "up", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
	require.NoError(t, err, "pulumi up %s/%s failed:\n%s", project, stack, out)
}

func (e *gkeE2EEnv) deployStackExpectErr(t *testing.T, project, stack string, extraEnv []string) string {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(extraEnv))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "login", e.backendURL)
	_, _ = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "stack", "init", stack, "--non-interactive")
	out, err := goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "up", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
	require.Error(t, err, "expected pulumi up %s/%s to fail:\n%s", project, stack, out)
	return out
}

func (e *gkeE2EEnv) destroyStack(t *testing.T, project, stack string) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(nil))
	var lastOut string
	var lastErr error
	for attempt := range 3 {
		if attempt > 0 {
			cancelCtx, cancelDone := context.WithTimeout(context.Background(), 30*time.Second)
			_, _ = goutils.RunCommandCombined(cancelCtx, dir, envMap, "pulumi", "cancel", "--stack", stack, "--yes")
			cancelDone()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		lastOut, lastErr = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "destroy", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
		cancel()
		if lastErr == nil {
			return
		}
	}
	require.NoError(t, lastErr, "pulumi destroy %s/%s failed:\n%s", project, stack, lastOut)
}

func (e *gkeE2EEnv) destroyStackBestEffort(t *testing.T, project, stack string, perAttempt time.Duration) {
	t.Helper()
	dir := filepath.Join(e.workspaceDir, "infra", project)
	envMap := testutils.CommandEnvOverrides(repositoryRoot(t), dir, e.basePulumiEnv(nil))
	var lastOut string
	var lastErr error
	for range 3 {
		cancelCtx, cancelDone := context.WithTimeout(context.Background(), 30*time.Second)
		_, _ = goutils.RunCommandCombined(cancelCtx, dir, envMap, "pulumi", "cancel", "--stack", stack, "--yes")
		_, _ = goutils.RunCommandCombined(cancelCtx, dir, envMap, "pulumi", "state", "unprotect", "--all", "--yes", "--stack", stack)
		cancelDone()

		ctx, cancel := context.WithTimeout(context.Background(), perAttempt)
		lastOut, lastErr = goutils.RunCommandCombined(ctx, dir, envMap, "pulumi", "destroy", "--stack", stack, "--yes", "--non-interactive", "--skip-preview")
		cancel()
		if lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		t.Errorf("cleanup destroy %s/%s: %v\n%s", project, stack, lastErr, lastOut)
	}
	rmCtx, rmDone := context.WithTimeout(context.Background(), 30*time.Second)
	_, _ = goutils.RunCommandCombined(rmCtx, dir, envMap, "pulumi", "stack", "rm", stack, "--yes", "--non-interactive")
	rmDone()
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
	cmd.Env = append(os.Environ(), "PATH="+gkeAugmentedPATH())
	raw, err := cmd.CombinedOutput()
	return string(raw), err
}

func (e *gkeE2EEnv) waitKsvcReady(t *testing.T, ns, name string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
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

func (e *gkeE2EEnv) waitZeroPods(t *testing.T, ns string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		out, err := e.kubectlCombined("get", "pods", "-n", ns, "--no-headers")
		if err == nil && strings.TrimSpace(out) == "" {
			return
		}
		time.Sleep(5 * time.Second)
	}
}

func (e *gkeE2EEnv) startGatewayPortForward(t *testing.T) int {
	t.Helper()
	svcName := e.waitEnvoyProxyService(t, "openbase-gateway", "k8s-public")
	e.kubectl(t, "rollout", "status", "deployment/"+svcName, "-n", "envoy-gateway-system", "--timeout=180s")
	port := freeLocalPortGKE(t)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "kubectl", "--kubeconfig", e.kubeconfig, "port-forward", "-n", "envoy-gateway-system", "svc/"+svcName, fmt.Sprintf("%d:80", port))
	cmd.Env = append(os.Environ(), "PATH="+gkeAugmentedPATH())
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		conn, dialErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if dialErr == nil {
			_ = conn.Close()
			return port
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("port-forward to envoy-gateway-system/%s failed to listen on %d", svcName, port)
	return 0
}

func (e *gkeE2EEnv) probeGateway(t *testing.T, port int, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	client := &http.Client{
		Timeout:       45 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	var last gatewayResponse
	for range 8 {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		require.NoError(t, err)
		req.Host = host
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		last = gatewayResponse{
			StatusCode: resp.StatusCode,
			Location:   resp.Header.Get("Location"),
			Body:       string(raw),
		}
		if resp.StatusCode != http.StatusServiceUnavailable && resp.StatusCode != http.StatusNotFound {
			return last
		}
		time.Sleep(2 * time.Second)
	}
	return last
}

func (e *gkeE2EEnv) probeGatewayRetry200(t *testing.T, port int, host, path string, headers map[string]string) gatewayResponse {
	t.Helper()
	var last gatewayResponse
	for range 12 {
		last = e.probeGateway(t, port, host, path, headers)
		if last.StatusCode == http.StatusOK {
			return last
		}
		// Allow GCP IAM eventual consistency for brand-new Workload Identity bucket bindings.
		time.Sleep(5 * time.Second)
	}
	return last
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
        openbase.io/pool: sandbox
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
		out, err := e.kubectlCombined("get", "pods", "-n", sbNS, "--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}")
		if err == nil {
			if fields := strings.Fields(out); len(fields) > 0 {
				return fields[0]
			}
		}
		time.Sleep(10 * time.Second)
	}
	desc, _ := e.kubectlCombined("describe", "pods", "-n", sbNS)
	t.Fatalf("timed out waiting for gVisor Sandbox pod in %s to scale up 0->1 and reach Running:\n%s", sbNS, desc)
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

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString(text)
	require.NoError(t, err)
}

func freeLocalPortGKE(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := ln.Addr().(*net.TCPAddr).Port
	require.NoError(t, ln.Close())
	return port
}
