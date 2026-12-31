package gcp

import (
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/secretmanager"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var _ core.ClusterDriver = (*gkeClusterDriver)(nil)

// GKEConfig configures the Google Kubernetes Engine cluster provisioned by gcp.GKE(...) inside openbase.NewCluster.
type GKEConfig struct {
	// GCPProject optionally overrides the GCP project ID inherited from the gcp.Account passed to gcp.GKE.
	GCPProject pulumi.StringPtrInput
	// GCPProjectNumber optionally overrides the numeric GCP project number inherited from Account.
	GCPProjectNumber string
	// Zone sets the GCP zone for the zonal GKE Standard cluster (defaults to "us-east1-b").
	Zone string
	// Network optionally reuses an existing VPC or enables private nodes (nil provisions a dedicated $0/mo custom VPC + subnet).
	Network *GKENetworkConfig
	// ACMEDNSZoneName optionally provisions an isolated Cloud DNS zone bound keylessly to cert-manager via Workload Identity.
	ACMEDNSZoneName string
	// AppPool optionally overrides general application node pool sizing (defaults to 1..3 e2-standard-2, 50 GB pd-standard).
	AppPool *GKENodePoolConfig
	// SandboxPool optionally enables the scale-to-zero Spot gVisor sandbox node pool.
	SandboxPool *GKENodePoolConfig
	// ExtraLabels merges additional GCP resource labels onto GKE and VPC resources.
	ExtraLabels map[string]string
	// LegacyAlias optionally preserves a pre-existing top-level openbase:gcp:GKECluster resource name (for example "platform-gke") without recreating live GKE resources.
	LegacyAlias string
}

// GKE returns a core.ClusterDriver that provisions a zonal GKE Standard cluster (VPC, node pools, Workload Identity, and optional ACME Cloud DNS zone) for openbase.NewCluster.
func GKE(acc AccountInput, cfg *GKEConfig) core.ClusterDriver {
	var spec GKEConfig
	if cfg != nil {
		spec = *cfg
	}
	return &gkeClusterDriver{
		account: acc,
		cfg:     spec,
	}
}

// Secret reads the latest version of a Google Cloud Secret Manager secret in acc's GCP project (or DefaultPlatform's gcp.Account when acc is nil) and returns it as a Pulumi secret output.
func Secret(ctx *pulumi.Context, acc AccountInput, secretName string) pulumi.StringOutput {
	if ctx == nil || strings.TrimSpace(secretName) == "" {
		return pulumix.Secret(pulumi.String("").ToStringOutput())
	}
	resolvedAcc := acc
	if resolvedAcc == nil {
		if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
			resolvedAcc = LookupAccount(plat, "")
		}
	}
	var projectPtr pulumi.StringPtrInput
	if resolvedAcc != nil {
		projOut := resolvedAcc.gcpAccountValues().gcpProject
		if pulumix.IsSet(projOut) {
			projectPtr = nonEmptyStrPtrOutput(projOut)
		}
	}
	val := secretmanager.LookupSecretVersionOutput(ctx, secretmanager.LookupSecretVersionOutputArgs{
		Project: projectPtr,
		Secret:  pulumi.String(strings.TrimSpace(secretName)),
	}).SecretData()
	return pulumix.Secret(val)
}

// Private helpers ------------------------------------------------------------

type gkeClusterDriver struct {
	account AccountInput
	cfg     GKEConfig
}

func (d *gkeClusterDriver) Provision(
	ctx *pulumi.Context,
	name string,
	parent pulumi.Resource,
	spec core.ClusterDriverSpec,
) (*core.ClusterDriverResult, error) {
	acc := d.account
	if acc == nil && d.cfg.GCPProject == nil {
		if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
			acc = LookupAccount(plat, "")
		}
	}

	gkeName := name + "-gke"
	opts := []pulumi.ResourceOption{pulumi.Parent(parent)}
	if spec.ProtectInfra {
		opts = append(opts, pulumi.Protect(true))
	}
	if legacy := strings.TrimSpace(d.cfg.LegacyAlias); legacy != "" {
		gkeName = legacy
		opts = append(opts, pulumi.Aliases([]pulumi.Alias{{
			Name:     pulumi.String(legacy),
			NoParent: pulumi.Bool(true),
		}}))
	}

	mergedLabels := make(map[string]string, len(spec.ExtraLabels)+len(d.cfg.ExtraLabels))
	for k, v := range spec.ExtraLabels {
		mergedLabels[k] = v
	}
	for k, v := range d.cfg.ExtraLabels {
		mergedLabels[k] = v
	}

	gke, err := NewGKECluster(ctx, gkeName, &GKEClusterArgs{
		Org:              spec.Org,
		Account:          acc,
		GCPProject:       d.cfg.GCPProject,
		GCPProjectNumber: d.cfg.GCPProjectNumber,
		Zone:             d.cfg.Zone,
		Network:          d.cfg.Network,
		ACMEDNSZoneName:  d.cfg.ACMEDNSZoneName,
		AppPool:          d.cfg.AppPool,
		SandboxPool:      d.cfg.SandboxPool,
		ExtraLabels:      mergedLabels,
	}, opts...)
	if err != nil {
		return nil, err
	}

	deps := []pulumi.Resource{gke.GKE, gke.AppNodePool}
	if gke.ACMEWorkloadIdentityMember != nil {
		deps = append(deps, gke.ACMEWorkloadIdentityMember)
	}
	return &core.ClusterDriverResult{
		Orchestrator:            "k8s",
		Cloud:                   "gcp",
		ClusterName:             gke.ClusterName,
		Endpoint:                gke.Endpoint,
		Kubeconfig:              gke.Kubeconfig,
		WorkloadIdentityPool:    gke.WorkloadIdentityPool,
		GCPProject:              gke.GCPProject,
		GCPProjectNumber:        gke.GCPProjectNumber,
		ACMEClusterIssuer:       gke.ACMEClusterIssuer,
		ACMEDNSZoneName:         gke.ACMEDNSZoneName,
		ACMEDNSZoneID:           gke.ACMEDNSZoneID,
		ACMEDNSNameServers:      gke.ACMEDNSNameServers,
		ACMEServiceAccountEmail: gke.ACMEServiceAccountEmail,
		IdentityBroker:          gke.IdentityBroker(),
		DependsOn:               deps,
		ExtraAttributes: map[string]pulumi.StringOutput{
			"zone":           gke.Zone,
			"region":         gke.Region,
			"networkName":    gke.NetworkName,
			"subnetworkName": gke.SubnetworkName,
		},
	}, nil
}
