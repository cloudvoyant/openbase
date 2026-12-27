package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

// Public API -----------------------------------------------------------------

// DefaultKindClusterName is the default local kind cluster name managed by `based k8s`.
const DefaultKindClusterName = "openbase-local"

// K8sClusterStatus summarizes cluster health returned by `based k8s status`.
type K8sClusterStatus struct {
	Target          string              `json:"target"`
	NodesReady      int                 `json:"nodesReady"`
	NodesTotal      int                 `json:"nodesTotal"`
	GatewayClass    string              `json:"gatewayClass"`
	GatewayAccepted bool                `json:"gatewayAccepted"`
	Gateways        []K8sGatewaySummary `json:"gateways"`
	EnvoyGateway    string              `json:"envoyGateway"`
	KnativeServing  string              `json:"knativeServing"`
	AgentSandbox    string              `json:"agentSandbox"`
}

// K8sGatewaySummary represents one Gateway API Gateway resource in the cluster.
type K8sGatewaySummary struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	ClassName  string `json:"className"`
	Address    string `json:"address,omitempty"`
	Programmed bool   `json:"programmed"`
}

// ErrConflictingClusterFlags reports passing both --local and --platform.
var ErrConflictingClusterFlags = errors.New("based: pass either --local or --platform, not both")

// Private helpers ------------------------------------------------------------

const (
	calicoManifestURL          = "https://raw.githubusercontent.com/projectcalico/calico/v3.29.3/manifests/calico.yaml"
	envoyGatewayManifestURL    = "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml"
	knativeCRDsManifestURL     = "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml"
	knativeCoreManifestURL     = "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml"
	knativeNetGatewayAPIURL    = "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml"
	agentSandboxManifestURL    = "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml"
	defaultGatewayClassYAML    = "apiVersion: gateway.networking.k8s.io/v1\nkind: GatewayClass\nmetadata:\n  name: eg\nspec:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\n---\napiVersion: v1\nkind: Namespace\nmetadata:\n  name: openbase-gateway\n"
	knativeLocalGatewayYAML    = "apiVersion: gateway.networking.k8s.io/v1\nkind: Gateway\nmetadata:\n  name: knative-local-gateway\n  namespace: knative-serving\nspec:\n  gatewayClassName: eg\n  listeners:\n  - name: http\n    protocol: HTTP\n    port: 80\n    allowedRoutes:\n      namespaces:\n        from: All\n"
	kindCalicoConfigYAML       = "kind: Cluster\napiVersion: kind.x-k8s.io/v1alpha4\nnetworking:\n  disableDefaultCNI: true\n  podSubnet: 192.168.0.0/16\nnodes:\n- role: control-plane\n"
	envoyBackendConfigMapPatch = `{"data":{"envoy-gateway.yaml":"apiVersion: gateway.envoyproxy.io/v1alpha1\nkind: EnvoyGateway\nextensionApis:\n  enableBackend: true\ngateway:\n  controllerName: gateway.envoyproxy.io/gatewayclass-controller\nprovider:\n  type: Kubernetes\n"}}`
)

type k8sUpFlags struct {
	name         string
	calico       bool
	knative      bool
	agentSandbox bool
	all          bool
	kubeconfig   string
}

type k8sTargetFlags struct {
	name     string
	local    bool
	platform bool
	cluster  string
}

func newK8sCommand(opts *CLIOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "k8s",
		Short: "Manage local kind clusters and inspect Kubernetes platform state",
	}
	cmd.AddCommand(
		newK8sUpCommand(opts),
		newK8sDownCommand(opts),
		newK8sStatusCommand(opts),
		newK8sKubeconfigCommand(opts),
	)
	return cmd
}

func newK8sUpCommand(opts *CLIOptions) *cobra.Command {
	var f k8sUpFlags
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start a local kind cluster pre-wired with Envoy Gateway and optional OpenBase add-ons",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runK8sUp(cmd, opts, f)
		},
	}
	cmd.Flags().StringVar(&f.name, "name", DefaultKindClusterName, "Local kind cluster name")
	cmd.Flags().BoolVar(&f.calico, "calico", false, "Install Calico CNI for real NetworkPolicy enforcement")
	cmd.Flags().BoolVar(&f.knative, "knative", false, "Install Knative Serving + net-gateway-api wired to Envoy Gateway")
	cmd.Flags().BoolVar(&f.agentSandbox, "agent-sandbox", false, "Install kubernetes-sigs/agent-sandbox controller")
	cmd.Flags().BoolVar(&f.all, "all", false, "Install Calico, Knative Serving, and agent-sandbox alongside Envoy Gateway")
	cmd.Flags().StringVar(&f.kubeconfig, "kubeconfig", "", "Optional file path to write the kind kubeconfig")
	return cmd
}

