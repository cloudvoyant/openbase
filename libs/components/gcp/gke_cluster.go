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
)

// Public API -----------------------------------------------------------------

var _ core.AccountResource = (*GKECluster)(nil)

const (
	// DefaultGKEZone is the default GCP zone for zonal GKE Standard clusters (eligible for free control plane).
	DefaultGKEZone = "us-east1-b"
	// DefaultGKESubnetCIDR is the default primary VPC subnetwork CIDR for dedicated custom GKE VPCs.
	DefaultGKESubnetCIDR = "10.20.0.0/20"
	// DefaultGKEPodsCIDR is the default secondary CIDR range allocated to GKE Pods.
	DefaultGKEPodsCIDR = "10.24.0.0/14"
	// DefaultGKEServicesCIDR is the default secondary CIDR range allocated to GKE Services.
	DefaultGKEServicesCIDR = "10.28.0.0/20"
	// DefaultGKEMasterCIDR is the default /28 control-plane CIDR used when EnablePrivateNodes is true.
	DefaultGKEMasterCIDR = "172.16.0.0/28"
	// DefaultGKEAppMachineType is the default Compute Engine machine type for the general application node pool.
	DefaultGKEAppMachineType = "e2-standard-2"
	// DefaultGKESandboxMachineType is the default Compute Engine machine type for the gVisor sandbox node pool.
	DefaultGKESandboxMachineType = "e2-standard-4"
	// DefaultGKENodeDiskType is the default GCE boot disk type (avoids GKE's 100 GB pd-balanced default).
	DefaultGKENodeDiskType = "pd-standard"
	// DefaultGKENodeDiskSizeGB is the default GCE node boot disk size in GiB.
	DefaultGKENodeDiskSizeGB = 50
	// DefaultGKEACMEIssuerName is the default cert-manager ClusterIssuer name exported when ACMEDNSZoneName is configured.
	DefaultGKEACMEIssuerName = "letsencrypt-dns"
)

// ErrInvalidGKEZone reports a Zone value that does not match "<region>-<zone>" (for example "us-east1-b").
var ErrInvalidGKEZone = errors.New("gcp: GKE Zone must be a GCP zone such as us-east1-b")

