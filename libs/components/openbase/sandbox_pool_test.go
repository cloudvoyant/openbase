package openbase_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Integration tests (live kind — label: "kind") ------------------------------

func TestSandboxPoolIntegration(t *testing.T) {
	h := testutils.RequireKind(t)
	ensurePlatformStack(t, h)

	t.Run("given a SandboxPool (MaxSandboxes=2) linked into an openbase.Service on live kind", func(t *testing.T) {
		// Arrange — deploy a stack provisioning SandboxPool + a linked Service.
		res := h.UpStack(t, "sandbox-app", "dev", func(ctx *pulumi.Context) error {
			plat, err := openbase.LookupPlatform(ctx)
			if err != nil {
				return err
			}
			cluster := openbase.LookupManagedCluster(plat, "k8s")

			pool, err := openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
				Cluster:      cluster,
				BaseImage:    pulumi.String(testutils.KindAppImage),
				Command:      []string{"/bin/sh", "-c", "sleep 3600"},
				MaxSandboxes: 2,
				IdleTTLSecs:  300,
				Resources: &openbase.ResourceLimits{
					CPURequest:    "25m",
					MemoryRequest: "32Mi",
					CPULimit:      "200m",
					MemoryLimit:   "128Mi",
				},
			})
			if err != nil {
				return err
			}
			runnerAPI, err := openbase.NewService(ctx, "runner-api", &openbase.ServiceArgs{
				Cluster:        cluster,
				Image:          pulumi.String(testutils.KindAppImage),
				Port:           8080,
				Visibility:     openbase.VisibilityPrivate,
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
		h.WaitDeploymentReady(t, "sandbox-app-dev", "runner-api")

		sbNS := testutils.OutputStr(res.Outputs, "sandboxNamespace")
		sbSA := testutils.OutputStr(res.Outputs, "sandboxServiceAccount")
		runnerURL := testutils.OutputStr(res.Outputs, "runnerInternalUrl")
		var transcript strings.Builder

		t.Run("when provisioned", func(t *testing.T) {
			t.Run("then an isolated sandbox Namespace and SandboxTemplate exist", func(t *testing.T) {
				out := h.Kubectl(t, "get", "ns", sbNS) + "\n" +
					h.Kubectl(t, "get", "sandboxtemplate,resourcequota,networkpolicy", "-n", sbNS)
				require.Contains(t, out, sbNS)
				require.Contains(t, out, "sandbox-quota")
				require.Contains(t, out, "sandbox-isolation")
			})

			t.Run("then the linked service receives SANDBOX_NAMESPACE and SANDBOX_TEMPLATE_NAME", func(t *testing.T) {
				require.Equal(t, sbNS, testutils.OutputStr(res.Outputs, "boundSandboxNs"))
				require.Equal(t, testutils.OutputStr(res.Outputs, "sandboxTemplateName"), testutils.OutputStr(res.Outputs, "boundSandboxTemplate"))
			})
		})

		t.Run("when a live Sandbox is created", func(t *testing.T) {
			podName := createLiveSandboxPod(t, h, sbNS, sbSA)
			t.Cleanup(func() {
				_, _ = h.KubectlCombined("delete", "sandbox", "int-smoke-01", "-n", sbNS, "--ignore-not-found=true", "--wait=true")
				_, _ = h.KubectlCombined("delete", "pod", "quota-fill-2", "-n", sbNS, "--ignore-not-found=true")
			})

			t.Run("then its pod runs under agent-sandbox-controller", func(t *testing.T) {
				sbList := h.Kubectl(t, "get", "sandboxtemplate,sandbox,pods", "-n", sbNS, "-o", "wide")
				transcript.WriteString("$ kubectl get sandboxtemplate,sandbox,pods -n " + sbNS + " -o wide\n" + sbList + "\n")
				require.Contains(t, sbList, "int-smoke-01")
				require.Contains(t, sbList, "Running")
			})

			t.Run("then curling 169.254.169.254 times out under egress NetworkPolicy", func(t *testing.T) {
				out, err := h.KubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", "http://169.254.169.254/computeMetadata/v1/")
				transcript.WriteString("$ curl 169.254.169.254 -> " + strings.TrimSpace(out) + "\n")
				require.Error(t, err, "expected metadata IP to time out, got: %s", out)
			})

			t.Run("then curling an internal service namespace times out under egress NetworkPolicy", func(t *testing.T) {
				out, err := h.KubectlCombined("exec", "-n", sbNS, podName, "--", "curl", "-sS", "--max-time", "3", runnerURL+"/")
				transcript.WriteString("$ curl " + runnerURL + "/ -> " + strings.TrimSpace(out) + "\n")
				require.Error(t, err, "expected internal service to time out, got: %s", out)
			})

			t.Run("then kubectl auth can-i denies listing secrets across namespaces", func(t *testing.T) {
				out, _ := h.KubectlCombined("auth", "can-i", "list", "secrets", "--all-namespaces", "--as=system:serviceaccount:"+sbNS+":"+sbSA)
				transcript.WriteString("$ kubectl auth can-i list secrets -A -> " + strings.TrimSpace(out) + "\n")
				require.Equal(t, "no", strings.TrimSpace(out))
			})

			t.Run("when creating a pod exceeding MaxSandboxes=2, then ResourceQuota rejects it as Forbidden", func(t *testing.T) {
				quotaOut := assertSandboxQuotaCap(t, h, sbNS, sbSA)
				transcript.WriteString("$ apply over-quota pod -> " + strings.TrimSpace(quotaOut) + "\n")
				require.Contains(t, quotaOut, "exceeded quota")
			})
		})

		h.WriteArtifact(t, "sandbox-isolation.txt", transcript.String())
		h.LogEvent(t, "INFO", "k8s.sandbox.verified", map[string]any{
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
	t.Run("given openbase.NewSandboxPool with automatic cluster placement", func(t *testing.T) {
		t.Run("when Cluster is omitted on a platform with Default: true, then SandboxPool provisions namespace, quota, network policy, and SandboxTemplate cleanly", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			tmplCh := make(chan string, 1)
			var hasSandboxTemplate bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				pool, err := openbase.NewSandboxPool(ctx, "agents", &openbase.SandboxPoolArgs{
					BaseImage:        pulumi.String("ghcr.io/cloudvoyant/agent:v1"),
					RuntimeClassName: "gvisor",
					MaxSandboxes:     5,
					Env: map[string]pulumi.StringInput{
						"MISE_YES":                  pulumi.String("1"),
						"MISE_TRUSTED_CONFIG_PATHS": pulumi.String("/workspace"),
					},
					Resources: &openbase.ResourceLimits{
						EphemeralStorageRequest: "2Gi",
						EphemeralStorageLimit:   "10Gi",
					},
				})
				if err != nil {
					return err
				}
				hasSandboxTemplate = pool.SandboxTemplate != nil
				pool.TemplateName.ApplyT(func(v string) string { tmplCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasSandboxTemplate)
			require.Equal(t, "difflab-io-dev-agents", <-tmplCh)
			require.Equal(t, 1, mocks.count("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate"))
			require.Equal(t, 1, mocks.count("kubernetes:networking.k8s.io/v1:NetworkPolicy"))
		})
	})

	t.Run("given invalid SandboxPoolArgs", func(t *testing.T) {
		t.Run("when BaseImage is missing, then it fails with ErrImageRequired", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kc")),
					SkipAddons: true,
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("premise-io", "dev", testutils.NewPulumiMocks()))
			require.ErrorIs(t, err, openbase.ErrImageRequired)
		})
	})

	t.Run("given isolated RuntimeClassName, NodeSelector, and Tolerations", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "cloudvoyant",
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				SkipAddons: true,
			})
			if err != nil {
				return err
			}
			_, err = openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
				Cluster:          cl,
				RuntimeClassName: "gvisor",
				NodeSelector:     map[string]string{"sandbox-runtime": "gvisor"},
				Tolerations: []openbase.Toleration{
					{Key: "sandbox-runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
				},
				BaseImage:    pulumi.String("ghcr.io/cloudvoyant/agent-sandbox:v1"),
				MaxSandboxes: 5,
				IdleTTLSecs:  600,
			})
			return err
		}, pulumi.WithMocks("premise-io", "dev", mocks))
		require.NoError(t, err)

		tmpls := mocks.Find("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate")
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
			require.Equal(t, "gvisor", podSpec["nodeSelector"].ObjectValue()["sandbox-runtime"].StringValue())
			tols := podSpec["tolerations"].ArrayValue()
			require.Len(t, tols, 1)
			require.Equal(t, "sandbox-runtime", tols[0].ObjectValue()["key"].StringValue())
		})

		t.Run("then SandboxTemplate and LimitRange apply sandbox-sized CPU and memory defaults when Resources is omitted", func(t *testing.T) {
			containers := podSpec["containers"].ArrayValue()
			require.Len(t, containers, 1)
			resources := containers[0].ObjectValue()["resources"].ObjectValue()
			reqs := resources["requests"].ObjectValue()
			lims := resources["limits"].ObjectValue()
			require.Equal(t, openbase.DefaultSandboxCPURequest, reqs["cpu"].StringValue())
			require.Equal(t, openbase.DefaultSandboxMemoryRequest, reqs["memory"].StringValue())
			require.Equal(t, openbase.DefaultSandboxCPULimit, lims["cpu"].StringValue())
			require.Equal(t, openbase.DefaultSandboxMemoryLimit, lims["memory"].StringValue())
		})

		t.Run("then sandbox-isolation NetworkPolicy allows GKE NodeLocal DNSCache on port 53 and public Envoy Gateway hairpin NAT on TCP 10443/443 while blocking 169.254.0.0/16 on general egress", func(t *testing.T) {
			nps := mocks.Find("kubernetes:networking.k8s.io/v1:NetworkPolicy")
			require.Len(t, nps, 1)
			egress := nps[0].Inputs["spec"].ObjectValue()["egress"].ArrayValue()
			require.Len(t, egress, 3)

			dnsRule := egress[0].ObjectValue()
			dnsPorts := dnsRule["ports"].ArrayValue()
			require.Len(t, dnsPorts, 2)
			for _, p := range dnsPorts {
				require.Equal(t, float64(53), p.ObjectValue()["port"].NumberValue())
			}
			var hasKubeDNS, hasNodeLocalDNS, hasNodeLocalIP bool
			for _, peerVal := range dnsRule["to"].ArrayValue() {
				peer := peerVal.ObjectValue()
				if ps, ok := peer["podSelector"]; ok && ps.IsObject() {
					app := ps.ObjectValue()["matchLabels"].ObjectValue()["k8s-app"].StringValue()
					if app == "kube-dns" {
						hasKubeDNS = true
					}
					if app == "node-local-dns" {
						hasNodeLocalDNS = true
					}
				}
				if ipb, ok := peer["ipBlock"]; ok && ipb.IsObject() && ipb.ObjectValue()["cidr"].StringValue() == "169.254.20.10/32" {
					hasNodeLocalIP = true
				}
			}
			require.True(t, hasKubeDNS, "expected kube-dns podSelector on port-53 rule")
			require.True(t, hasNodeLocalDNS, "expected node-local-dns podSelector on port-53 rule")
			require.True(t, hasNodeLocalIP, "expected 169.254.20.10/32 ipBlock on port-53 rule")

			gwRule := egress[1].ObjectValue()
			gwPeer := gwRule["to"].ArrayValue()[0].ObjectValue()
			require.Equal(t, "envoy-gateway-system", gwPeer["namespaceSelector"].ObjectValue()["matchLabels"].ObjectValue()["kubernetes.io/metadata.name"].StringValue())
			gwPodLabels := gwPeer["podSelector"].ObjectValue()["matchLabels"].ObjectValue()
			require.Equal(t, openbase.DefaultGatewayNamespace, gwPodLabels["gateway.envoyproxy.io/owning-gateway-namespace"].StringValue())
			require.Equal(t, "k8s-public", gwPodLabels["gateway.envoyproxy.io/owning-gateway-name"].StringValue())
			gwPorts := gwRule["ports"].ArrayValue()
			require.Len(t, gwPorts, 2)
			var gotPorts []float64
			for _, p := range gwPorts {
				require.Equal(t, "TCP", p.ObjectValue()["protocol"].StringValue())
				gotPorts = append(gotPorts, p.ObjectValue()["port"].NumberValue())
			}
			require.ElementsMatch(t, []float64{10443, 443}, gotPorts)

			genRule := egress[2].ObjectValue()
			_, hasGenPorts := genRule["ports"]
			require.False(t, hasGenPorts)
			excepts := genRule["to"].ArrayValue()[0].ObjectValue()["ipBlock"].ObjectValue()["except"].ArrayValue()
			var blockedLinkLocal bool
			for _, ex := range excepts {
				if ex.StringValue() == "169.254.0.0/16" {
					blockedLinkLocal = true
				}
			}
			require.True(t, blockedLinkLocal, "expected 169.254.0.0/16 (including 169.254.169.254 IMDS) blocked on general egress")
		})
	})

	t.Run("given SandboxPoolArgs with mise Env bindings and ephemeral-storage bounds", func(t *testing.T) {
		// Arrange.
		mocks := testutils.NewPulumiMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:        "cloudvoyant",
				Target:     openbase.Kubeconfig(pulumi.String("kc")),
				SkipAddons: true,
			})
			if err != nil {
				return err
			}
			_, err = openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
				Cluster:   cl,
				BaseImage: pulumi.String("us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry/difflab-sandbox-runner:latest"),
				Env: map[string]pulumi.StringInput{
					"MISE_YES":                  pulumi.String("1"),
					"MISE_TRUSTED_CONFIG_PATHS": pulumi.String("/workspace"),
				},
				Resources: &openbase.ResourceLimits{
					CPURequest:              "500m",
					MemoryRequest:           "1Gi",
					CPULimit:                "2",
					MemoryLimit:             "4Gi",
					EphemeralStorageRequest: "2Gi",
					EphemeralStorageLimit:   "10Gi",
				},
			})
			return err
		}, pulumi.WithMocks("difflab-io", "dev", mocks))
		require.NoError(t, err)

		tmpls := mocks.Find("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate")
		require.Len(t, tmpls, 1)
		containers := tmpls[0].Inputs["spec"].ObjectValue()["podTemplate"].ObjectValue()["spec"].ObjectValue()["containers"].ArrayValue()
		require.Len(t, containers, 1)
		container := containers[0].ObjectValue()
		envList := container["env"].ArrayValue()
		resources := container["resources"].ObjectValue()

		lrs := mocks.Find("kubernetes:core/v1:LimitRange")
		require.Len(t, lrs, 1)
		lrLimits := lrs[0].Inputs["spec"].ObjectValue()["limits"].ArrayValue()[0].ObjectValue()

		// Assert.
		t.Run("then SandboxTemplate renders sorted Env entries for mise bootstrapping", func(t *testing.T) {
			require.Len(t, envList, 2)
			require.Equal(t, "MISE_TRUSTED_CONFIG_PATHS", envList[0].ObjectValue()["name"].StringValue())
			require.Equal(t, "/workspace", envList[0].ObjectValue()["value"].StringValue())
			require.Equal(t, "MISE_YES", envList[1].ObjectValue()["name"].StringValue())
			require.Equal(t, "1", envList[1].ObjectValue()["value"].StringValue())
		})

		t.Run("then SandboxTemplate and LimitRange include ephemeral-storage requests and limits", func(t *testing.T) {
			require.Equal(t, "2Gi", resources["requests"].ObjectValue()["ephemeral-storage"].StringValue())
			require.Equal(t, "10Gi", resources["limits"].ObjectValue()["ephemeral-storage"].StringValue())
			require.Equal(t, "2Gi", lrLimits["defaultRequest"].ObjectValue()["ephemeral-storage"].StringValue())
			require.Equal(t, "10Gi", lrLimits["default"].ObjectValue()["ephemeral-storage"].StringValue())
		})
	})
}