func newK8sDownCommand(opts *CLIOptions) *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "down",
		Short: "Delete the local kind cluster",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := opts.runner().Run(cmd.Context(), ExecSpec{
				Name: "kind",
				Args: []string{"delete", "cluster", "--name", name},
			}); err != nil {
				return err
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "Deleted local kind cluster %q.\n", name)
			return err
		},
	}
	cmd.Flags().StringVar(&name, "name", DefaultKindClusterName, "Local kind cluster name")
	return cmd
}

func newK8sStatusCommand(opts *CLIOptions) *cobra.Command {
	var f k8sTargetFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect Kubernetes node, Gateway API, and OpenBase controller readiness",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runK8sStatus(cmd, opts, f, asJSON)
		},
	}
	addK8sTargetFlags(cmd, &f)
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output cluster status as JSON")
	return cmd
}

func newK8sKubeconfigCommand(opts *CLIOptions) *cobra.Command {
	var f k8sTargetFlags
	var writePath string
	cmd := &cobra.Command{
		Use:   "kubeconfig",
		Short: "Print or write kubeconfig from the local kind cluster or platform openbaseManifest",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runK8sKubeconfig(cmd, opts, f, writePath)
		},
	}
	addK8sTargetFlags(cmd, &f)
	cmd.Flags().StringVar(&writePath, "write", "", "Write kubeconfig to file (0600) instead of stdout")
	return cmd
}

func addK8sTargetFlags(cmd *cobra.Command, f *k8sTargetFlags) {
	cmd.Flags().StringVar(&f.name, "name", DefaultKindClusterName, "Local kind cluster name")
	cmd.Flags().BoolVar(&f.local, "local", false, "Target local kind cluster (default)")
	cmd.Flags().BoolVar(&f.platform, "platform", false, "Target platform k8s.Cluster from openbaseManifest")
	cmd.Flags().StringVar(&f.cluster, "cluster", "", "Platform cluster alias when multiple clusters exist")
}

func runK8sUp(cmd *cobra.Command, opts *CLIOptions, f k8sUpFlags) error {
	ctx := cmd.Context()
	if f.all {
		f.calico, f.knative, f.agentSandbox = true, true, true
	}
	created, err := ensureKindCluster(ctx, opts, f)
	if err != nil {
		return err
	}
	if created {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Created kind cluster %q.\n", f.name)
	} else {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Reusing existing kind cluster %q.\n", f.name)
	}
	kcPath, cleanup, err := resolveKindKubeconfigFile(ctx, opts, f.name, f.kubeconfig)
	if err != nil {
		return err
	}
	defer cleanup()
	if err := installKindAddons(ctx, cmd.OutOrStdout(), opts, kcPath, f); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Cluster %q is ready (GatewayClass: eg, namespace: openbase-gateway).\n", f.name)
	return err
}

func ensureKindCluster(ctx context.Context, opts *CLIOptions, f k8sUpFlags) (bool, error) {
	out, err := opts.runner().Run(ctx, ExecSpec{Name: "kind", Args: []string{"get", "clusters"}})
	if err == nil && slicesContainsLine(out, f.name) {
		return false, nil
	}
	args := []string{"create", "cluster", "--name", f.name}
	if f.kubeconfig != "" {
		args = append(args, "--kubeconfig", f.kubeconfig)
	}
	if f.calico {
		cfgPath, cleanup, err := writeTempFile("based-kind-cfg-*.yaml", kindCalicoConfigYAML)
		if err != nil {
			return false, err
		}
		defer cleanup()
		args = append(args, "--config", cfgPath)
	}
	if _, err := opts.runner().Run(ctx, ExecSpec{Name: "kind", Args: args}); err != nil {
		return false, err
	}
	return true, nil
}

func installKindAddons(ctx context.Context, w io.Writer, opts *CLIOptions, kcPath string, f k8sUpFlags) error {
	if f.calico {
		if err := installCalico(ctx, w, opts, kcPath); err != nil {
			return err
		}
	}
	if err := installEnvoyGateway(ctx, w, opts, kcPath); err != nil {
		return err
	}
	if f.knative {
		if err := installKnativeServing(ctx, w, opts, kcPath); err != nil {
			return err
		}
	}
	if f.agentSandbox {
		if err := installAgentSandbox(ctx, w, opts, kcPath); err != nil {
			return err
		}
	}
	return nil
}