// GKEClusterArgs configures an account-level zonal GKE Standard cluster in infra/platform with a custom VPC, cost controls, Workload Identity, and optional gVisor/ACME resources.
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
	// NetworkName optionally reuses an existing VPC network; when empty, provisions a dedicated $0/mo custom VPC and subnet with Private Google Access.
	NetworkName string
	// SubnetworkName optionally selects an existing subnetwork inside NetworkName when NetworkName is set.
	SubnetworkName string
	// SubnetCIDR sets the primary subnetwork CIDR for the dedicated custom VPC (defaults to "10.20.0.0/20").
	SubnetCIDR string
	// PodsCIDR sets the secondary Pod CIDR range on the dedicated custom subnet (defaults to "10.24.0.0/14").
	PodsCIDR string
	// ServicesCIDR sets the secondary Service CIDR range on the dedicated custom subnet (defaults to "10.28.0.0/20").
	ServicesCIDR string
	// EnablePrivateNodes disables external node IPs and enables privateClusterConfig on the GKE cluster (defaults to false).
	EnablePrivateNodes bool
	// MasterIPV4CIDRBlock sets the /28 master CIDR block when EnablePrivateNodes is true (defaults to "172.16.0.0/28").
	MasterIPV4CIDRBlock string
	// ACMEDNSZoneName optionally provisions an isolated Cloud DNS zone (e.g. "acme.gcp.cloudvoyant.io") bound keylessly to cert-manager via Workload Identity.
	ACMEDNSZoneName string
	// ACMEClusterIssuerName sets the cert-manager ClusterIssuer name exported in ACMEClusterIssuer (defaults to "letsencrypt-dns").
	ACMEClusterIssuerName string
	// CertManagerNamespace sets the Kubernetes namespace of the cert-manager ServiceAccount bound to ACME DNS (defaults to "cert-manager").
	CertManagerNamespace string
	// CertManagerServiceAcct sets the Kubernetes ServiceAccount name bound to ACME DNS via Workload Identity (defaults to "cert-manager").
	CertManagerServiceAcct string
	// AppNodeMachineType sets the GCE machine type for the general app node pool (defaults to "e2-standard-2").
	AppNodeMachineType string
	// AppMinNodes sets the minimum node count for the general app node pool (defaults to 1).
	AppMinNodes int
	// AppMaxNodes sets the maximum autoscaling cap for the general app node pool (defaults to max(AppMinNodes, 3)).
	AppMaxNodes int
	// AppUseSpot enables GCE Spot VMs on the general app node pool (recommended true for E2E fixtures; defaults to false).
	AppUseSpot bool
	// NodeDiskType sets the GCE boot disk type for cluster nodes (defaults to "pd-standard").
	NodeDiskType string
	// NodeDiskSizeGB sets the GCE boot disk size in GiB for cluster nodes (defaults to 50).
	NodeDiskSizeGB int
	// SandboxMachineType sets the GCE machine type for the gVisor sandbox node pool (defaults to "e2-standard-4").
	SandboxMachineType string
	// SandboxMaxNodes sets the maximum autoscaling cap for the scale-to-zero gVisor sandbox node pool (defaults to 4; min is fixed at 0).
	SandboxMaxNodes int
	// SandboxUseSpot controls GCE Spot VMs on the gVisor sandbox node pool (defaults to true).
	SandboxUseSpot *bool
	// EnableGVisorPool provisions the tainted scale-to-zero Spot gVisor sandbox node pool when true.
	EnableGVisorPool bool
	// EnableCostAllocation enables GKE Cost Allocation (costManagementConfig.enabled) for BigQuery/Cloud Billing attribution (defaults to true).
	EnableCostAllocation *bool
	// EnableManagedPrometheus enables GKE Managed Service for Prometheus (defaults to false to keep telemetry lean).
	EnableManagedPrometheus bool
	// EnableDataplaneV2 enables GKE Dataplane v2 (ADVANCED_DATAPATH) for native Kubernetes NetworkPolicy enforcement (defaults to true).
	EnableDataplaneV2 *bool
	// DeletionProtection controls GKE cluster-level deletionProtection (defaults to false so ephemeral/E2E clusters destroy cleanly).
	DeletionProtection *bool
	// K8s optionally provisions and exports a wired *k8s.Cluster component directly from this GKECluster.
	K8s *k8s.ClusterArgs
	// K8sClusterName optionally sets the logical alias for the wired k8s.Cluster when K8s is non-nil (defaults to "k8s").
	K8sClusterName string
	// ExtraLabels appends additional GCP resource labels (such as openbase-e2e and openbase-expires-at TTL labels) to the cluster, node pools, and DNS zone.
	ExtraLabels map[string]string
}