// Private helpers ------------------------------------------------------------

func createLiveSandboxPod(t *testing.T, h *testutils.KindHarness, sbNS, sbSA string) string {
	t.Helper()
	h.ApplyInlineManifest(t, fmt.Sprintf(`apiVersion: agents.x-k8s.io/v1beta1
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
`, sbNS, sbSA, testutils.KindAppImage))
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		pod, err := h.KubectlCombined("get", "pod", "-n", sbNS, "-l", "openbase-sandbox=int-smoke-01", "-o", "jsonpath={.items[0].metadata.name}")
		pod = strings.TrimSpace(pod)
		if err == nil && pod != "" {
			phase, _ := h.KubectlCombined("get", "pod", pod, "-n", sbNS, "-o", "jsonpath={.status.phase}")
			if strings.TrimSpace(phase) == "Running" {
				return pod
			}
		}
		time.Sleep(2 * time.Second)
	}
	out, _ := h.KubectlCombined("get", "sandbox,pods", "-n", sbNS, "-o", "wide")
	t.Fatalf("Sandbox pod in %s did not reach Running:\n%s", sbNS, out)
	return ""
}

func assertSandboxQuotaCap(t *testing.T, h *testutils.KindHarness, sbNS, sbSA string) string {
	t.Helper()
	h.ApplyInlineManifest(t, fmt.Sprintf(`apiVersion: v1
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
`, sbNS, sbSA, testutils.KindAppImage))
	overPath := h.WriteTempManifest(t, "over-quota-pod.yaml", fmt.Sprintf(`apiVersion: v1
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
`, sbNS, sbSA, testutils.KindAppImage))
	out, err := h.KubectlCombined("apply", "-f", overPath)
	require.Error(t, err, "expected over-quota pod to be rejected by ResourceQuota, got: %s", out)
	return out
}
