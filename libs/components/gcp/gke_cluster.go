package gcp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/compute"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/container"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/dns"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/projects"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/serviceaccount"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var (
	_ core.AccountResource = (*GKECluster)(nil)
	_ core.ClusterTarget   = (*GKECluster)(nil)
	_ core.ClusterTarget   = (*GKEClusterRef)(nil)
	_ core.IdentityBroker  = GKEWorkloadIdentityBroker{}
)

const (
	// DefaultGKEZone is the default GCP zone for zonal GKE Standard clusters (eligible for free control plane).
	DefaultGKEZone = "us-east1-b"
	// DefaultGKEAppMachineType is the default Compute Engine machine type for the general application node pool.
	DefaultGKEAppMachineType = "e2-standard-2"
	// DefaultGKESandboxMachineType is the default Compute Engine machine type for the gVisor sandbox node pool.
	DefaultGKESandboxMachineType = "e2-standard-4"
	// DefaultGKENodeDiskSizeGB is the default GCE pd-standard boot disk size in GiB (avoids GKE's 100 GB pd-balanced default).
	DefaultGKENodeDiskSizeGB = 50
	// DefaultGKEACMEIssuerName is the conventional cert-manager ClusterIssuer name exported when ACMEDNSZoneName is set.
	DefaultGKEACMEIssuerName = "letsencrypt-dns"
)

// ErrInvalidGKEZone reports a Zone value that does not match "<region>-<zone>" (for example "us-east1-b").
var ErrInvalidGKEZone = errors.New("gcp: GKE Zone must be a GCP zone such as us-east1-b")

// GKENetworkConfig optionally attaches GKE to an existing VPC or enables private nodes; omit to provision a dedicated $0/mo custom VPC.
type GKENetworkConfig struct {
	// NetworkName reuses an existing VPC network instead of creating a dedicated custom VPC.
	NetworkName string
	// SubnetworkName selects an existing subnetwork inside NetworkName.
	SubnetworkName string
	// PrivateNodes disables external node IPs via privateClusterConfig (requires Cloud NAT or private registry for egress).
	PrivateNodes bool
}

// GKENodePoolConfig configures machine sizing, autoscaling bounds, boot disk size, and Spot scheduling for a GKE node pool.
type GKENodePoolConfig struct {
	// MachineType sets the Compute Engine machine type (defaults to "e2-standard-2" for AppPool and "e2-standard-4" for SandboxPool).
	MachineType string
	// MinNodes sets the minimum node count for AppPool (defaults to 1; SandboxPool is always scale-to-zero with min 0).
	MinNodes int
	// MaxNodes caps autoscaling nodes (defaults to max(MinNodes, 3) for AppPool and 4 for SandboxPool).
	MaxNodes int
	// DiskSizeGB sets the pd-standard boot disk size in GiB (defaults to 50; use 30 for compact E2E sandboxes).
	DiskSizeGB int
	// Spot enables GCE Spot VMs (defaults to false for AppPool and true for SandboxPool).
	Spot *bool
}

// GKEClusterArgs configures an account-level zonal GKE Standard cluster in infra/platform using OpenBase conventions for VPC, Dataplane v2, Cost Allocation, Workload Identity, and lean telemetry.
type GKEClusterArgs struct {
	// Org overrides the organization slug used in canonical account naming and labels.
	Org string
	// Account supplies the parent *gcp.Account or *gcp.AccountRef for GCP project, project number, and base domain defaults.
	Account AccountInput
	// GCPProject optionally overrides the GCP project ID inherited from Account.
	GCPProject pulumi.StringPtrInput
	// GCPProjectNumber optionally overrides the numeric GCP project number inherited from Account.
	GCPProjectNumber string
	// Zone sets the GCP zone for the zonal GKE Standard cluster (defaults to "us-east1-b").
	Zone string
	// Network optionally reuses an existing VPC or enables private nodes (nil provisions a dedicated $0/mo custom VPC + subnet with Private Google Access).
	Network *GKENetworkConfig
	// ACMEDNSZoneName optionally provisions an isolated Cloud DNS zone bound keylessly to cert-manager/cert-manager via Workload Identity.
	ACMEDNSZoneName string
	// AppPool optionally overrides general application node pool sizing (defaults to 1..3 e2-standard-2, 50 GB pd-standard, on-demand).
	AppPool *GKENodePoolConfig
	// SandboxPool optionally enables the scale-to-zero Spot gVisor sandbox node pool (pass &GKENodePoolConfig{} for defaults: 0..4 e2-standard-4 Spot).
	SandboxPool *GKENodePoolConfig
	// ExtraLabels appends additional GCP resource labels (such as openbase-e2e and openbase-expires-at TTL labels).
	ExtraLabels map[string]string
}