// GKECluster is the provisioned account-level GKE Standard cluster handle satisfying core.AccountResource.
type GKECluster struct {
	pulumi.ResourceState
	core.AccountMeta

	// EnabledServices lists the GCP APIs enabled by this component (compute, container, and optional dns).
	EnabledServices []*projects.Service
	// Network is the dedicated custom-mode GCP VPC provisioned when NetworkName is omitted (nil when reusing an existing VPC).
	Network *compute.Network
	// Subnetwork is the dedicated regional GCP subnetwork with Private Google Access and Pod/Service secondary ranges.
	Subnetwork *compute.Subnetwork
	// GKE is the underlying zonal GKE Standard container.Cluster resource.
	GKE *container.Cluster
	// AppNodePool is the autoscaling general application container.NodePool.
	AppNodePool *container.NodePool
	// SandboxNodePool is the optional tainted scale-to-zero Spot gVisor container.NodePool (nil when EnableGVisorPool is false).
	SandboxNodePool *container.NodePool
	// ACMEDNSZone is the optional isolated Cloud DNS ManagedZone for keyless DNS-01 ACME challenges.
	ACMEDNSZone *dns.ManagedZone
	// ACMEServiceAccount is the optional dedicated GCP service account bound to cert-manager via Workload Identity.
	ACMEServiceAccount *serviceaccount.Account
	// ACMEDNSIAMMember is the zone-scoped roles/dns.admin IAM binding on ACMEDNSZone (never project-wide).
	ACMEDNSIAMMember *dns.DnsManagedZoneIamMember
	// ACMEWorkloadIdentityMember binds cert-manager's K8s SA to ACMEServiceAccount via roles/iam.workloadIdentityUser.
	ACMEWorkloadIdentityMember *serviceaccount.IAMMember
	// Cluster is the optional wired *k8s.Cluster provisioned when GKEClusterArgs.K8s is non-nil.
	Cluster *k8s.Cluster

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
	// ACMEClusterIssuer is the cert-manager ClusterIssuer name (empty when ACMEDNSZoneName is omitted).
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

// NewGKECluster provisions an account-level zonal GKE Standard cluster satisfying core.AccountResource.
func NewGKECluster(ctx *pulumi.Context, name string, args *GKEClusterArgs, opts ...pulumi.ResourceOption) (*GKECluster, error) {
	if args == nil {
		args = &GKEClusterArgs{}
	}
	name = defaultStr(name, "gke")
	spec, region, err := normalizeGKEClusterArgs(*args)
	if err != nil {
		return nil, err
	}
	orgScope := core.OrgScope(spec.Org, ctx.Organization())
	res := &GKECluster{
		Zone:   pulumi.String(spec.Zone).ToStringOutput(),
		Region: pulumi.String(region).ToStringOutput(),
	}
	info, err := core.InitAccount(ctx, "openbase:gcp:GKECluster", "gcp-gke-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionGKECluster(ctx, name, region, info, spec, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildGKEClusterLink(info, res))
	return res, registerGKEClusterOutputs(ctx, res)
}

// LookupGKECluster resolves a gcp.GKECluster by optional alias name from an infra/platform ScopeRef.
func LookupGKECluster(plat *core.ScopeRef, name ...string) *GKEClusterRef {
	if plat == nil {
		return nil
	}
	return &GKEClusterRef{
		ClusterName:             pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "clusterName")).(pulumi.StringOutput),
		GCPProject:              pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "gcpProject")).(pulumi.StringOutput),
		GCPProjectNumber:        pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "gcpProjectNumber")).(pulumi.StringOutput),
		Zone:                    pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "zone")).(pulumi.StringOutput),
		Region:                  pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "region")).(pulumi.StringOutput),
		NetworkName:             pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "networkName")).(pulumi.StringOutput),
		SubnetworkName:          pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "subnetworkName")).(pulumi.StringOutput),
		Endpoint:                pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "endpoint")).(pulumi.StringOutput),
		Kubeconfig:              pulumi.ToSecret(plat.ManifestAttr("gcp-gke-cluster", name, "kubeconfig")).(pulumi.StringOutput),
		WorkloadIdentityPool:    pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "workloadIdentityPool")).(pulumi.StringOutput),
		ACMEClusterIssuer:       pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeClusterIssuer")).(pulumi.StringOutput),
		ACMEDNSZoneName:         pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeDnsZoneName")).(pulumi.StringOutput),
		ACMEServiceAccountEmail: pulumi.Unsecret(plat.ManifestAttr("gcp-gke-cluster", name, "acmeServiceAccountEmail")).(pulumi.StringOutput),
	}
}

// K8sClusterArgs builds a k8s.ClusterArgs pre-populated with this GKECluster's Kubeconfig, WorkloadIdentityPool, GCPProjectNumber, and ACMEClusterIssuer.
func (g *GKECluster) K8sClusterArgs(overrides *k8s.ClusterArgs) *k8s.ClusterArgs {
	out := &k8s.ClusterArgs{}
	if overrides != nil {
		*out = *overrides
	}
	if g == nil {
		return out
	}
	if out.Kubeconfig == nil {
		out.Kubeconfig = g.Kubeconfig
	}
	if out.WorkloadIdentityPool == nil {
		out.WorkloadIdentityPool = g.WorkloadIdentityPool
	}
	if out.GCPProjectNumber == nil {
		out.GCPProjectNumber = g.GCPProjectNumber
	}
	return out
}

// Private helpers ------------------------------------------------------------

type gkeNetworkPlan struct {
	networkInput    pulumi.StringPtrInput
	subnetworkInput pulumi.StringPtrInput
	networkNameOut  pulumi.StringOutput
	subnetNameOut   pulumi.StringOutput
	podsRangeName   string
	svcsRangeName   string
	deps            []pulumi.Resource
}

