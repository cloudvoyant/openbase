package openbase

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Public API -----------------------------------------------------------------

// ClusterManifest identifies a k8s-cluster entry resolved from the platform stack.
type ClusterManifest struct {
	// Name is the cluster alias in the platform stack's openbaseManifest.
	Name string
	// Attributes holds the cluster's exported manifest attributes.
	Attributes map[string]string
}

// ClusterStatus summarizes platform Kubernetes cluster health and controller readiness.
type ClusterStatus struct {
	// Target identifies the inspected cluster (e.g. "platform:k8s").
	Target string `json:"target"`
	// NodesReady is the number of Kubernetes nodes with Ready=True.
	NodesReady int `json:"nodesReady"`
	// NodesTotal is the total number of Kubernetes nodes.
	NodesTotal int `json:"nodesTotal"`
	// GatewayClass is the expected Envoy Gateway GatewayClass name ("eg").
	GatewayClass string `json:"gatewayClass"`
	// GatewayAccepted reports whether GatewayClass "eg" has Accepted=True.
	GatewayAccepted bool `json:"gatewayAccepted"`
	// Gateways lists Gateway API Gateway resources across namespaces.
	Gateways []GatewaySummary `json:"gateways"`
	// EnvoyGateway summarizes the envoy-gateway Deployment readiness.
	EnvoyGateway string `json:"envoyGateway"`
	// KnativeServing summarizes the knative-serving controller Deployment readiness.
	KnativeServing string `json:"knativeServing"`
	// AgentSandbox summarizes the agent-sandbox-controller Deployment readiness.
	AgentSandbox string `json:"agentSandbox"`
}

// GatewaySummary represents one Gateway API Gateway resource in a cluster.
type GatewaySummary struct {
	// Namespace is the Gateway namespace.
	Namespace string `json:"namespace"`
	// Name is the Gateway resource name.
	Name string `json:"name"`
	// ClassName is the GatewayClass name attached to this Gateway.
	ClassName string `json:"className"`
	// Address is the first assigned external or internal IP/hostname, if any.
	Address string `json:"address,omitempty"`
	// Programmed reports whether the Gateway condition Programmed=True.
	Programmed bool `json:"programmed"`
}

// SelectClusterFromManifest selects a k8s-cluster entry by alias or clusterId, failing on ambiguity.
func SelectClusterFromManifest(m Manifest, alias, clusterID string) (*ClusterManifest, error) {
	if alias != "" {
		res, ok := m.Resources[alias]
		if !ok {
			return nil, fmt.Errorf("%w: cluster %q in platform stack", ErrResourceNotFound, alias)
		}
		return &ClusterManifest{Name: alias, Attributes: res.Attributes}, nil
	}
	var matches []ClusterManifest
	for name, res := range m.Resources {
		if res.Kind != "k8s-cluster" {
			continue
		}
		if clusterID != "" && res.Attributes["clusterId"] != clusterID {
			continue
		}
		matches = append(matches, ClusterManifest{Name: name, Attributes: res.Attributes})
	}
	slices.SortFunc(matches, func(a, b ClusterManifest) int { return strings.Compare(a.Name, b.Name) })
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: no k8s-cluster entry in platform stack", ErrResourceNotFound)
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, c := range matches {
			names[i] = c.Name
		}
		return nil, fmt.Errorf("%w: multiple k8s-cluster entries (%s); pass --cluster <alias>", ErrAmbiguousResource, strings.Join(names, ", "))
	}
	return &matches[0], nil
}