// GKECluster is the provisioned account-level GKE Standard cluster handle satisfying core.AccountResource.
type GKECluster struct {
	pulumi.ResourceState
	core.AccountMeta

	// EnabledServices lists the GCP APIs enabled by this component (compute, container, and optional dns).
	EnabledServices []*projects.Service
	// Network is the dedicated custom-mode GCP VPC provisioned when Network.NetworkName is empty.
	Network *compute.Network
	// Subnetwork is the dedicated regional GCP subnetwork with Private Google Access and Pod/Service secondary ranges.
	Subnetwork *compute.Subnetwork
	// GKE is the underlying zonal GKE Standard container.Cluster resource.
	GKE *container.Cluster
	// AppNodePool is the autoscaling general application container.NodePool.
	AppNodePool *container.NodePool
	// SandboxNodePool is the optional scale-to-zero Spot gVisor container.NodePool (nil when SandboxPool is nil).
	SandboxNodePool *container.NodePool
	// ACMEDNSZone is the optional isolated Cloud DNS ManagedZone for keyless DNS-01 ACME challenges.
	ACMEDNSZone *dns.ManagedZone
	// ACMEServiceAccount is the optional dedicated GCP service account bound to cert-manager via Workload Identity.
	ACMEServiceAccount *serviceaccount.Account
	// ACMEDNSIAMMember is the zone-scoped roles/dns.admin IAM binding on ACMEDNSZone (never project-wide).
	ACMEDNSIAMMember *dns.DnsManagedZoneIamMember
	// ACMEWorkloadIdentityMember binds cert-manager's K8s SA to ACMEServiceAccount via roles/iam.workloadIdentityUser.
	ACMEWorkloadIdentityMember *serviceaccount.IAMMember

	// ClusterName is the GKE cluster name in GCP.
	ClusterName pulumi.StringOutput
	// GCPProject is the resolved GCP project ID hosting the cluster.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the resolved numeric GCP project number for Workload Identity bindings.
	GCPProjectNumber pulumi.StringOutput
	// Zone is the GCP zone where the zonal cluster control plane and node pools reside.
	Zone pulumi.StringOutput
	// Region is the GCP region derived from Zone (for example "us-east1").
	Region pulumi.StringOutput
	// NetworkName is the VPC network name attached to the cluster.
	NetworkName pulumi.StringOutput
	// SubnetworkName is the subnetwork name attached to the cluster.
	SubnetworkName pulumi.StringOutput
	// Endpoint is the GKE Kubernetes API server endpoint host/IP.
	Endpoint pulumi.StringOutput
	// ClusterCACertificate is the base64-encoded cluster CA certificate.
	ClusterCACertificate pulumi.StringOutput
	// Kubeconfig is the secret exec-plugin kubeconfig YAML targeting this GKE cluster via gke-gcloud-auth-plugin.
	Kubeconfig pulumi.StringOutput
	// WorkloadIdentityPool is the GKE Workload Identity pool ("<gcp-project>.svc.id.goog").
	WorkloadIdentityPool pulumi.StringOutput
	// ACMEClusterIssuer is the cert-manager ClusterIssuer name ("letsencrypt-dns", or empty when ACMEDNSZoneName is omitted).
	ACMEClusterIssuer pulumi.StringOutput
	// ACMEDNSZoneName is the normalized Cloud DNS zone DNS name (empty when ACMEDNSZoneName is omitted).
	ACMEDNSZoneName pulumi.StringOutput
	// ACMEDNSZoneID is the Cloud DNS ManagedZone resource name (empty when ACMEDNSZoneName is omitted).
	ACMEDNSZoneID pulumi.StringOutput
	// ACMEDNSNameServers lists the authoritative Cloud DNS name servers for NS delegation of ACMEDNSZoneName.
	ACMEDNSNameServers pulumi.StringArrayOutput
	// ACMEServiceAccountEmail is the GCP service account email bound to cert-manager for keyless DNS-01 challenges.
	ACMEServiceAccountEmail pulumi.StringOutput
}

// GKEClusterRef provides typed cross-stack access to a gcp.GKECluster exported in infra/platform.
type GKEClusterRef struct {
	// ClusterName is the GKE cluster name read from openbaseManifest.
	ClusterName pulumi.StringOutput
	// GCPProject is the GCP project ID read from openbaseManifest.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the numeric GCP project number read from openbaseManifest.
	GCPProjectNumber pulumi.StringOutput
	// Zone is the GCP zone read from openbaseManifest.
	Zone pulumi.StringOutput
	// Region is the GCP region read from openbaseManifest.
	Region pulumi.StringOutput
	// NetworkName is the VPC network name read from openbaseManifest.
	NetworkName pulumi.StringOutput
	// SubnetworkName is the VPC subnetwork name read from openbaseManifest.
	SubnetworkName pulumi.StringOutput
	// Endpoint is the Kubernetes API endpoint read from openbaseManifest.
	Endpoint pulumi.StringOutput
	// Kubeconfig is the secret kubeconfig read from openbaseManifest.
	Kubeconfig pulumi.StringOutput
	// WorkloadIdentityPool is the GKE Workload Identity pool read from openbaseManifest.
	WorkloadIdentityPool pulumi.StringOutput
	// ACMEClusterIssuer is the optional cert-manager ClusterIssuer name read from openbaseManifest.
	ACMEClusterIssuer pulumi.StringOutput
	// ACMEDNSZoneName is the optional ACME Cloud DNS zone DNS name read from openbaseManifest.
	ACMEDNSZoneName pulumi.StringOutput
	// ACMEServiceAccountEmail is the optional cert-manager GCP service account email read from openbaseManifest.
	ACMEServiceAccountEmail pulumi.StringOutput
}