func normalizeGKEClusterArgs(spec GKEClusterArgs) (GKEClusterArgs, string, error) {
	spec.Zone = defaultStr(strings.TrimSpace(spec.Zone), DefaultGKEZone)
	region, err := gkeRegionFromZone(spec.Zone)
	if err != nil {
		return spec, "", err
	}
	spec.SubnetCIDR = defaultStr(strings.TrimSpace(spec.SubnetCIDR), DefaultGKESubnetCIDR)
	spec.PodsCIDR = defaultStr(strings.TrimSpace(spec.PodsCIDR), DefaultGKEPodsCIDR)
	spec.ServicesCIDR = defaultStr(strings.TrimSpace(spec.ServicesCIDR), DefaultGKEServicesCIDR)
	spec.MasterIPV4CIDRBlock = defaultStr(strings.TrimSpace(spec.MasterIPV4CIDRBlock), DefaultGKEMasterCIDR)
	spec.AppNodeMachineType = defaultStr(strings.TrimSpace(spec.AppNodeMachineType), DefaultGKEAppMachineType)
	spec.SandboxMachineType = defaultStr(strings.TrimSpace(spec.SandboxMachineType), DefaultGKESandboxMachineType)
	spec.NodeDiskType = defaultStr(strings.TrimSpace(spec.NodeDiskType), DefaultGKENodeDiskType)
	if spec.NodeDiskSizeGB <= 0 {
		spec.NodeDiskSizeGB = DefaultGKENodeDiskSizeGB
	}
	if spec.AppMinNodes <= 0 {
		spec.AppMinNodes = 1
	}
	if spec.AppMaxNodes < spec.AppMinNodes {
		spec.AppMaxNodes = max(spec.AppMinNodes, 3)
	}
	if spec.SandboxMaxNodes <= 0 {
		spec.SandboxMaxNodes = 4
	}
	spec.CertManagerNamespace = defaultStr(strings.TrimSpace(spec.CertManagerNamespace), "cert-manager")
	spec.CertManagerServiceAcct = defaultStr(strings.TrimSpace(spec.CertManagerServiceAcct), "cert-manager")
	spec.ACMEDNSZoneName = core.NormalizeDomain(spec.ACMEDNSZoneName)
	if spec.ACMEDNSZoneName != "" {
		spec.ACMEClusterIssuerName = defaultStr(strings.TrimSpace(spec.ACMEClusterIssuerName), DefaultGKEACMEIssuerName)
	}
	return spec, region, nil
}

func gkeRegionFromZone(zone string) (string, error) {
	parts := strings.Split(zone, "-")
	if len(parts) < 3 || parts[len(parts)-1] == "" {
		return "", fmt.Errorf("%w: %q", ErrInvalidGKEZone, zone)
	}
	return strings.Join(parts[:len(parts)-1], "-"), nil
}

func provisionGKECluster(
	ctx *pulumi.Context,
	name, region string,
	info core.AccountInfo,
	spec GKEClusterArgs,
	res *GKECluster,
) error {
	projectPtr, projectOut, projectNumOut, baseDomainOut := resolveGKEAccountDefaults(spec)
	res.GCPProject = projectOut
	res.GCPProjectNumber = projectNumOut
	res.WorkloadIdentityPool = buildWorkloadIdentityPoolOutput(projectOut)

	apiDeps, err := enableGKEClusterServices(ctx, name, projectPtr, spec.ACMEDNSZoneName != "", res)
	if err != nil {
		return err
	}
	netPlan, err := provisionGKENetwork(ctx, name, region, info, projectPtr, spec, apiDeps, res)
	if err != nil {
		return err
	}
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)
	if err := createZonalGKECluster(ctx, name, info, projectPtr, spec, netPlan, labels, apiDeps, res); err != nil {
		return err
	}
	if err := createGKENodePools(ctx, name, projectPtr, spec, labels, res); err != nil {
		return err
	}
	if err := createOptionalACMEDNSZone(ctx, name, info, projectPtr, projectOut, spec, labels, apiDeps, res); err != nil {
		return err
	}
	return createOptionalWiredK8sCluster(ctx, info, spec, baseDomainOut, res)
}

