package core

import (
	"errors"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// ErrUnsupportedClusterCapability reports a feature (such as gVisor SandboxPool) not supported by a ClusterDriver.
var ErrUnsupportedClusterCapability = errors.New("core: unsupported cluster capability")

// ClusterDriverSpec carries normalized platform inputs passed into a ClusterDriver.
type ClusterDriverSpec struct {
	// Org is the organization slug used in canonical naming and cloud labels.
	Org string
	// BaseDomain is the wildcard base domain served by the cluster's public gateway (e.g. "based.cloudvoyant.io").
	BaseDomain string
	// Default marks this cluster as the stack's default cluster when multiple clusters exist.
	Default bool
	// ProtectInfra controls whether the driver applies pulumi.Protect(true) to underlying cloud VPC/cluster resources.
	ProtectInfra bool
	// ExtraLabels appends additional cloud resource labels onto driver-owned resources.
	ExtraLabels map[string]string
}

// ClusterDriverResult holds the provisioned cluster connection, identity, and ACME DNS outputs returned by a ClusterDriver.
type ClusterDriverResult struct {
	// Orchestrator identifies the cluster orchestrator kind ("k8s", "nomad", "swarm"; defaults to "k8s").
	Orchestrator string
	// Cloud identifies the backing cloud provider ("gcp", "aws", "byo", etc.).
	Cloud string
	// ClusterName is the cloud or orchestrator cluster name.
	ClusterName pulumi.StringOutput
	// Endpoint is the cluster API server endpoint host or URL.
	Endpoint pulumi.StringOutput
	// Kubeconfig is the secret kubeconfig YAML for Kubernetes-backed clusters.
	Kubeconfig pulumi.StringOutput
	// Context optionally selects a kubeconfig context name.
	Context string
	// WorkloadIdentityPool is the cluster workload identity pool (e.g. "<gcp-project>.svc.id.goog").
	WorkloadIdentityPool pulumi.StringOutput
	// GCPProject is the backing GCP project ID when hosted on GKE.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the numeric backing GCP project number when hosted on GKE.
	GCPProjectNumber pulumi.StringOutput
	// ACMEClusterIssuer is the cert-manager ClusterIssuer name (e.g. "letsencrypt-dns").
	ACMEClusterIssuer pulumi.StringOutput
	// ACMEDNSZoneName is the isolated ACME Cloud DNS zone DNS name (e.g. "acme.based.cloudvoyant.io").
	ACMEDNSZoneName pulumi.StringOutput
	// ACMEDNSZoneID is the cloud DNS zone resource identifier.
	ACMEDNSZoneID pulumi.StringOutput
	// ACMEDNSNameServers lists authoritative name servers for ACME DNS NS delegation.
	ACMEDNSNameServers pulumi.StringArrayOutput
	// ACMEServiceAccountEmail is the keyless IAM service account email bound to cert-manager.
	ACMEServiceAccountEmail pulumi.StringOutput
	// IdentityBroker translates cluster workload Subjects into cloud IAM principals for cross-provider Links.
	IdentityBroker IdentityBroker
	// DependsOn lists cloud resources that cluster add-on installation must wait for.
	DependsOn []pulumi.Resource
	// ExtraAttributes appends driver-specific manifest attributes onto openbaseManifest.
	ExtraAttributes map[string]pulumi.StringOutput
}

// ClusterDriver abstracts cloud or BYO cluster provisioning for openbase.NewCluster without coupling core to cloud SDKs.
type ClusterDriver interface {
	// Provision creates or attaches the underlying cluster infrastructure and returns connection and identity outputs.
	Provision(ctx *pulumi.Context, name string, parent pulumi.Resource, spec ClusterDriverSpec) (*ClusterDriverResult, error)
}
