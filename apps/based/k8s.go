package main

import (
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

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
			cluster, err := bctx.client().Platform().Cluster(cmd.Context(), clusterAlias)
			if err != nil {
				return err
			}
			status, err := cluster.Status(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), status)
			}
			return renderK8sStatus(cmd.OutOrStdout(), status)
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
			cluster, err := bctx.client().Platform().Cluster(cmd.Context(), clusterAlias)
			if err != nil {
				return err
			}
			raw, err := cluster.Kubeconfig()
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
		},
	}
	cmd.Flags().StringVar(&clusterAlias, "cluster", "", "Platform cluster alias when multiple clusters exist")
	cmd.Flags().StringVar(&writePath, "write", "", "Write kubeconfig to file (0600) instead of stdout")
	return cmd
}

func renderK8sStatus(w io.Writer, s *openbase.ClusterStatus) error {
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
		_, _ = fmt.Fprintf(gtw, "%s\t%s\t%s\t%s\t%t\n", gw.Namespace, gw.Name, gw.ClassName, firstNonEmpty(gw.Address, "-"), gw.Programmed)
	}
	return gtw.Flush()
}