func resolveGKEAccountDefaults(spec GKEClusterArgs) (
	pulumi.StringPtrInput,
	pulumi.StringOutput,
	pulumi.StringOutput,
	pulumi.StringOutput,
) {
	var acc gcpAccountData
	if spec.Account != nil {
		acc = spec.Account.gcpAccountValues()
	}
	projectPtr := spec.GCPProject
	if projectPtr == nil && isOutputSet(acc.gcpProject) {
		projectPtr = nonEmptyStrPtrOutput(acc.gcpProject)
	}
	projectOut := ptrInputToStringOutput(projectPtr)
	projectNumOut := pulumi.String(strings.TrimSpace(spec.GCPProjectNumber)).ToStringOutput()
	if strings.TrimSpace(spec.GCPProjectNumber) == "" && isOutputSet(acc.gcpProjectNumber) {
		projectNumOut = acc.gcpProjectNumber
	}
	baseDomainOut := pulumi.String("").ToStringOutput()
	if isOutputSet(acc.baseDomain) {
		baseDomainOut = acc.baseDomain
	}
	return projectPtr, projectOut, projectNumOut, baseDomainOut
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

func enableGKEClusterServices(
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
		short := strings.TrimSuffix(api, ".googleapis.com")
		svc, err := projects.NewService(ctx, fmt.Sprintf("%s-api-%s", name, short), &projects.ServiceArgs{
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

func provisionGKENetwork(
	ctx *pulumi.Context,
	name, region string,
	info core.AccountInfo,
	projectPtr pulumi.StringPtrInput,
	spec GKEClusterArgs,
	apiDeps []pulumi.Resource,
	res *GKECluster,
) (gkeNetworkPlan, error) {
	if strings.TrimSpace(spec.NetworkName) != "" {
		plan := gkeNetworkPlan{
			networkInput:   pulumi.String(strings.TrimSpace(spec.NetworkName)),
			networkNameOut: pulumi.String(strings.TrimSpace(spec.NetworkName)).ToStringOutput(),
			subnetNameOut:  pulumi.String(strings.TrimSpace(spec.SubnetworkName)).ToStringOutput(),
		}
		if sub := strings.TrimSpace(spec.SubnetworkName); sub != "" {
			plan.subnetworkInput = pulumi.String(sub)
		}
		res.NetworkName = plan.networkNameOut
		res.SubnetworkName = plan.subnetNameOut
		return plan, nil
	}

	netName := core.BoundedName(info.CanonicalName+"-vpc", 63)
	net, err := compute.NewNetwork(ctx, name+"-vpc", &compute.NetworkArgs{
		Project:               projectPtr,
		Name:                  pulumi.String(netName),
		AutoCreateSubnetworks: pulumi.Bool(false),
		RoutingMode:           pulumi.String("REGIONAL"),
		Description:           pulumi.String("OpenBase dedicated custom VPC for GKE cluster " + info.CanonicalName),
	}, pulumi.Parent(res), pulumi.DependsOn(apiDeps))
	if err != nil {
		return gkeNetworkPlan{}, err
	}
	res.Network = net

	podsRange := core.BoundedName(info.CanonicalName+"-pods", 63)
	svcsRange := core.BoundedName(info.CanonicalName+"-services", 63)
	subName := core.BoundedName(info.CanonicalName+"-subnet", 63)
	sub, err := compute.NewSubnetwork(ctx, name+"-subnet", &compute.SubnetworkArgs{
		Project:               projectPtr,
		Name:                  pulumi.String(subName),
		Region:                pulumi.String(region),
		Network:               net.ID(),
		IpCidrRange:           pulumi.String(spec.SubnetCIDR),
		PrivateIpGoogleAccess: pulumi.Bool(true),
		SecondaryIpRanges: compute.SubnetworkSecondaryIpRangeArray{
			&compute.SubnetworkSecondaryIpRangeArgs{
				RangeName:   pulumi.String(podsRange),
				IpCidrRange: pulumi.String(spec.PodsCIDR),
			},
			&compute.SubnetworkSecondaryIpRangeArgs{
				RangeName:   pulumi.String(svcsRange),
				IpCidrRange: pulumi.String(spec.ServicesCIDR),
			},
		},
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{net}))
	if err != nil {
		return gkeNetworkPlan{}, err
	}
	res.Subnetwork = sub
	res.NetworkName = net.Name
	res.SubnetworkName = sub.Name
	return gkeNetworkPlan{
		networkInput:    net.SelfLink,
		subnetworkInput: sub.SelfLink,
		networkNameOut:  net.Name,
		subnetNameOut:   sub.Name,
		podsRangeName:   podsRange,
		svcsRangeName:   svcsRange,
		deps:            []pulumi.Resource{net, sub},
	}, nil
}

func createZonalGKECluster(
	ctx *pulumi.Context,
	name string,
	info core.AccountInfo,
	projectPtr pulumi.StringPtrInput,
	spec GKEClusterArgs,
	netPlan gkeNetworkPlan,
	labels pulumi.StringMap,
	apiDeps []pulumi.Resource,
	res *GKECluster,
) error {
	clusterName := core.BoundedName(info.CanonicalName, 40)
	deps := append(append([]pulumi.Resource(nil), apiDeps...), netPlan.deps...)
	args := buildContainerClusterArgs(clusterName, projectPtr, spec, netPlan, labels, res.WorkloadIdentityPool)
	cluster, err := container.NewCluster(ctx, name+"-cluster", args, pulumi.Parent(res), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	res.GKE = cluster
	res.ClusterName = cluster.Name
	res.Endpoint = cluster.Endpoint
	res.ClusterCACertificate = cluster.MasterAuth.ClusterCaCertificate().ApplyT(func(ca *string) string {
		if ca == nil {
			return ""
		}
		return *ca
	}).(pulumi.StringOutput)
	res.Kubeconfig = renderGKEKubeconfig(cluster.Name, cluster.Endpoint, res.ClusterCACertificate)
	return nil
}

func buildContainerClusterArgs(
	clusterName string,
	projectPtr pulumi.StringPtrInput,
	spec GKEClusterArgs,
	netPlan gkeNetworkPlan,
	labels pulumi.StringMap,
	workloadPool pulumi.StringOutput,
) *container.ClusterArgs {
	costAlloc := boolOrDefault(spec.EnableCostAllocation, true)
	dataplaneV2 := boolOrDefault(spec.EnableDataplaneV2, true)
	deletionProt := boolOrDefault(spec.DeletionProtection, false)

	args := &container.ClusterArgs{
		Name:                  pulumi.String(clusterName),
		Project:               projectPtr,
		Location:              pulumi.String(spec.Zone),
		Network:               netPlan.networkInput,
		Subnetwork:            netPlan.subnetworkInput,
		NetworkingMode:        pulumi.String("VPC_NATIVE"),
		RemoveDefaultNodePool: pulumi.Bool(true),
		InitialNodeCount:      pulumi.Int(1),
		DeletionProtection:    pulumi.Bool(deletionProt),
		ResourceLabels:        labels,
		IpAllocationPolicy:    buildGKEIPAllocationPolicy(netPlan),
		WorkloadIdentityConfig: &container.ClusterWorkloadIdentityConfigArgs{
			WorkloadPool: workloadPool,
		},
		CostManagementConfig: &container.ClusterCostManagementConfigArgs{
			Enabled: pulumi.Bool(costAlloc),
		},
		LoggingConfig: &container.ClusterLoggingConfigArgs{
			EnableComponents: pulumi.StringArray{
				pulumi.String("SYSTEM_COMPONENTS"),
				pulumi.String("WORKLOADS"),
			},
		},
		MonitoringConfig: &container.ClusterMonitoringConfigArgs{
			EnableComponents: pulumi.StringArray{
				pulumi.String("SYSTEM_COMPONENTS"),
			},
			ManagedPrometheus: &container.ClusterMonitoringConfigManagedPrometheusArgs{
				Enabled: pulumi.Bool(spec.EnableManagedPrometheus),
			},
		},
	}
	if dataplaneV2 {
		args.DatapathProvider = pulumi.String("ADVANCED_DATAPATH")
	}
	if spec.EnablePrivateNodes {
		args.PrivateClusterConfig = &container.ClusterPrivateClusterConfigArgs{
			EnablePrivateNodes:    pulumi.Bool(true),
			EnablePrivateEndpoint: pulumi.Bool(false),
			MasterIpv4CidrBlock:   pulumi.String(spec.MasterIPV4CIDRBlock),
		}
	}
	return args
}

func buildGKEIPAllocationPolicy(netPlan gkeNetworkPlan) *container.ClusterIpAllocationPolicyArgs {
	if netPlan.podsRangeName != "" && netPlan.svcsRangeName != "" {
		return &container.ClusterIpAllocationPolicyArgs{
			ClusterSecondaryRangeName:  pulumi.String(netPlan.podsRangeName),
			ServicesSecondaryRangeName: pulumi.String(netPlan.svcsRangeName),
		}
	}
	return &container.ClusterIpAllocationPolicyArgs{}
}

func createGKENodePools(
	ctx *pulumi.Context,
	name string,
	projectPtr pulumi.StringPtrInput,
	spec GKEClusterArgs,
	labels pulumi.StringMap,
	res *GKECluster,
) error {
	appPool, err := container.NewNodePool(ctx, name+"-app-pool", &container.NodePoolArgs{
		Name:             pulumi.String("app-pool"),
		Project:          projectPtr,
		Location:         pulumi.String(spec.Zone),
		Cluster:          res.GKE.Name,
		InitialNodeCount: pulumi.Int(spec.AppMinNodes),
		Autoscaling: &container.NodePoolAutoscalingArgs{
			MinNodeCount: pulumi.Int(spec.AppMinNodes),
			MaxNodeCount: pulumi.Int(spec.AppMaxNodes),
		},
		Management: &container.NodePoolManagementArgs{
			AutoRepair:  pulumi.Bool(true),
			AutoUpgrade: pulumi.Bool(true),
		},
		NodeConfig: &container.NodePoolNodeConfigArgs{
			MachineType:    pulumi.String(spec.AppNodeMachineType),
			DiskType:       pulumi.String(spec.NodeDiskType),
			DiskSizeGb:     pulumi.Int(spec.NodeDiskSizeGB),
			Spot:           pulumi.Bool(spec.AppUseSpot),
			ImageType:      pulumi.String("COS_CONTAINERD"),
			ResourceLabels: labels,
			Labels: pulumi.StringMap{
				"openbase.io/pool": pulumi.String("app"),
			},
			OauthScopes: pulumi.StringArray{
				pulumi.String("https://www.googleapis.com/auth/cloud-platform"),
			},
			WorkloadMetadataConfig: &container.NodePoolNodeConfigWorkloadMetadataConfigArgs{
				Mode: pulumi.String("GKE_METADATA"),
			},
		},
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{res.GKE}))
	if err != nil {
		return err
	}
	res.AppNodePool = appPool

	if !spec.EnableGVisorPool {
		return nil
	}
	sandboxSpot := boolOrDefault(spec.SandboxUseSpot, true)
	sbPool, err := container.NewNodePool(ctx, name+"-gvisor-pool", &container.NodePoolArgs{
		Name:             pulumi.String("gvisor-pool"),
		Project:          projectPtr,
		Location:         pulumi.String(spec.Zone),
		Cluster:          res.GKE.Name,
		InitialNodeCount: pulumi.Int(0),
		Autoscaling: &container.NodePoolAutoscalingArgs{
			MinNodeCount: pulumi.Int(0),
			MaxNodeCount: pulumi.Int(spec.SandboxMaxNodes),
		},
		Management: &container.NodePoolManagementArgs{
			AutoRepair:  pulumi.Bool(true),
			AutoUpgrade: pulumi.Bool(true),
		},
		NodeConfig: &container.NodePoolNodeConfigArgs{
			MachineType:    pulumi.String(spec.SandboxMachineType),
			DiskType:       pulumi.String(spec.NodeDiskType),
			DiskSizeGb:     pulumi.Int(spec.NodeDiskSizeGB),
			Spot:           pulumi.Bool(sandboxSpot),
			ImageType:      pulumi.String("COS_CONTAINERD"),
			ResourceLabels: labels,
			Labels: pulumi.StringMap{
				"cloud.google.com/gke-sandbox": pulumi.String("true"),
				"openbase.io/pool":             pulumi.String("sandbox"),
			},
			SandboxConfig: &container.NodePoolNodeConfigSandboxConfigArgs{
				SandboxType: pulumi.String("gvisor"),
			},
			Taints: container.NodePoolNodeConfigTaintArray{
				&container.NodePoolNodeConfigTaintArgs{
					Key:    pulumi.String("sandbox.gke.io/runtime"),
					Value:  pulumi.String("gvisor"),
					Effect: pulumi.String("NO_SCHEDULE"),
				},
			},
			OauthScopes: pulumi.StringArray{
				pulumi.String("https://www.googleapis.com/auth/cloud-platform"),
			},
			WorkloadMetadataConfig: &container.NodePoolNodeConfigWorkloadMetadataConfigArgs{
				Mode: pulumi.String("GKE_METADATA"),
			},
		},
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{res.GKE, appPool}))
	if err != nil {
		return err
	}
	res.SandboxNodePool = sbPool
	return nil
}

func createOptionalACMEDNSZone(
	ctx *pulumi.Context,
	name string,
	info core.AccountInfo,
	projectPtr pulumi.StringPtrInput,
	projectOut pulumi.StringOutput,
	spec GKEClusterArgs,
	labels pulumi.StringMap,
	apiDeps []pulumi.Resource,
	res *GKECluster,
) error {
	if spec.ACMEDNSZoneName == "" {
		res.ACMEClusterIssuer = pulumi.String("").ToStringOutput()
		res.ACMEDNSZoneName = pulumi.String("").ToStringOutput()
		res.ACMEDNSZoneID = pulumi.String("").ToStringOutput()
		res.ACMEDNSNameServers = pulumi.StringArray{}.ToStringArrayOutput()
		res.ACMEServiceAccountEmail = pulumi.String("").ToStringOutput()
		return nil
	}

	zoneID := core.BoundedName(info.CanonicalName+"-acme", 63)
	dnsName := strings.TrimRight(spec.ACMEDNSZoneName, ".") + "."
	zone, err := dns.NewManagedZone(ctx, name+"-acme-dns-zone", &dns.ManagedZoneArgs{
		Project:      projectPtr,
		Name:         pulumi.String(zoneID),
		DnsName:      pulumi.String(dnsName),
		Description:  pulumi.String("OpenBase isolated ACME DNS-01 challenge zone for " + info.CanonicalName),
		Visibility:   pulumi.String("public"),
		ForceDestroy: pulumi.Bool(true),
		Labels:       labels,
	}, pulumi.Parent(res), pulumi.DependsOn(apiDeps))
	if err != nil {
		return err
	}

	saAccountID := core.BoundedName(info.CanonicalName+"-acme", 30)
	sa, err := serviceaccount.NewAccount(ctx, name+"-acme-sa", &serviceaccount.AccountArgs{
		Project:     projectPtr,
		AccountId:   pulumi.String(saAccountID),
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

	wiMember := pulumi.Sprintf(
		"serviceAccount:%s.svc.id.goog[%s/%s]",
		projectOut,
		spec.CertManagerNamespace,
		spec.CertManagerServiceAcct,
	)
	saWI, err := serviceaccount.NewIAMMember(ctx, name+"-acme-wi-user", &serviceaccount.IAMMemberArgs{
		ServiceAccountId: sa.Name,
		Role:             pulumi.String("roles/iam.workloadIdentityUser"),
		Member:           wiMember,
	}, pulumi.Parent(res), pulumi.DependsOn([]pulumi.Resource{res.GKE, sa}))
	if err != nil {
		return err
	}

	res.ACMEDNSZone = zone
	res.ACMEServiceAccount = sa
	res.ACMEDNSIAMMember = zoneIAM
	res.ACMEWorkloadIdentityMember = saWI
	res.ACMEClusterIssuer = pulumi.String(spec.ACMEClusterIssuerName).ToStringOutput()
	res.ACMEDNSZoneName = pulumi.String(spec.ACMEDNSZoneName).ToStringOutput()
	res.ACMEDNSZoneID = zone.Name
	res.ACMEDNSNameServers = zone.NameServers
	res.ACMEServiceAccountEmail = sa.Email
	return nil
}

func createOptionalWiredK8sCluster(
	ctx *pulumi.Context,
	info core.AccountInfo,
	spec GKEClusterArgs,
	baseDomainOut pulumi.StringOutput,
	res *GKECluster,
) error {
	if spec.K8s == nil {
		return nil
	}
	k8sArgs := res.K8sClusterArgs(spec.K8s)
	if k8sArgs.Org == "" {
		k8sArgs.Org = info.Org
	}
	if k8sArgs.BaseDomain == nil && isOutputSet(baseDomainOut) {
		k8sArgs.BaseDomain = baseDomainOut
	}
	if k8sArgs.TLSClusterIssuer == "" && spec.ACMEClusterIssuerName != "" {
		k8sArgs.TLSClusterIssuer = spec.ACMEClusterIssuerName
	}
	deps := []pulumi.Resource{res.GKE, res.AppNodePool}
	if res.SandboxNodePool != nil {
		deps = append(deps, res.SandboxNodePool)
	}
	k8sName := defaultStr(strings.TrimSpace(spec.K8sClusterName), "k8s")
	cluster, err := k8s.NewCluster(ctx, k8sName, k8sArgs, pulumi.Parent(res), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	res.Cluster = cluster
	return nil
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
	return pulumi.ToSecret(raw).(pulumi.StringOutput)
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

func registerGKEClusterOutputs(ctx *pulumi.Context, res *GKECluster) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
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

func boolOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}