func installCalico(ctx context.Context, w io.Writer, opts *CLIOptions, kcPath string) error {
	_, _ = fmt.Fprintln(w, "Installing Calico CNI...")
	if err := runKubectl(ctx, opts, kcPath, "apply", "-f", calicoManifestURL); err != nil {
		return err
	}
	if err := runKubectl(ctx, opts, kcPath, "rollout", "status", "daemonset/calico-node", "-n", "kube-system", "--timeout=240s"); err != nil {
		return err
	}
	return runKubectl(ctx, opts, kcPath, "rollout", "status", "deployment/coredns", "-n", "kube-system", "--timeout=180s")
}

func installEnvoyGateway(ctx context.Context, w io.Writer, opts *CLIOptions, kcPath string) error {
	_, _ = fmt.Fprintln(w, "Installing Envoy Gateway (GatewayClass: eg)...")
	if err := runKubectl(ctx, opts, kcPath, "apply", "--server-side", "--force-conflicts", "-f", envoyGatewayManifestURL); err != nil {
		return err
	}
	if err := runKubectl(ctx, opts, kcPath, "patch", "configmap/envoy-gateway-config", "-n", "envoy-gateway-system",
		"--type=merge", "-p", envoyBackendConfigMapPatch); err != nil {
		return err
	}
	if err := runKubectl(ctx, opts, kcPath, "rollout", "restart", "deployment/envoy-gateway", "-n", "envoy-gateway-system"); err != nil {
		return err
	}
	if err := runKubectl(ctx, opts, kcPath, "rollout", "status", "deployment/envoy-gateway", "-n", "envoy-gateway-system", "--timeout=240s"); err != nil {
		return err
	}
	return applyKubectlStdin(ctx, opts, kcPath, defaultGatewayClassYAML)
}

func installKnativeServing(ctx context.Context, w io.Writer, opts *CLIOptions, kcPath string) error {
	_, _ = fmt.Fprintln(w, "Installing Knative Serving + net-gateway-api...")
	for _, url := range []string{knativeCRDsManifestURL, knativeCoreManifestURL, knativeNetGatewayAPIURL} {
		if err := runKubectl(ctx, opts, kcPath, "apply", "--server-side", "--force-conflicts", "-f", url); err != nil {
			return err
		}
	}
	if err := applyKubectlStdin(ctx, opts, kcPath, knativeLocalGatewayYAML); err != nil {
		return err
	}
	svcName, err := waitForEnvoyProxyService(ctx, opts, kcPath, "knative-serving", "knative-local-gateway")
	if err != nil {
		return err
	}
	gwPatch := fmt.Sprintf(`{"data":{"local-gateways":"- class: eg\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n"}}`, svcName)
	patches := [][2]string{
		{"configmap/config-network", `{"data":{"ingress-class":"gateway-api.ingress.networking.knative.dev"}}`},
		{"configmap/config-gateway", gwPatch},
		{"configmap/config-defaults", `{"data":{"max-revision-timeout-seconds":"3600","revision-timeout-seconds":"300"}}`},
	}
	for _, p := range patches {
		if err := runKubectl(ctx, opts, kcPath, "patch", p[0], "-n", "knative-serving", "--type=merge", "-p", p[1]); err != nil {
			return err
		}
	}
	for _, dep := range []string{"deployment/controller", "deployment/activator", "deployment/net-gateway-api-controller"} {
		if err := runKubectl(ctx, opts, kcPath, "rollout", "status", dep, "-n", "knative-serving", "--timeout=240s"); err != nil {
			return err
		}
	}
	return nil
}

func installAgentSandbox(ctx context.Context, w io.Writer, opts *CLIOptions, kcPath string) error {
	_, _ = fmt.Fprintln(w, "Installing kubernetes-sigs/agent-sandbox...")
	if err := runKubectl(ctx, opts, kcPath, "apply", "--server-side", "--force-conflicts", "-f", agentSandboxManifestURL); err != nil {
		return err
	}
	return runKubectl(ctx, opts, kcPath, "rollout", "status", "deployment/agent-sandbox-controller", "-n", "agent-sandbox-system", "--timeout=240s")
}

