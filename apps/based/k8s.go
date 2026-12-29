package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

// K8sClusterStatus summarizes platform cluster health returned by `based k8s status`.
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

// Private helpers ------------------------------------------------------------

func newK8sCommand(bctx *BasedContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "k8s",
		Short: "Inspect platform Kubernetes clusters and export kubeconfig from openbaseManifest",
	}
	cmd.AddCommand(
		newK8sStatusCommand(bctx),
		newK8sKubeconfigCommand(bctx),
	)
	return cmd
}

func newK8sStatusCommand(bctx *BasedContext) *cobra.Command {
	var clusterAlias string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Inspect platform Kubernetes node, Gateway API, and OpenBase controller readiness",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runK8sStatus(cmd, bctx, clusterAlias, asJSON)
		},
	}
	cmd.Flags().StringVar(&clusterAlias, "cluster", "", "Platform cluster alias when multiple clusters exist")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output cluster status as JSON")
	return cmd
}

func newK8sKubeconfigCommand(bctx *BasedContext) *cobra.Command {
	var clusterAlias, writePath string
	cmd := &cobra.Command{
		Use:   "kubeconfig",
		Short: "Print or write the platform cluster kubeconfig from openbaseManifest",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runK8sKubeconfig(cmd, bctx, clusterAlias, writePath)
		},
	}
	cmd.Flags().StringVar(&clusterAlias, "cluster", "", "Platform cluster alias when multiple clusters exist")
	cmd.Flags().StringVar(&writePath, "write", "", "Write kubeconfig to file (0600) instead of stdout")
	return cmd
}

func runK8sKubeconfig(cmd *cobra.Command, bctx *BasedContext, clusterAlias, writePath string) error {
	raw, _, err := fetchPlatformKubeconfig(cmd.Context(), bctx.client(), clusterAlias)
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

func runK8sStatus(cmd *cobra.Command, bctx *BasedContext, clusterAlias string, asJSON bool) error {
	c := bctx.client()
	rawKC, targetLabel, err := fetchPlatformKubeconfig(cmd.Context(), c, clusterAlias)
	if err != nil {
		return err
	}
	kcPath, cleanup, err := osx.WriteTempFile("based-kubeconfig-*.yaml", rawKC, 0o600)
	if err != nil {
		return err
	}
	defer cleanup()
	status := collectK8sStatus(cmd.Context(), c.RunnerOrDefault(), kcPath, targetLabel)
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), status)
	}
	return renderK8sStatus(cmd.OutOrStdout(), status)
}

func fetchPlatformKubeconfig(ctx context.Context, c *openbase.Client, clusterAlias string) (string, string, error) {
	cluster, err := c.ResolvePlatformCluster(ctx, clusterAlias, "")
	if err != nil {
		return "", "", err
	}
	raw := strings.TrimSpace(cluster.Attributes["kubeconfig"])
	if raw == "" {
		return "", "", fmt.Errorf("%w: kubeconfig attribute is empty on platform cluster %q", openbase.ErrAttributeNotFound, cluster.Name)
	}
	return raw + "\n", "platform:" + cluster.Name, nil
}

func collectK8sStatus(ctx context.Context, runner osx.CommandRunner, kcPath, targetLabel string) K8sClusterStatus {
	status := K8sClusterStatus{
		Target:         targetLabel,
		GatewayClass:   "eg",
		EnvoyGateway:   checkDeploymentReady(ctx, runner, kcPath, "envoy-gateway-system", "envoy-gateway"),
		KnativeServing: checkDeploymentReady(ctx, runner, kcPath, "knative-serving", "controller"),
		AgentSandbox:   checkDeploymentReady(ctx, runner, kcPath, "agent-sandbox-system", "agent-sandbox-controller"),
	}
	status.NodesReady, status.NodesTotal = checkNodesReady(ctx, runner, kcPath)
	status.GatewayAccepted = checkGatewayClassAccepted(ctx, runner, kcPath, "eg")
	status.Gateways = listClusterGateways(ctx, runner, kcPath)
	return status
}

func checkNodesReady(ctx context.Context, runner osx.CommandRunner, kcPath string) (int, int) {
	out, err := runner.Run(ctx, osx.ExecSpec{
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

func checkGatewayClassAccepted(ctx context.Context, runner osx.CommandRunner, kcPath, className string) bool {
	out, err := runner.Run(ctx, osx.ExecSpec{
		Name: "kubectl",
		Args: buildKubectlArgs(kcPath, "get", "gatewayclass", className, "-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"),
	})
	return err == nil && strings.TrimSpace(out) == "True"
}

func checkDeploymentReady(ctx context.Context, runner osx.CommandRunner, kcPath, namespace, name string) string {
	out, err := runner.Run(ctx, osx.ExecSpec{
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

func listClusterGateways(ctx context.Context, runner osx.CommandRunner, kcPath string) []K8sGatewaySummary {
	out, err := runner.Run(ctx, osx.ExecSpec{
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