// GKEWorkloadIdentityBroker translates Kubernetes ServiceAccount Subjects into keyless GKE Workload Identity IAM principals for GCP Links.
type GKEWorkloadIdentityBroker struct {
	// GCPProjectNumber is the numeric GCP project number hosting the GKE Workload Identity pool.
	GCPProjectNumber pulumi.StringInput
	// WorkloadIdentityPool is the GKE Workload Identity pool ("<gcp-project>.svc.id.goog").
	WorkloadIdentityPool pulumi.StringInput
}

// NewGKECluster provisions an account-level zonal GKE Standard cluster, custom VPC, node pools, and optional keyless ACME DNS zone.
func NewGKECluster(ctx *pulumi.Context, name string, args *GKEClusterArgs, opts ...pulumi.ResourceOption) (*GKECluster, error) {
	name = goutils.OrDefault(name, "gke")
	spec, region, err := normalizeGKEClusterArgs(args)
	if err != nil {
		return nil, err
	}
	res := &GKECluster{
		Zone:   pulumi.String(spec.Zone).ToStringOutput(),
		Region: pulumi.String(region).ToStringOutput(),
	}
	info, err := core.InitAccount(ctx, "openbase:gcp:GKECluster", "gcp-gke-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  core.OrgScope(spec.Org, ctx.Organization()),
	}, opts...)
	if err != nil {
		return nil, err
	}

	projectPtr, projectOut, projectNumOut := resolveGKEAccountDefaults(spec)
	res.GCPProject = projectOut
	res.GCPProjectNumber = projectNumOut
	res.WorkloadIdentityPool = buildWorkloadIdentityPoolOutput(projectOut)
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)

	// 1. Enable required GCP APIs (Compute Engine, GKE, and Cloud DNS when ACME DNS is configured).
	apiDeps, err := enableGKEClusterAPIs(ctx, name, projectPtr, spec.ACMEDNSZoneName != "", res)
	if err != nil {
		return nil, err
	}

	// 2. Dedicated $0/mo custom VPC and regional subnetwork with Private Google Access, or reuse an existing VPC.
	var (
		networkInput, subnetworkInput pulumi.StringPtrInput
		podsRange, svcsRange          string
		netDeps                       []pulumi.Resource
	)
	if existingNet, existingSub, reuse := existingGKENetwork(spec.Network); reuse {
		networkInput, subnetworkInput = pulumi.String(existingNet), nonEmptyStringPtr(existingSub)
		res.NetworkName = pulumi.String(existingNet).ToStringOutput()
		res.SubnetworkName = pulumi.String(existingSub).ToStringOutput()
	} else {
		net, err := compute.NewNetwork(ctx, name+"-vpc", &compute.NetworkArgs{
			Project:               projectPtr,
			Name:                  pulumi.String(core.BoundedName(info.CanonicalName+"-vpc", 63)),
			AutoCreateSubnetworks: pulumi.Bool(false),
			RoutingMode:           pulumi.String("REGIONAL"),
			Description:           pulumi.String("OpenBase dedicated custom VPC for GKE cluster " + info.CanonicalName),
		}, pulumi.Parent(res), pulumi.DependsOn(apiDeps))
		if err != nil {
			return nil, err
		}
		podsRange = core.BoundedName(info.CanonicalName+"-pods", 63)
		svcsRange = core.BoundedName(info.CanonicalName+"-services", 63)
		sub, err := compute.NewSubnetwork(ctx, name+"-subnet", &compute.SubnetworkArgs{
			Project:               projectPtr,
			Name:                  pulumi.String(core.BoundedName(info.CanonicalName+"-subnet", 63)),
			Region:                pulumi.String(region),
			Network:               net.ID(),
			IpCidrRange:           pulumi.String(gkeSubnetCIDR),
			PrivateIpGoogleAccess: pulumi.Bool(true),
			SecondaryIpRanges: compute.SubnetworkSecondaryIpRangeArray{
				&compute.SubnetworkSecondaryIpRangeArgs{RangeName: pulumi.String(podsRange), IpCidrRange: pulumi.String(gkePodsCIDR)},
				&compute.SubnetworkSecondaryIpRangeArgs{RangeName: pulumi.String(svcsRange), IpCidrRange: pulumi.String(gkeServicesCIDR)},
			},
		}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{net}))
		if err != nil {
			return nil, err
		}
		res.Network, res.Subnetwork = net, sub
		res.NetworkName, res.SubnetworkName = net.Name, sub.Name
		networkInput, subnetworkInput = net.SelfLink, sub.SelfLink
		netDeps = []pulumi.Resource{net, sub}
	}

	// 3. Zonal GKE Standard cluster with Dataplane v2, Cost Allocation, Workload Identity, and lean telemetry.
	clusterDeps := append(append([]pulumi.Resource(nil), apiDeps...), netDeps...)
	cluster, err := container.NewCluster(
		ctx, name+"-cluster",
		buildContainerClusterArgs(core.BoundedName(info.CanonicalName, 40), projectPtr, spec, networkInput, subnetworkInput, podsRange, svcsRange, labels, res.WorkloadIdentityPool),
		pulumi.Parent(res), pulumi.DependsOn(clusterDeps),
	)
	if err != nil {
		return nil, err
	}
	res.GKE = cluster
	res.ClusterName = cluster.Name
	res.Endpoint = cluster.Endpoint
	res.ClusterCACertificate = extractClusterCACert(cluster)
	res.Kubeconfig = renderGKEKubeconfig(cluster.Name, cluster.Endpoint, res.ClusterCACertificate)

	// 4. General application autoscaling node pool (50 GB pd-standard boot disks by default).
	appPool, err := container.NewNodePool(
		ctx, name+"-app-pool",
		buildNodePoolArgs("app-pool", projectPtr, spec.Zone, cluster.Name, *spec.AppPool, false, false, labels),
		pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{cluster}),
	)
	if err != nil {
		return nil, err
	}
	res.AppNodePool = appPool

	// 5. Optional scale-to-zero Spot gVisor sandbox node pool (GKE auto-applies sandbox.gke.io/runtime=gvisor:NoSchedule).
	if spec.SandboxPool != nil {
		sbPool, err := container.NewNodePool(
			ctx, name+"-gvisor-pool",
			buildNodePoolArgs("gvisor-pool", projectPtr, spec.Zone, cluster.Name, *spec.SandboxPool, true, true, labels),
			pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{cluster, appPool}),
		)
		if err != nil {
			return nil, err
		}
		res.SandboxNodePool = sbPool
	}

	// 6. Optional isolated Cloud DNS ACME challenge zone bound keylessly to cert-manager via Workload Identity.
	if err := createOptionalACMEDNSZone(ctx, name, info, projectPtr, projectOut, spec.ACMEDNSZoneName, labels, apiDeps, res); err != nil {
		return nil, err
	}

	// 7. Publish cross-stack manifest attributes and register Pulumi outputs.
	res.PublishLink(ctx, buildGKEClusterLink(info, res))
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"clusterName":             res.ClusterName,
		"gcpProject":              res.GCPProject,
		"gcpProjectNumber":        res.GCPProjectNumber,
		"zone":                    res.Zone,
		"region":                  res.Region,
		"networkName":             res.NetworkName,
		"subnetworkName":          res.SubnetworkName,
		"endpoint":                res.Endpoint,
		"kubeconfig":              res.Kubeconfig,
		"workloadIdentityPool":    res.WorkloadIdentityPool,
		"acmeClusterIssuer":       res.ACMEClusterIssuer,
		"acmeDnsZoneName":         res.ACMEDNSZoneName,
		"acmeDnsZoneId":           res.ACMEDNSZoneID,
		"acmeDnsNameServers":      res.ACMEDNSNameServers,
		"acmeServiceAccountEmail": res.ACMEServiceAccountEmail,
	})
}