// ParseNodesStatus parses `kubectl get nodes -o json` output into (readyCount, totalCount).
func ParseNodesStatus(rawJSON string) (int, int) {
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
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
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

// ParseGatewaysStatus parses `kubectl get gateway -A -o json` output into GatewaySummary entries.
func ParseGatewaysStatus(rawJSON string) []GatewaySummary {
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
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		return nil
	}
	var gws []GatewaySummary
	for _, item := range payload.Items {
		gw := GatewaySummary{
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

// ResolvePlatformCluster reads the platform stack's openbaseManifest and resolves a k8s-cluster entry.
func (b *Backend) ResolvePlatformCluster(ctx context.Context, alias, clusterID string) (*ClusterManifest, error) {
	org := b.ResolveOrg(ctx, "platform", "platform")
	outputs, err := b.ReadStackOutputs(ctx, FormatStackRef(org, "platform", "platform"))
	if err != nil {
		return nil, err
	}
	return SelectClusterFromManifest(outputs.Manifest, alias, clusterID)
}

// FetchPlatformKubeconfig fetches the raw kubeconfig YAML and target label for a platform k8s.Cluster.
func (b *Backend) FetchPlatformKubeconfig(ctx context.Context, clusterAlias string) (string, string, error) {
	cluster, err := b.ResolvePlatformCluster(ctx, clusterAlias, "")
	if err != nil {
		return "", "", err
	}
	raw := strings.TrimSpace(cluster.Attributes["kubeconfig"])
	if raw == "" {
		return "", "", fmt.Errorf("%w: kubeconfig attribute is empty on platform cluster %q", ErrAttributeNotFound, cluster.Name)
	}
	return raw + "\n", "platform:" + cluster.Name, nil
}

// InspectClusterStatus fetches the platform kubeconfig and inspects nodes, Gateways, and OpenBase controllers via kubectl.
func (b *Backend) InspectClusterStatus(ctx context.Context, clusterAlias string) (*ClusterStatus, error) {
	rawKC, targetLabel, err := b.FetchPlatformKubeconfig(ctx, clusterAlias)
	if err != nil {
		return nil, err
	}
	kcPath, cleanup, err := osx.WriteTempFile("openbase-kubeconfig-*.yaml", rawKC, 0o600)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	status := &ClusterStatus{
		Target:         targetLabel,
		GatewayClass:   "eg",
		EnvoyGateway:   b.checkDeploymentReady(ctx, kcPath, "envoy-gateway-system", "envoy-gateway"),
		KnativeServing: b.checkDeploymentReady(ctx, kcPath, "knative-serving", "controller"),
		AgentSandbox:   b.checkDeploymentReady(ctx, kcPath, "agent-sandbox-system", "agent-sandbox-controller"),
	}
	if out, err := b.runKubectl(ctx, kcPath, "get", "nodes", "-o", "json"); err == nil {
		status.NodesReady, status.NodesTotal = ParseNodesStatus(out)
	}
	if out, err := b.runKubectl(ctx, kcPath, "get", "gatewayclass", "eg", "-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"); err == nil {
		status.GatewayAccepted = strings.TrimSpace(out) == "True"
	}
	if out, err := b.runKubectl(ctx, kcPath, "get", "gateway", "-A", "-o", "json"); err == nil {
		status.Gateways = ParseGatewaysStatus(out)
	}
	return status, nil
}

// ResolveKubeconfigFile resolves an explicit path, KUBECONFIG env var, or temp file from platform openbaseManifest.
func (b *Backend) ResolveKubeconfigFile(ctx context.Context, explicitPath, clusterID string) (string, func(), error) {
	noop := func() {}
	if p := strings.TrimSpace(explicitPath); p != "" {
		return p, noop, nil
	}
	if p := strings.TrimSpace(b.Env("KUBECONFIG")); p != "" {
		return p, noop, nil
	}
	cluster, err := b.ResolvePlatformCluster(ctx, "", clusterID)
	if err == nil && cluster != nil && strings.TrimSpace(cluster.Attributes["kubeconfig"]) != "" {
		return osx.WriteTempFile("openbase-kubeconfig-*.yaml", cluster.Attributes["kubeconfig"], 0o600)
	}
	return "", noop, nil
}

// PortForwardPrivateService forwards a private cluster-local Kubernetes Service onto bind:port using kubectl port-forward.
func (b *Backend) PortForwardPrivateService(
	ctx context.Context,
	svc ServiceEntry,
	kubeconfigPath, bind string,
	localPort, targetPort int,
	stdout, stderr io.Writer,
) (string, error) {
	if svc.Namespace == "" {
		return "", fmt.Errorf("private service %q has no namespace attribute in openbaseManifest", svc.Name)
	}
	kcPath, cleanup, err := b.ResolveKubeconfigFile(ctx, kubeconfigPath, svc.ClusterID)
	if err != nil {
		return "", err
	}
	defer cleanup()
	k8sSvc := svc.Name
	if _, err := b.runKubectl(ctx, kcPath, "get", "svc", svc.Name+"-direct", "-n", svc.Namespace, "-o", "name"); err == nil {
		k8sSvc = svc.Name + "-direct"
	}
	args := buildKubectlArgs(kcPath, "port-forward", "--address", bind, "-n", svc.Namespace,
		"svc/"+k8sSvc, fmt.Sprintf("%d:%d", localPort, targetPort))
	err = osx.RunStreaming(ctx, osx.ExecSpec{
		Name:   "kubectl",
		Args:   args,
		Stdout: stdout,
		Stderr: stderr,
		Logger: b.Logger,
	})
	if err != nil && ctx.Err() != nil {
		return k8sSvc, nil
	}
	return k8sSvc, err
}

// Private helpers ------------------------------------------------------------

func (b *Backend) runKubectl(ctx context.Context, kcPath string, args ...string) (string, error) {
	return osx.Run(ctx, osx.ExecSpec{
		Name:   "kubectl",
		Args:   buildKubectlArgs(kcPath, args...),
		Logger: b.Logger,
	})
}

func (b *Backend) checkDeploymentReady(ctx context.Context, kcPath, namespace, name string) string {
	out, err := b.runKubectl(ctx, kcPath, "get", "deployment", name, "-n", namespace, "-o", "jsonpath={.status.readyReplicas}/{.spec.replicas}")
	if err != nil {
		return "not-installed"
	}
	parts := strings.Split(strings.TrimSpace(out), "/")
	if len(parts) == 2 && parts[0] != "" && parts[0] != "0" && parts[0] == parts[1] {
		return fmt.Sprintf("ready (%s)", strings.TrimSpace(out))
	}
	return fmt.Sprintf("not-ready (%s)", strings.TrimSpace(out))
}

func buildKubectlArgs(kcPath string, rest ...string) []string {
	if kcPath == "" {
		return rest
	}
	return append([]string{"--kubeconfig", kcPath}, rest...)
}
