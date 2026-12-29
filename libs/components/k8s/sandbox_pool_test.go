package k8s_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Integration tests (live kind — label: "kind") ------------------------------

func TestSandboxPoolIntegration(t *testing.T) {
	h := requireKindHarness(t)
	ensurePlatformStack(t, h)

	t.Run("given a SandboxPool (MaxSandboxes=2) linked into a k8s.Service on live kind", func(t *testing.T) {
		// Arrange — deploy a stack provisioning SandboxPool + a linked Service + an internal target service in another namespace.
		res := h.upStack(t, "sandbox-app", "dev", func(ctx *pulumi.Context) error {
			plat, err := openbase.LookupPlatform(ctx)
			if err != nil {
				return err
			}
			cluster := k8s.LookupCluster(plat, "k8s")

			pool, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
				Cluster:       cluster,
				BaseImage:     pulumi.String(kindAppImage),
				Command:       []string{"/bin/sh", "-c", "sleep 3600"},
				MaxSandboxes:  2,
				IdleTTLSecs:   300,
				CPURequest:    "25m",
				MemoryRequest: "32Mi",
				CPULimit:      "200m",
				MemoryLimit:   "128Mi",
			})
			if err != nil {
				return err
			}
			runnerAPI, err := k8s.NewService(ctx, "runner-api", &k8s.ServiceArgs{
				Cluster:        cluster,
				Image:          pulumi.String(kindAppImage),
				Port:           8080,
				Visibility:     k8s.VisibilityPrivate,
				DisableKnative: true,
				Links:          []core.Resource{pool},
				Env: map[string]pulumi.StringInput{
					"APP_MODE":    pulumi.String("provider"),
					"APP_SERVICE": pulumi.String("runner-api"),
				},
			})
			if err != nil {
				return err
			}
			ctx.Export("sandboxNamespace", pulumi.String(pool.Namespace))
			ctx.Export("sandboxTemplateName", pool.TemplateName)
			ctx.Export("sandboxServiceAccount", pool.ServiceAccountName)
			ctx.Export("boundSandboxNs", runnerAPI.ResolvedEnv["SANDBOX_NAMESPACE"])
			ctx.Export("boundSandboxTemplate", runnerAPI.ResolvedEnv["SANDBOX_TEMPLATE_NAME"])
			ctx.Export("runnerInternalUrl", runnerAPI.InternalURL)
			return nil
		})
		h.waitDeploymentReady(t, "sandbox-app-dev", "runner-api")

		sbNS := outputStr(res.Outputs, "sandboxNamespace")
		sbSA := outputStr(res.Outputs, "sandboxServiceAccount")
		runnerURL := outputStr(res.Outputs, "runnerInternalUrl")
		var transcript strings.Builder

		t.Run("when provisioned", func(t *testing.T) {
			t.Run("then an isolated sandbox Namespace and SandboxTemplate exist", func(t *testing.T) {
				out := h.kubectl(t, "get", "ns", sbNS) + "\n" +
					h.kubectl(t, "get", "sandboxtemplate,resourcequota,networkpolicy", "-n", sbNS)
				require.Contains(t, out, sbNS)
				require.Contains(t, out, "sandbox-quota")
				require.Contains(t, out, "sandbox-isolation")
			})

			t.Run("then the linked service receives SANDBOX_NAMESPACE and SANDBOX_TEMPLATE_NAME", func(t *testing.T) {
				require.Equal(t, sbNS, outputStr(res.Outputs, "boundSandboxNs"))
				require.Equal(t, outputStr(res.Outputs, "sandboxTemplateName"), outputStr(res.Outputs, "boundSandboxTemplate"))
			})
		})

		t.Run("when a live Sandbox is created", func(t *testing.T) {
			podName := createLiveSandboxPod(t, h, sbNS, sbSA)
			t.Cleanup(func() {
				_, _ = h.kubectlCombined("delete", "sandbox", "int-smoke-01", "-n", sbNS, "--ignore-not-found=true", "--wait=true")
				_, _ = h.kubectlCombined("delete", "pod", "quota-fill-2", "-n", sbNS, "--ignore-not-found=true")
			})

			t.Run("then its pod runs under agent-sandbox-controller", func(t *testing.T) {
				sbList := h.kubectl(t, "get", "sandboxtemplate,sandbox,pods", "-n", sbNS, "-o", "wide")
				transcript.WriteString("$ kubectl get sandboxtemplate,sandbox,pods -n " + sbNS + " -o wide\n" + sbList + "\n")
				require.Contains(t, sbList, "int-smoke-01")
				require.Contains(t, sbList, "Running")
			})

			t.Run("then curling 169.254.169.254 times out under egress NetworkPolicy", func(t *testing.T) {
				out, err := h.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://169.254.169.254/computeMetadata/v1/")
				transcript.WriteString("$ curl 169.254.169.254 -> " + strings.TrimSpace(out) + "\n")
				require.Error(t, err, "expected metadata IP to time out, got: %s", out)
			})

			t.Run("then curling an internal service namespace times out under egress NetworkPolicy", func(t *testing.T) {
				out, err := h.kubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", runnerURL+"/")
				transcript.WriteString("$ curl " + runnerURL + "/ -> " + strings.TrimSpace(out) + "\n")
				require.Error(t, err, "expected internal service to time out, got: %s", out)
			})

			t.Run("then kubectl auth can-i denies listing secrets across namespaces", func(t *testing.T) {
				out, _ := h.kubectlCombined("auth", "can-i", "list", "secrets", "--all-namespaces", "--as=system:serviceaccount:"+sbNS+":"+sbSA)
				transcript.WriteString("$ kubectl auth can-i list secrets -A -> " + strings.TrimSpace(out) + "\n")
				require.Equal(t, "no", strings.TrimSpace(out))
			})

			t.Run("when creating a pod exceeding MaxSandboxes=2, then ResourceQuota rejects it as Forbidden", func(t *testing.T) {
				quotaOut := assertSandboxQuotaCap(t, h, sbNS, sbSA)
				transcript.WriteString("$ apply over-quota pod -> " + strings.TrimSpace(quotaOut) + "\n")
				require.Contains(t, quotaOut, "exceeded quota")
			})
		})

		h.writeArtifact(t, "sandbox-isolation.txt", transcript.String())
		h.logEvent(t, "INFO", "k8s.sandbox.verified", map[string]any{
			"namespace":        sbNS,
			"metadata_blocked": true,
			"internal_blocked": true,
			"rbac_secrets":     "no",
			"quota_enforced":   true,
		})
	})
}