// LookupGKECluster resolves a gcp.GKECluster by optional alias name from an infra/platform ScopeRef.
func LookupGKECluster(plat *core.ScopeRef, name ...string) *GKEClusterRef {
	if plat == nil {
		return nil
	}
	return &GKEClusterRef{
		ClusterName:             pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "clusterName")),
		GCPProject:              pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "gcpProject")),
		GCPProjectNumber:        pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "gcpProjectNumber")),
		Zone:                    pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "zone")),
		Region:                  pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "region")),
		NetworkName:             pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "networkName")),
		SubnetworkName:          pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "subnetworkName")),
		Endpoint:                pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "endpoint")),
		Kubeconfig:              pulumix.Secret(plat.ManifestAttr("gcp-gke-cluster", name, "kubeconfig")),
		WorkloadIdentityPool:    pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "workloadIdentityPool")),
		ACMEClusterIssuer:       pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeClusterIssuer")),
		ACMEDNSZoneName:         pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeDnsZoneName")),
		ACMEServiceAccountEmail: pulumix.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeServiceAccountEmail")),
	}
}

// ClusterTargetInfo exposes this GKE cluster's kubeconfig, Workload Identity, and optional ACME DNS details to openbase.NewManagedCluster.
func (g *GKECluster) ClusterTargetInfo() core.ClusterTargetInfo {
	if g == nil {
		return core.ClusterTargetInfo{}
	}
	var deps []pulumi.Resource
	if g.GKE != nil {
		deps = append(deps, g.GKE)
	}
	if g.AppNodePool != nil {
		deps = append(deps, g.AppNodePool)
	}
	if g.ACMEWorkloadIdentityMember != nil {
		deps = append(deps, g.ACMEWorkloadIdentityMember)
	}
	return core.ClusterTargetInfo{
		Orchestrator:            "k8s",
		Cloud:                   "gcp",
		ClusterName:             g.ClusterName,
		Endpoint:                g.Endpoint,
		Kubeconfig:              g.Kubeconfig,
		WorkloadIdentityPool:    g.WorkloadIdentityPool,
		GCPProject:              g.GCPProject,
		GCPProjectNumber:        g.GCPProjectNumber,
		ACMEClusterIssuer:       g.ACMEClusterIssuer,
		ACMEDNSZoneName:         g.ACMEDNSZoneName,
		ACMEDNSZoneID:           g.ACMEDNSZoneID,
		ACMEDNSNameServers:      g.ACMEDNSNameServers,
		ACMEServiceAccountEmail: g.ACMEServiceAccountEmail,
		IdentityBroker:          g.IdentityBroker(),
		DependsOn:               deps,
		ExtraAttributes: map[string]pulumi.StringOutput{
			"zone":           g.Zone,
			"region":         g.Region,
			"networkName":    g.NetworkName,
			"subnetworkName": g.SubnetworkName,
		},
	}
}