func waitForEnvoyProxyService(ctx context.Context, opts *CLIOptions, kcPath, gwNS, gwName string) (string, error) {
	selector := fmt.Sprintf("gateway.envoyproxy.io/owning-gateway-namespace=%s,gateway.envoyproxy.io/owning-gateway-name=%s", gwNS, gwName)
	deadline := time.Now().Add(2 * time.Minute)
	for {
		out, err := opts.runner().Run(ctx, ExecSpec{
			Name: "kubectl",
			Args: buildKubectlArgs(kcPath, "get", "svc", "-n", "envoy-gateway-system", "-l", selector, "-o", "jsonpath={.items[0].metadata.name}"),
		})
		if err == nil && strings.TrimSpace(out) != "" {
			return strings.TrimSpace(out), nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", fmt.Errorf("timed out waiting for Envoy proxy Service for %s/%s", gwNS, gwName)
		}
		time.Sleep(2 * time.Second)
	}
}

func runK8sKubeconfig(cmd *cobra.Command, opts *CLIOptions, f k8sTargetFlags, writePath string) error {
	raw, _, err := fetchTargetKubeconfig(cmd.Context(), opts, f)
	if err != nil {
		return err
	}
	if writePath != "" {
		if err := os.WriteFile(writePath, []byte(raw), 0o600); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote kubeconfig to %s\n", writePath)
		return err
	}
	_, err = io.WriteString(cmd.OutOrStdout(), raw)
	return err
}

func runK8sStatus(cmd *cobra.Command, opts *CLIOptions, f k8sTargetFlags, asJSON bool) error {
	rawKC, targetLabel, err := fetchTargetKubeconfig(cmd.Context(), opts, f)
	if err != nil {
		return err
	}
	kcPath, cleanup, err := writeTempKubeconfig(rawKC)
	if err != nil {
		return err
	}
	defer cleanup()
	status := collectK8sStatus(cmd.Context(), opts, kcPath, targetLabel)
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), status)
	}
	return renderK8sStatus(cmd.OutOrStdout(), status)
}

func fetchTargetKubeconfig(ctx context.Context, opts *CLIOptions, f k8sTargetFlags) (string, string, error) {
	if f.local && f.platform {
		return "", "", ErrConflictingClusterFlags
	}
	if f.platform {
		cluster, err := opts.resolvePlatformCluster(ctx, f.cluster, "")
		if err != nil {
			return "", "", err
		}
		raw := strings.TrimSpace(cluster.Attributes["kubeconfig"])
		if raw == "" {
			return "", "", fmt.Errorf("%w: kubeconfig attribute is empty on platform cluster %q", ErrAttributeNotFound, cluster.Name)
		}
		return raw + "\n", "platform:" + cluster.Name, nil
	}
	out, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kind",
		Args: []string{"get", "kubeconfig", "--name", f.name},
	})
	if err != nil {
		return "", "", fmt.Errorf("fetch local kind kubeconfig for %q: %w", f.name, err)
	}
	return out, "kind:" + f.name, nil
}

func resolveKindKubeconfigFile(ctx context.Context, opts *CLIOptions, name, explicitPath string) (string, func(), error) {
	if explicitPath != "" {
		return explicitPath, func() {}, nil
	}
	raw, err := opts.runner().Run(ctx, ExecSpec{Name: "kind", Args: []string{"get", "kubeconfig", "--name", name}})
	if err != nil {
		return "", func() {}, err
	}
	return writeTempKubeconfig(raw)
}

func collectK8sStatus(ctx context.Context, opts *CLIOptions, kcPath, targetLabel string) K8sClusterStatus {
	status := K8sClusterStatus{
		Target:         targetLabel,
		GatewayClass:   "eg",
		EnvoyGateway:   checkDeploymentReady(ctx, opts, kcPath, "envoy-gateway-system", "envoy-gateway"),
		KnativeServing: checkDeploymentReady(ctx, opts, kcPath, "knative-serving", "controller"),
		AgentSandbox:   checkDeploymentReady(ctx, opts, kcPath, "agent-sandbox-system", "agent-sandbox-controller"),
	}
	status.NodesReady, status.NodesTotal = checkNodesReady(ctx, opts, kcPath)
	status.GatewayAccepted = checkGatewayClassAccepted(ctx, opts, kcPath, "eg")
	status.Gateways = listClusterGateways(ctx, opts, kcPath)
	return status
}