// Unit tests (security & robustness) -----------------------------------------

func TestSandboxPoolUnit(t *testing.T) {
	t.Run("given invalid SandboxPoolArgs", func(t *testing.T) {
		t.Run("when Cluster is missing, then it fails with ErrClusterRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
					BaseImage: pulumi.String("ghcr.io/cloudvoyant/sandbox:latest"),
				})
				return err
			}, pulumi.WithMocks("premise-io", "dev", newK8sMocks()))
			require.ErrorIs(t, err, k8s.ErrClusterRequired)
		})

		t.Run("when BaseImage is missing, then it fails with ErrImageRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("premise-io", "dev", newK8sMocks()))
			require.ErrorIs(t, err, k8s.ErrImageRequired)
		})
	})

	t.Run("given GKE gVisor RuntimeClassName, NodeSelector, and Tolerations (cloud-only)", func(t *testing.T) {
		// Arrange.
		mocks := newK8sMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Org: "cloudvoyant", Kubeconfig: pulumi.String("kc")})
			if err != nil {
				return err
			}
			_, err = k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
				Cluster:          cl,
				RuntimeClassName: "gvisor",
				NodeSelector:     map[string]string{"cloud.google.com/gke-sandbox": "true"},
				Tolerations: []k8s.Toleration{
					{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
				},
				BaseImage:    pulumi.String("ghcr.io/cloudvoyant/agent-sandbox:v1"),
				MaxSandboxes: 5,
				IdleTTLSecs:  600,
			})
			return err
		}, pulumi.WithMocks("premise-io", "dev", mocks))
		require.NoError(t, err)

		tmpls := mocks.find("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate")
		require.Len(t, tmpls, 1)
		podSpec := tmpls[0].Inputs["spec"].ObjectValue()["podTemplate"].ObjectValue()["spec"].ObjectValue()

		// Assert.
		t.Run("then SandboxTemplate renders runtimeClassName gvisor", func(t *testing.T) {
			require.Equal(t, "gvisor", podSpec["runtimeClassName"].StringValue())
		})

		t.Run("then SandboxTemplate disables automountServiceAccountToken", func(t *testing.T) {
			require.False(t, podSpec["automountServiceAccountToken"].BoolValue())
		})

		t.Run("then SandboxTemplate renders the configured nodeSelector and tolerations", func(t *testing.T) {
			require.Equal(t, "true", podSpec["nodeSelector"].ObjectValue()["cloud.google.com/gke-sandbox"].StringValue())
			tols := podSpec["tolerations"].ArrayValue()
			require.Len(t, tols, 1)
			require.Equal(t, "sandbox.gke.io/runtime", tols[0].ObjectValue()["key"].StringValue())
		})
	})
}

// Private helpers ------------------------------------------------------------

func createLiveSandboxPod(t *testing.T, h *kindHarness, sbNS, sbSA string) string {
	t.Helper()
	h.applyInlineManifest(t, fmt.Sprintf(`apiVersion: agents.x-k8s.io/v1beta1
kind: Sandbox
metadata:
  name: int-smoke-01
  namespace: %s
spec:
  podTemplate:
    metadata:
      labels:
        openbase-sandbox: int-smoke-01
    spec:
      serviceAccountName: %s
      automountServiceAccountToken: false
      containers:
      - name: sandbox
        image: %s
        imagePullPolicy: Never
        command: ["/bin/sh", "-c", "sleep 3600"]
`, sbNS, sbSA, kindAppImage))
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		pod, err := h.kubectlCombined("get", "pod", "-n", sbNS, "-l", "openbase-sandbox=int-smoke-01", "-o", "jsonpath={.items[0].metadata.name}")
		pod = strings.TrimSpace(pod)
		if err == nil && pod != "" {
			phase, _ := h.kubectlCombined("get", "pod", pod, "-n", sbNS, "-o", "jsonpath={.status.phase}")
			if strings.TrimSpace(phase) == "Running" {
				return pod
			}
		}
		time.Sleep(2 * time.Second)
	}
	out, _ := h.kubectlCombined("get", "sandbox,pods", "-n", sbNS, "-o", "wide")
	t.Fatalf("Sandbox pod in %s did not reach Running:\n%s", sbNS, out)
	return ""
}

func assertSandboxQuotaCap(t *testing.T, h *kindHarness, sbNS, sbSA string) string {
	t.Helper()
	h.applyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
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
`, sbNS, sbSA, kindAppImage))
	overPath := filepath.Join(h.outputDir, "over-quota-pod.yaml")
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
`, sbNS, sbSA, kindAppImage)
	require.NoError(t, os.WriteFile(overPath, []byte(overYAML), 0o644))
	out, err := h.kubectlCombined("apply", "-f", overPath)
	require.Error(t, err, "expected over-quota pod to be rejected by ResourceQuota, got: %s", out)
	return out
}