// ClusterTargetInfo exposes this looked-up GKE cluster's kubeconfig, Workload Identity, and optional ACME DNS details to openbase.NewManagedCluster.
func (r *GKEClusterRef) ClusterTargetInfo() core.ClusterTargetInfo {
	if r == nil {
		return core.ClusterTargetInfo{}
	}
	return core.ClusterTargetInfo{
		Orchestrator:            "k8s",
		Cloud:                   "gcp",
		ClusterName:             r.ClusterName,
		Endpoint:                r.Endpoint,
		Kubeconfig:              r.Kubeconfig,
		WorkloadIdentityPool:    r.WorkloadIdentityPool,
		GCPProject:              r.GCPProject,
		GCPProjectNumber:        r.GCPProjectNumber,
		ACMEClusterIssuer:       r.ACMEClusterIssuer,
		ACMEDNSZoneName:         r.ACMEDNSZoneName,
		ACMEServiceAccountEmail: r.ACMEServiceAccountEmail,
		IdentityBroker:          r.IdentityBroker(),
		ExtraAttributes: map[string]pulumi.StringOutput{
			"zone":           r.Zone,
			"region":         r.Region,
			"networkName":    r.NetworkName,
			"subnetworkName": r.SubnetworkName,
		},
	}
}

// K8sClusterArgs builds a cloud-agnostic k8s.ClusterArgs pre-populated with this GKECluster's Kubeconfig.
func (g *GKECluster) K8sClusterArgs(overrides *k8s.ClusterArgs) *k8s.ClusterArgs {
	out := &k8s.ClusterArgs{}
	if overrides != nil {
		*out = *overrides
	}
	if g != nil && out.Kubeconfig == nil {
		out.Kubeconfig = g.Kubeconfig
	}
	return out
}

// IdentityBroker returns a core.IdentityBroker that translates k8s.Service Subjects on this GKE cluster into keyless GCP Workload Identity IAM principals.
func (g *GKECluster) IdentityBroker() GKEWorkloadIdentityBroker {
	if g == nil {
		return GKEWorkloadIdentityBroker{}
	}
	return GKEWorkloadIdentityBroker{
		GCPProjectNumber:     g.GCPProjectNumber,
		WorkloadIdentityPool: g.WorkloadIdentityPool,
	}
}

// IdentityBroker returns a core.IdentityBroker that translates k8s.Service Subjects on this looked-up GKE cluster into keyless GCP Workload Identity IAM principals.
func (r *GKEClusterRef) IdentityBroker() GKEWorkloadIdentityBroker {
	if r == nil {
		return GKEWorkloadIdentityBroker{}
	}
	return GKEWorkloadIdentityBroker{
		GCPProjectNumber:     r.GCPProjectNumber,
		WorkloadIdentityPool: r.WorkloadIdentityPool,
	}
}

// BrokerProvider identifies this broker as resolving GCP IAM principals.
func (GKEWorkloadIdentityBroker) BrokerProvider() string { return "gcp" }

// ResolvePrincipal maps a Kubernetes ServiceAccount Subject onto its GKE Workload Identity IAM principal URI without static JSON keys.
func (b GKEWorkloadIdentityBroker) ResolvePrincipal(_ *pulumi.Context, _ core.ResourceMeta, sub core.Subject) (core.PrincipalGrant, error) {
	if sub.Provider != "k8s" || b.GCPProjectNumber == nil || b.WorkloadIdentityPool == nil {
		return core.PrincipalGrant{Provider: "gcp"}, nil
	}
	nsOut, hasNS := sub.Claims["namespace"]
	if !hasNS || !pulumix.IsSet(nsOut) {
		return core.PrincipalGrant{Provider: "gcp"}, nil
	}
	saOut := pulumix.OrDefaultString(sub.Claims["serviceAccount"], "default")
	member := pulumi.All(b.GCPProjectNumber.ToStringOutput(), b.WorkloadIdentityPool.ToStringOutput(), nsOut, saOut).ApplyT(func(vs []any) string {
		projNum := strings.TrimSpace(vs[0].(string))
		pool := strings.TrimSpace(vs[1].(string))
		ns := strings.TrimSpace(vs[2].(string))
		sa := strings.TrimSpace(vs[3].(string))
		if projNum == "" || pool == "" || ns == "" || sa == "" {
			return ""
		}
		return fmt.Sprintf("principal://iam.googleapis.com/projects/%s/locations/global/workloadIdentityPools/%s/subject/ns/%s/sa/%s", projNum, pool, ns, sa)
	}).(pulumi.StringOutput)
	return core.PrincipalGrant{Provider: "gcp", Member: member}, nil
}

// Private helpers ------------------------------------------------------------

const (
	gkeSubnetCIDR         = "10.20.0.0/20"
	gkePodsCIDR           = "10.24.0.0/14"
	gkeServicesCIDR       = "10.28.0.0/20"
	gkePrivateMasterCIDR  = "172.16.0.0/28"
	gkeNodeDiskType       = "pd-standard"
	gkeCertManagerSubject = "cert-manager/cert-manager"
)