func checkNodesReady(ctx context.Context, opts *CLIOptions, kcPath string) (int, int) {
	out, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, "get", "nodes", "-o", "json"),
	})
	if err != nil {
		return 0, 0
	}
	var payload struct {
		Items []struct {
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return 0, 0
	}
	ready := 0
	for _, n := range payload.Items {
		for _, c := range n.Status.Conditions {
			if c.Type == "Ready" && c.Status == "True" {
				ready++
				break
			}
		}
	}
	return ready, len(payload.Items)
}

func checkGatewayClassAccepted(ctx context.Context, opts *CLIOptions, kcPath, className string) bool {
	out, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, "get", "gatewayclass", className, "-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"),
	})
	return err == nil && strings.TrimSpace(out) == "True"
}

func checkDeploymentReady(ctx context.Context, opts *CLIOptions, kcPath, namespace, name string) string {
	out, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, "get", "deployment", name, "-n", namespace, "-o", "jsonpath={.status.readyReplicas}/{.spec.replicas}"),
	})
	if err != nil {
		return "not-installed"
	}
	parts := strings.Split(strings.TrimSpace(out), "/")
	if len(parts) == 2 && parts[0] != "" && parts[0] != "0" && parts[0] == parts[1] {
		return fmt.Sprintf("ready (%s)", strings.TrimSpace(out))
	}
	return fmt.Sprintf("not-ready (%s)", strings.TrimSpace(out))
}

func listClusterGateways(ctx context.Context, opts *CLIOptions, kcPath string) []K8sGatewaySummary {
	out, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, "get", "gateway", "-A", "-o", "json"),
	})
	if err != nil {
		return nil
	}
	var payload struct {
		Items []struct {
			Metadata struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				GatewayClassName string `json:"gatewayClassName"`
			} `json:"spec"`
			Status struct {
				Addresses []struct {
					Value string `json:"value"`
				} `json:"addresses"`
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		return nil
	}
	var gws []K8sGatewaySummary
	for _, item := range payload.Items {
		gw := K8sGatewaySummary{
			Namespace: item.Metadata.Namespace,
			Name:      item.Metadata.Name,
			ClassName: item.Spec.GatewayClassName,
		}
		if len(item.Status.Addresses) > 0 {
			gw.Address = item.Status.Addresses[0].Value
		}
		for _, c := range item.Status.Conditions {
			if c.Type == "Programmed" && c.Status == "True" {
				gw.Programmed = true
				break
			}
		}
		gws = append(gws, gw)
	}
	return gws
}

func renderK8sStatus(w io.Writer, s K8sClusterStatus) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "TARGET\t%s\n", s.Target)
	_, _ = fmt.Fprintf(tw, "NODES\t%d/%d ready\n", s.NodesReady, s.NodesTotal)
	_, _ = fmt.Fprintf(tw, "GATEWAY CLASS\t%s (accepted=%t)\n", s.GatewayClass, s.GatewayAccepted)
	_, _ = fmt.Fprintf(tw, "ENVOY GATEWAY\t%s\n", s.EnvoyGateway)
	_, _ = fmt.Fprintf(tw, "KNATIVE SERVING\t%s\n", s.KnativeServing)
	_, _ = fmt.Fprintf(tw, "AGENT SANDBOX\t%s\n", s.AgentSandbox)
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(s.Gateways) == 0 {
		return nil
	}
	_, _ = fmt.Fprintln(w)
	gtw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(gtw, "NAMESPACE\tGATEWAY\tCLASS\tADDRESS\tPROGRAMMED")
	for _, gw := range s.Gateways {
		addr := gw.Address
		if addr == "" {
			addr = "-"
		}
		_, _ = fmt.Fprintf(gtw, "%s\t%s\t%s\t%s\t%t\n", gw.Namespace, gw.Name, gw.ClassName, addr, gw.Programmed)
	}
	return gtw.Flush()
}

func runKubectl(ctx context.Context, opts *CLIOptions, kcPath string, args ...string) error {
	_, err := opts.runner().Run(ctx, ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, args...),
	})
	return err
}

func applyKubectlStdin(ctx context.Context, opts *CLIOptions, kcPath, manifest string) error {
	_, err := opts.runner().Run(ctx, ExecSpec{
		Name:  "kubectl",
		Args:  buildKubectlArgs(kcPath, "apply", "-f", "-"),
		Stdin: strings.NewReader(manifest),
	})
	return err
}

func writeTempFile(pattern, content string) (string, func(), error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", func() {}, err
	}
	path := f.Name()
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", func() {}, err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", func() {}, err
	}
	return path, func() { _ = os.Remove(path) }, nil
}

func slicesContainsLine(text, target string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == target {
			return true
		}
	}
	return false
}
