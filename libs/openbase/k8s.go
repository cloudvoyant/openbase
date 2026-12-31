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

// K8sCluster represents one Kubernetes cluster (kind "k8s-cluster") registered in the platform stack.
type K8sCluster struct {
	// Name is the cluster alias in the platform stack's openbaseManifest.
	Name string
	// ClusterID is the clusterId attribute exported by k8s.Cluster.
	ClusterID string
	// Attributes holds the cluster's exported manifest attributes.
	Attributes map[string]string

	client *Client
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

// SelectClusterFromManifest selects an openbase-cluster or legacy k8s-cluster entry by alias, clusterId, or unique default=true, failing on ambiguity.
func SelectClusterFromManifest(m Manifest, alias, clusterID string) (*K8sCluster, error) {
	isClusterKind := func(kind string) bool {
		return kind == "openbase-cluster" || kind == "k8s-cluster"
	}
	if alias != "" {
		res, ok := m.Resources[alias]
		if !ok || !isClusterKind(res.Kind) {
			return nil, fmt.Errorf("%w: cluster %q in platform stack", ErrResourceNotFound, alias)
		}
		return newK8sCluster(nil, alias, res.Attributes), nil
	}
	var matches []*K8sCluster
	for name, res := range m.Resources {
		if !isClusterKind(res.Kind) {
			continue
		}
		if clusterID != "" && res.Attributes["clusterId"] != clusterID {
			continue
		}
		matches = append(matches, newK8sCluster(nil, name, res.Attributes))
	}
	slices.SortFunc(matches, func(a, b *K8sCluster) int { return strings.Compare(a.Name, b.Name) })
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: no openbase-cluster or k8s-cluster entry in platform stack", ErrResourceNotFound)
	}
	if len(matches) > 1 {
		var defaults []*K8sCluster
		for _, c := range matches {
			if strings.EqualFold(strings.TrimSpace(c.Attributes["default"]), "true") {
				defaults = append(defaults, c)
			}
		}
		if len(defaults) == 1 {
			return defaults[0], nil
		}
		names := make([]string, len(matches))
		for i, c := range matches {
			names[i] = c.Name
		}
		return nil, fmt.Errorf("%w: multiple cluster entries (%s); pass --cluster <alias>", ErrAmbiguousResource, strings.Join(names, ", "))
	}
	return matches[0], nil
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

// Clusters lists all Kubernetes clusters provisioned in the platform stack (empty when no k8s-cluster exists).
func (p *Platform) Clusters(ctx context.Context) ([]*K8sCluster, error) {
	outputs, err := p.Outputs(ctx)
	if err != nil {
		return nil, err
	}
	var clusters []*K8sCluster
	for name, res := range outputs.Manifest.Resources {
		if res.Kind != "k8s-cluster" {
			continue
		}
		clusters = append(clusters, newK8sCluster(p.client, name, res.Attributes))
	}
	slices.SortFunc(clusters, func(a, b *K8sCluster) int { return strings.Compare(a.Name, b.Name) })
	return clusters, nil
}

// Cluster resolves one Kubernetes cluster from the platform stack by optional alias (failing if none exist or ambiguous).
func (p *Platform) Cluster(ctx context.Context, alias ...string) (*K8sCluster, error) {
	var targetAlias string
	if len(alias) > 0 {
		targetAlias = strings.TrimSpace(alias[0])
	}
	return p.resolveCluster(ctx, targetAlias, "")
}

// ClusterByID resolves a Kubernetes cluster from the platform stack by its exported clusterId attribute.
func (p *Platform) ClusterByID(ctx context.Context, clusterID string) (*K8sCluster, error) {
	return p.resolveCluster(ctx, "", strings.TrimSpace(clusterID))
}

// Target returns the human-readable cluster target label (e.g. "platform:k8s").
func (k *K8sCluster) Target() string {
	return "platform:" + k.Name
}

// Kubeconfig returns the cluster's kubeconfig YAML exported in openbaseManifest.
func (k *K8sCluster) Kubeconfig() (string, error) {
	raw := strings.TrimSpace(k.Attributes["kubeconfig"])
	if raw == "" {
		return "", fmt.Errorf("%w: kubeconfig attribute is empty on platform cluster %q", ErrAttributeNotFound, k.Name)
	}
	return raw + "\n", nil
}

// Status inspects node readiness, Envoy Gateway, Knative Serving, and Agent Sandbox readiness on this cluster via kubectl.
func (k *K8sCluster) Status(ctx context.Context) (*ClusterStatus, error) {
	rawKC, err := k.Kubeconfig()
	if err != nil {
		return nil, err
	}
	kcPath, cleanup, err := osx.WriteTempFile("openbase-kubeconfig-*.yaml", rawKC, 0o600)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	c := k.client
	status := &ClusterStatus{
		Target:         k.Target(),
		GatewayClass:   "eg",
		EnvoyGateway:   c.checkDeploymentReady(ctx, kcPath, "envoy-gateway-system", "envoy-gateway"),
		KnativeServing: c.checkDeploymentReady(ctx, kcPath, "knative-serving", "controller"),
		AgentSandbox:   c.checkDeploymentReady(ctx, kcPath, "agent-sandbox-system", "agent-sandbox-controller"),
	}
	if out, err := c.runKubectl(ctx, kcPath, "get", "nodes", "-o", "json"); err == nil {
		status.NodesReady, status.NodesTotal = ParseNodesStatus(out)
	}
	if out, err := c.runKubectl(ctx, kcPath, "get", "gatewayclass", "eg", "-o", "jsonpath={.status.conditions[?(@.type=='Accepted')].status}"); err == nil {
		status.GatewayAccepted = strings.TrimSpace(out) == "True"
	}
	if out, err := c.runKubectl(ctx, kcPath, "get", "gateway", "-A", "-o", "json"); err == nil {
		status.Gateways = ParseGatewaysStatus(out)
	}
	return status, nil
}

// ResolveKubeconfigFile resolves an explicit path, KUBECONFIG env var, or temp file from the matching platform k8s-cluster.
func (c *Client) ResolveKubeconfigFile(ctx context.Context, explicitPath, clusterID string) (string, func(), error) {
	noop := func() {}
	if p := strings.TrimSpace(explicitPath); p != "" {
		return p, noop, nil
	}
	if p := strings.TrimSpace(c.Env("KUBECONFIG")); p != "" {
		return p, noop, nil
	}
	cluster, err := c.Platform().ClusterByID(ctx, clusterID)
	if err == nil && cluster != nil {
		if rawKC, kcErr := cluster.Kubeconfig(); kcErr == nil {
			return osx.WriteTempFile("openbase-kubeconfig-*.yaml", rawKC, 0o600)
		}
	}
	return "", noop, nil
}

// PortForward forwards this private cluster-local Kubernetes Service onto bind:localPort using kubectl port-forward.
func (s *Service) PortForward(
	ctx context.Context,
	kubeconfigPath, bind string,
	localPort, targetPort int,
	stdout, stderr io.Writer,
) (string, error) {
	if s.Namespace == "" {
		return "", fmt.Errorf("private service %q has no namespace attribute in openbaseManifest", s.Name)
	}
	c := s.effectiveClient()
	kcPath, cleanup, err := c.ResolveKubeconfigFile(ctx, kubeconfigPath, s.ClusterID)
	if err != nil {
		return "", err
	}
	defer cleanup()
	k8sSvc := s.Name
	if _, err := c.runKubectl(ctx, kcPath, "get", "svc", s.Name+"-direct", "-n", s.Namespace, "-o", "name"); err == nil {
		k8sSvc = s.Name + "-direct"
	}
	args := buildKubectlArgs(kcPath, "port-forward", "--address", bind, "-n", s.Namespace,
		"svc/"+k8sSvc, fmt.Sprintf("%d:%d", localPort, targetPort))
	err = osx.RunStreaming(ctx, osx.ExecSpec{
		Name:   "kubectl",
		Args:   args,
		Stdout: stdout,
		Stderr: stderr,
		Logger: c.Logger,
	})
	if err != nil && ctx.Err() != nil {
		return k8sSvc, nil
	}
	return k8sSvc, err
}

// Private helpers ------------------------------------------------------------

func newK8sCluster(c *Client, name string, attrs map[string]string) *K8sCluster {
	return &K8sCluster{
		Name:       name,
		ClusterID:  attrs["clusterId"],
		Attributes: attrs,
		client:     c,
	}
}

func (p *Platform) resolveCluster(ctx context.Context, alias, clusterID string) (*K8sCluster, error) {
	outputs, err := p.Outputs(ctx)
	if err != nil {
		return nil, err
	}
	cluster, err := SelectClusterFromManifest(outputs.Manifest, alias, clusterID)
	if err != nil {
		return nil, err
	}
	cluster.client = p.client
	return cluster, nil
}

func (c *Client) runKubectl(ctx context.Context, kcPath string, args ...string) (string, error) {
	return osx.Run(ctx, osx.ExecSpec{
		Name:   "kubectl",
		Args:   buildKubectlArgs(kcPath, args...),
		Logger: c.Logger,
	})
}

func (c *Client) checkDeploymentReady(ctx context.Context, kcPath, namespace, name string) string {
	out, err := c.runKubectl(ctx, kcPath, "get", "deployment", name, "-n", namespace, "-o", "jsonpath={.status.readyReplicas}/{.spec.replicas}")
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