func normalizeGKEClusterArgs(raw *GKEClusterArgs) (GKEClusterArgs, string, error) {
	var spec GKEClusterArgs
	if raw != nil {
		spec = *raw
	}
	spec.Zone = goutils.OrDefault(spec.Zone, DefaultGKEZone)
	region, err := gkeRegionFromZone(spec.Zone)
	if err != nil {
		return spec, "", err
	}
	spec.ACMEDNSZoneName = core.NormalizeDomain(spec.ACMEDNSZoneName)
	spec.AppPool = normalizeAppPool(spec.AppPool)
	if spec.SandboxPool != nil {
		spec.SandboxPool = normalizeSandboxPool(spec.SandboxPool)
	}
	return spec, region, nil
}

func normalizeAppPool(in *GKENodePoolConfig) *GKENodePoolConfig {
	cfg := GKENodePoolConfig{}
	if in != nil {
		cfg = *in
	}
	cfg.MachineType = goutils.OrDefault(cfg.MachineType, DefaultGKEAppMachineType)
	if cfg.MinNodes <= 0 {
		cfg.MinNodes = 1
	}
	if cfg.MaxNodes < cfg.MinNodes {
		cfg.MaxNodes = max(cfg.MinNodes, 3)
	}
	if cfg.DiskSizeGB <= 0 {
		cfg.DiskSizeGB = DefaultGKENodeDiskSizeGB
	}
	return &cfg
}

func normalizeSandboxPool(in *GKENodePoolConfig) *GKENodePoolConfig {
	cfg := *in
	cfg.MachineType = goutils.OrDefault(cfg.MachineType, DefaultGKESandboxMachineType)
	cfg.MinNodes = 0
	if cfg.MaxNodes <= 0 {
		cfg.MaxNodes = 4
	}
	if cfg.DiskSizeGB <= 0 {
		cfg.DiskSizeGB = DefaultGKENodeDiskSizeGB
	}
	return &cfg
}

func gkeRegionFromZone(zone string) (string, error) {
	parts := strings.Split(zone, "-")
	if len(parts) < 3 || parts[len(parts)-1] == "" {
		return "", fmt.Errorf("%w: %q", ErrInvalidGKEZone, zone)
	}
	return strings.Join(parts[:len(parts)-1], "-"), nil
}

func resolveGKEAccountDefaults(spec GKEClusterArgs) (pulumi.StringPtrInput, pulumi.StringOutput, pulumi.StringOutput) {
	var acc gcpAccountData
	if spec.Account != nil {
		acc = spec.Account.gcpAccountValues()
	}
	projectPtr := spec.GCPProject
	if projectPtr == nil && pulumix.IsSet(acc.gcpProject) {
		projectPtr = nonEmptyStrPtrOutput(acc.gcpProject)
	}
	projectOut := ptrInputToStringOutput(projectPtr)
	projectNumOut := pulumi.String(strings.TrimSpace(spec.GCPProjectNumber)).ToStringOutput()
	if strings.TrimSpace(spec.GCPProjectNumber) == "" && pulumix.IsSet(acc.gcpProjectNumber) {
		projectNumOut = acc.gcpProjectNumber
	}
	return projectPtr, projectOut, projectNumOut
}

func buildWorkloadIdentityPoolOutput(projectOut pulumi.StringOutput) pulumi.StringOutput {
	return projectOut.ApplyT(func(p string) string {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return ""
		}
		return trimmed + ".svc.id.goog"
	}).(pulumi.StringOutput)
}

func buildNodePoolArgs(
	poolName string,
	projectPtr pulumi.StringPtrInput,
	zone string,
	clusterName pulumi.StringOutput,
	cfg GKENodePoolConfig,
	defaultSpot bool,
	isGVisor bool,
	labels pulumi.StringMap,
) *container.NodePoolArgs {
	poolTag := "app"
	if isGVisor {
		poolTag = "sandbox"
	}
	nodeCfg := &container.NodePoolNodeConfigArgs{
		MachineType:            pulumi.String(cfg.MachineType),
		DiskType:               pulumi.String(gkeNodeDiskType),
		DiskSizeGb:             pulumi.Int(cfg.DiskSizeGB),
		Spot:                   pulumi.Bool(boolOrDefault(cfg.Spot, defaultSpot)),
		ImageType:              pulumi.String("COS_CONTAINERD"),
		ResourceLabels:         labels,
		Labels:                 pulumi.StringMap{"openbase.io/pool": pulumi.String(poolTag)},
		OauthScopes:            pulumi.StringArray{pulumi.String("https://www.googleapis.com/auth/cloud-platform")},
		WorkloadMetadataConfig: &container.NodePoolNodeConfigWorkloadMetadataConfigArgs{Mode: pulumi.String("GKE_METADATA")},
	}
	if isGVisor {
		// GKE automatically applies sandbox.gke.io/runtime=gvisor:NoSchedule when SandboxType is "gvisor".
		nodeCfg.SandboxConfig = &container.NodePoolNodeConfigSandboxConfigArgs{SandboxType: pulumi.String("gvisor")}
	}
	return &container.NodePoolArgs{
		Name:             pulumi.String(poolName),
		Project:          projectPtr,
		Location:         pulumi.String(zone),
		Cluster:          clusterName,
		InitialNodeCount: pulumi.Int(cfg.MinNodes),
		Autoscaling: &container.NodePoolAutoscalingArgs{
			MinNodeCount: pulumi.Int(cfg.MinNodes),
			MaxNodeCount: pulumi.Int(cfg.MaxNodes),
		},
		Management: &container.NodePoolManagementArgs{AutoRepair: pulumi.Bool(true), AutoUpgrade: pulumi.Bool(true)},
		NodeConfig: nodeCfg,
	}
}

