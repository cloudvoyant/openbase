package core

import (
	"errors"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// ErrUnsupportedClusterCapability reports a feature (such as gVisor SandboxPool) not supported by a ClusterTarget.
var ErrUnsupportedClusterCapability = errors.New("core: unsupported cluster capability")

// ClusterTargetInfo describes an already-provisioned cluster's connection, identity, and optional ACME DNS details
// consumed by openbase.NewManagedCluster without coupling core to cloud provider SDKs.
type ClusterTargetInfo struct {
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
	// ACMEDNSZoneName is the isolated ACME DNS-01 challenge zone DNS name (e.g. "acme.based.cloudvoyant.io").
	ACMEDNSZoneName pulumi.StringOutput
	// ACMEDNSZoneID is the cloud DNS zone resource identifier.
	ACMEDNSZoneID pulumi.StringOutput
	// ACMEDNSNameServers lists authoritative name servers for ACME DNS NS delegation.
	ACMEDNSNameServers pulumi.StringArrayOutput
	// ACMEServiceAccountEmail is the keyless IAM service account email bound to cert-manager.
	ACMEServiceAccountEmail pulumi.StringOutput
	// IdentityBroker translates cluster workload Subjects into cloud IAM principals for cross-provider Links.
	IdentityBroker IdentityBroker
	// DependsOn lists backing cloud resources that cluster add-on installation must wait for.
	DependsOn []pulumi.Resource
	// ExtraAttributes appends provider-specific manifest attributes onto openbaseManifest.
	ExtraAttributes map[string]pulumi.StringOutput
}

// ClusterTarget is implemented by provisioned cloud clusters (such as *gcp.GKECluster) or BYO cluster handles
// (such as openbase.Kubeconfig) passed into openbase.NewManagedCluster.
type ClusterTarget interface {
	// ClusterTargetInfo returns the connection, identity, and optional ACME DNS details for this cluster.
	ClusterTargetInfo() ClusterTargetInfo
}