func renderGKEKubeconfig(name, endpoint, caCert pulumi.StringOutput) pulumi.StringOutput {
	raw := pulumi.All(name, endpoint, caCert).ApplyT(func(vs []any) string {
		n, _ := vs[0].(string)
		ep, _ := vs[1].(string)
		ca, _ := vs[2].(string)
		return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %s
  cluster:
    certificate-authority-data: %s
    server: https://%s
contexts:
- name: %s
  context:
    cluster: %s
    user: %s
current-context: %s
users:
- name: %s
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      installHint: Install gke-gcloud-auth-plugin for use with kubectl
      provideClusterInfo: true
`, n, ca, ep, n, n, n, n, n)
	}).(pulumi.StringOutput)
	return pulumix.Secret(raw)
}

func buildGKEClusterLink(info core.AccountInfo, res *GKECluster) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"clusterName":             res.ClusterName,
		"gcpProject":              res.GCPProject,
		"gcpProjectNumber":        res.GCPProjectNumber,
		"zone":                    res.Zone,
		"region":                  res.Region,
		"networkName":             res.NetworkName,
		"subnetworkName":          res.SubnetworkName,
		"endpoint":                res.Endpoint,
		"kubeconfig":              res.Kubeconfig,
		"workloadIdentityPool":    res.WorkloadIdentityPool,
		"acmeClusterIssuer":       res.ACMEClusterIssuer,
		"acmeDnsZoneName":         res.ACMEDNSZoneName,
		"acmeServiceAccountEmail": res.ACMEServiceAccountEmail,
	}
	exports := map[string]pulumi.Input{
		"gkeClusterName":          res.ClusterName,
		"gkeEndpoint":             res.Endpoint,
		"gkeWorkloadIdentityPool": res.WorkloadIdentityPool,
	}
	if res.ACMEDNSZone != nil {
		exports["acmeDnsNameServers"] = res.ACMEDNSNameServers
		exports["acmeServiceAccountEmail"] = res.ACMEServiceAccountEmail
	}
	return core.LinkDescriptor{
		Name:         info.Name,
		Kind:         info.Kind,
		Attributes:   attrs,
		StackExports: exports,
	}
}

func enableGKEClusterAPIs(
	ctx *pulumi.Context,
	name string,
	projectPtr pulumi.StringPtrInput,
	withDNS bool,
	res *GKECluster,
) ([]pulumi.Resource, error) {
	apis := []string{"compute.googleapis.com", "container.googleapis.com"}
	if withDNS {
		apis = append(apis, "dns.googleapis.com")
	}
	deps := make([]pulumi.Resource, 0, len(apis))
	for _, api := range apis {
		svc, err := projects.NewService(ctx, fmt.Sprintf("%s-api-%s", name, strings.TrimSuffix(api, ".googleapis.com")), &projects.ServiceArgs{
			Project:                  projectPtr,
			Service:                  pulumi.String(api),
			DisableOnDestroy:         pulumi.Bool(false),
			DisableDependentServices: pulumi.Bool(false),
		}, pulumi.Parent(res))
		if err != nil {
			return nil, err
		}
		res.EnabledServices = append(res.EnabledServices, svc)
		deps = append(deps, svc)
	}
	return deps, nil
}

func existingGKENetwork(cfg *GKENetworkConfig) (string, string, bool) {
	if cfg == nil {
		return "", "", false
	}
	net := strings.TrimSpace(cfg.NetworkName)
	if net == "" {
		return "", "", false
	}
	return net, strings.TrimSpace(cfg.SubnetworkName), true
}

func nonEmptyStringPtr(s string) pulumi.StringPtrInput {
	if s == "" {
		return nil
	}
	return pulumi.String(s)
}

func buildContainerClusterArgs(
	clusterName string,
	projectPtr pulumi.StringPtrInput,
	spec GKEClusterArgs,
	networkInput, subnetworkInput pulumi.StringPtrInput,
	podsRange, svcsRange string,
	labels pulumi.StringMap,
	workloadPool pulumi.StringOutput,
) *container.ClusterArgs {
	ipAlloc := &container.ClusterIpAllocationPolicyArgs{}
	if podsRange != "" && svcsRange != "" {
		ipAlloc.ClusterSecondaryRangeName = pulumi.String(podsRange)
		ipAlloc.ServicesSecondaryRangeName = pulumi.String(svcsRange)
	}
	args := &container.ClusterArgs{
		Name:                   pulumi.String(clusterName),
		Project:                projectPtr,
		Location:               pulumi.String(spec.Zone),
		Network:                networkInput,
		Subnetwork:             subnetworkInput,
		NetworkingMode:         pulumi.String("VPC_NATIVE"),
		DatapathProvider:       pulumi.String("ADVANCED_DATAPATH"),
		RemoveDefaultNodePool:  pulumi.Bool(true),
		InitialNodeCount:       pulumi.Int(1),
		DeletionProtection:     pulumi.Bool(false),
		ResourceLabels:         labels,
		IpAllocationPolicy:     ipAlloc,
		WorkloadIdentityConfig: &container.ClusterWorkloadIdentityConfigArgs{WorkloadPool: workloadPool},
		CostManagementConfig:   &container.ClusterCostManagementConfigArgs{Enabled: pulumi.Bool(true)},
		LoggingConfig:          &container.ClusterLoggingConfigArgs{EnableComponents: pulumi.StringArray{pulumi.String("SYSTEM_COMPONENTS"), pulumi.String("WORKLOADS")}},
		MonitoringConfig: &container.ClusterMonitoringConfigArgs{
			EnableComponents:  pulumi.StringArray{pulumi.String("SYSTEM_COMPONENTS")},
			ManagedPrometheus: &container.ClusterMonitoringConfigManagedPrometheusArgs{Enabled: pulumi.Bool(false)},
		},
	}
	if spec.Network != nil && spec.Network.PrivateNodes {
		args.PrivateClusterConfig = &container.ClusterPrivateClusterConfigArgs{
			EnablePrivateNodes:    pulumi.Bool(true),
			EnablePrivateEndpoint: pulumi.Bool(false),
			MasterIpv4CidrBlock:   pulumi.String(gkePrivateMasterCIDR),
		}
	}
	return args
}

func extractClusterCACert(cluster *container.Cluster) pulumi.StringOutput {
	return cluster.MasterAuth.ClusterCaCertificate().ApplyT(func(ca *string) string {
		if ca == nil {
			return ""
		}
		return *ca
	}).(pulumi.StringOutput)
}

func createOptionalACMEDNSZone(
	ctx *pulumi.Context,
	name string,
	info core.AccountInfo,
	projectPtr pulumi.StringPtrInput,
	projectOut pulumi.StringOutput,
	acmeDNSZoneName string,
	labels pulumi.StringMap,
	apiDeps []pulumi.Resource,
	res *GKECluster,
) error {
	if acmeDNSZoneName == "" {
		res.ACMEClusterIssuer = pulumi.String("").ToStringOutput()
		res.ACMEDNSZoneName = pulumi.String("").ToStringOutput()
		res.ACMEDNSZoneID = pulumi.String("").ToStringOutput()
		res.ACMEDNSNameServers = pulumi.StringArray{}.ToStringArrayOutput()
		res.ACMEServiceAccountEmail = pulumi.String("").ToStringOutput()
		return nil
	}
	zone, err := dns.NewManagedZone(ctx, name+"-acme-dns-zone", &dns.ManagedZoneArgs{
		Project:      projectPtr,
		Name:         pulumi.String(core.BoundedName(info.CanonicalName+"-acme", 63)),
		DnsName:      pulumi.String(strings.TrimRight(acmeDNSZoneName, ".") + "."),
		Description:  pulumi.String("OpenBase isolated ACME DNS-01 challenge zone for " + info.CanonicalName),
		Visibility:   pulumi.String("public"),
		ForceDestroy: pulumi.Bool(true),
		Labels:       labels,
	}, pulumi.Parent(res), pulumi.DependsOn(apiDeps))
	if err != nil {
		return err
	}
	sa, err := serviceaccount.NewAccount(ctx, name+"-acme-sa", &serviceaccount.AccountArgs{
		Project:     projectPtr,
		AccountId:   pulumi.String(core.BoundedName(info.CanonicalName+"-acme", 30)),
		DisplayName: pulumi.String(core.BoundedName("cert-manager ACME DNS ("+name+")", 100)),
	}, pulumi.Parent(res), pulumi.DependsOn(apiDeps))
	if err != nil {
		return err
	}
	zoneIAM, err := dns.NewDnsManagedZoneIamMember(ctx, name+"-acme-dns-admin", &dns.DnsManagedZoneIamMemberArgs{
		Project:     projectPtr,
		ManagedZone: zone.Name,
		Role:        pulumi.String("roles/dns.admin"),
		Member:      pulumi.Sprintf("serviceAccount:%s", sa.Email),
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{zone, sa}))
	if err != nil {
		return err
	}
	saWI, err := serviceaccount.NewIAMMember(ctx, name+"-acme-wi-user", &serviceaccount.IAMMemberArgs{
		ServiceAccountId: sa.Name,
		Role:             pulumi.String("roles/iam.workloadIdentityUser"),
		Member:           pulumi.Sprintf("serviceAccount:%s.svc.id.goog[%s]", projectOut, gkeCertManagerSubject),
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{res.GKE, sa}))
	if err != nil {
		return err
	}
	res.ACMEDNSZone = zone
	res.ACMEServiceAccount = sa
	res.ACMEDNSIAMMember = zoneIAM
	res.ACMEWorkloadIdentityMember = saWI
	res.ACMEClusterIssuer = pulumi.String(DefaultGKEACMEIssuerName).ToStringOutput()
	res.ACMEDNSZoneName = pulumi.String(acmeDNSZoneName).ToStringOutput()
	res.ACMEDNSZoneID = zone.Name
	res.ACMEDNSNameServers = zone.NameServers
	res.ACMEServiceAccountEmail = sa.Email
	return nil
}

func boolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}
