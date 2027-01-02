package openbase

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	appsv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apps/v1"
	corev1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/core/v1"
	helm "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/helm/v3"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	rbacv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/rbac/v1"
	yamlv2 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/yaml/v2"
	"github.com/pulumi/pulumi-random/sdk/v4/go/random"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/openbase/internal/crds"
	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var (
	_ core.AccountResource = (*ManagedCluster)(nil)
	_ ManagedClusterInput  = (*ManagedCluster)(nil)
	_ ManagedClusterInput  = (*ManagedClusterRef)(nil)
	_ core.ClusterTarget   = kubeconfigTarget{}
	_ core.IdentityBroker  = clusterWorkloadIdentityBroker{}
)

const (
	// DefaultEnvoyGatewayVersion is the pinned Apache-2.0 Envoy Gateway Helm chart version installed by openbase.NewManagedCluster.
	DefaultEnvoyGatewayVersion = "v1.10.1"
	// DefaultCertManagerVersion is the pinned Apache-2.0 cert-manager Helm chart version installed by openbase.NewManagedCluster.
	DefaultCertManagerVersion = "v1.22.0"
	// DefaultKnativeServingVersion is the pinned Apache-2.0 Knative Serving release version installed by openbase.NewManagedCluster.
	DefaultKnativeServingVersion = "knative-v1.24.2"
	// DefaultKnativeNetGatewayVersion is the pinned Apache-2.0 Knative net-gateway-api release version installed by openbase.NewManagedCluster.
	DefaultKnativeNetGatewayVersion = "knative-v1.24.1"
	// DefaultAgentSandboxVersion is the pinned Apache-2.0 kubernetes-sigs/agent-sandbox release version installed by openbase.NewManagedCluster.
	DefaultAgentSandboxVersion = "v1.0.15"
	// DefaultACMEClusterIssuerName is the default cert-manager ClusterIssuer name provisioned for DNS-01 + HTTP-01 TLS.
	DefaultACMEClusterIssuerName = "letsencrypt-dns"
	// DefaultGatewayClassName is the default Envoy Gateway GatewayClass name.
	DefaultGatewayClassName = "eg"
	// DefaultGatewayNamespace is the default namespace hosting OpenBase cluster Gateways.
	DefaultGatewayNamespace = "openbase-gateway"
	// DefaultBypassHeaderName is the default HTTP header carrying the OpenBase protection bypass secret.
	DefaultBypassHeaderName = "x-openbase-protection-bypass"
	// DefaultOIDCCookieSuffix is the default Envoy Gateway oidc.cookieNames.suffix shared between the callback route and service SecurityPolicies.
	DefaultOIDCCookieSuffix = crds.DefaultOIDCCookieSuffix
	// DefaultCPURequest is the default pod CPU request stamped for LimitRange and GKE Cost Allocation.
	DefaultCPURequest = "100m"
	// DefaultMemoryRequest is the default pod memory request stamped for LimitRange and GKE Cost Allocation.
	DefaultMemoryRequest = "256Mi"
	// DefaultCPULimit is the default pod CPU limit configured in stack-root LimitRange objects.
	DefaultCPULimit = "1"
	// DefaultMemoryLimit is the default pod memory limit configured in stack-root LimitRange objects.
	DefaultMemoryLimit = "1Gi"
	// DefaultEnvoyControllerCPURequest is the default CPU request for the Envoy Gateway controller Deployment.
	DefaultEnvoyControllerCPURequest = "25m"
	// DefaultEnvoyControllerMemoryRequest is the default memory request for the Envoy Gateway controller Deployment.
	DefaultEnvoyControllerMemoryRequest = "128Mi"
	// DefaultEnvoyControllerCPULimit is the default burst CPU limit for the Envoy Gateway controller Deployment.
	DefaultEnvoyControllerCPULimit = "1"
	// DefaultEnvoyControllerMemoryLimit is the default memory limit for the Envoy Gateway controller Deployment.
	DefaultEnvoyControllerMemoryLimit = "1Gi"
	// DefaultEnvoyProxyCPURequest is the default CPU request for EnvoyProxy data-plane containers (PublicGateway and knative-local-gateway).
	DefaultEnvoyProxyCPURequest = "50m"
	// DefaultEnvoyProxyMemoryRequest is the default memory request for EnvoyProxy data-plane containers.
	DefaultEnvoyProxyMemoryRequest = "128Mi"
	// DefaultEnvoyProxyCPULimit is the default burst CPU limit for EnvoyProxy data-plane containers.
	DefaultEnvoyProxyCPULimit = "1"
	// DefaultEnvoyProxyMemoryLimit is the default memory limit for EnvoyProxy data-plane containers.
	DefaultEnvoyProxyMemoryLimit = "512Mi"
)

var (
	// ErrTargetRequired reports a missing Target on ManagedClusterArgs.
	ErrTargetRequired = errors.New("openbase: ManagedClusterArgs.Target is required")
	// ErrUnsupportedOrchestrator reports a ClusterTarget returning an orchestrator not yet supported by openbase.NewManagedCluster.
	ErrUnsupportedOrchestrator = errors.New("openbase: unsupported cluster orchestrator")
	// ErrProjectNotAllowed reports deploying a Service or SandboxPool from a project not permitted by ManagedClusterArgs.AllowedProjects.
	ErrProjectNotAllowed = errors.New("openbase: project is not allowed on this cluster")
)

// ManagedClusterInput is satisfied by in-memory *ManagedCluster handles and cross-stack *ManagedClusterRef lookups.
type ManagedClusterInput interface {
	openbaseClusterValues() managedClusterData
}

// AuthConfig configures Envoy Gateway SecurityPolicy authentication for authenticated, internal, and protected preview services.
type AuthConfig struct {
	// OIDC configures interactive browser OAuth2/OIDC login (such as Google Workspace Internal OIDC).
	OIDC *OIDCAuthConfig
	// JWT configures Bearer JWT validation via remote JWKS (such as Kinde, GitHub Actions OIDC, or M2M tokens).
	JWT *JWTAuthConfig
	// Bypass configures API-key header bypass for CI and automated smoke tests.
	Bypass *BypassAuthConfig
	// PublicPaths lists URL path prefixes (such as "/healthz" or "/grpc.health.v1.Health/") exempted from Gateway auth.
	PublicPaths []string
}

// OIDCAuthConfig configures browser OAuth2/OIDC login on an Envoy Gateway SecurityPolicy.
type OIDCAuthConfig struct {
	// IssuerURL is the OIDC discovery issuer URL (for example "https://accounts.google.com").
	IssuerURL pulumi.StringInput
	// ClientID is the OAuth2/OIDC client ID registered with the identity provider.
	ClientID pulumi.StringInput
	// ClientSecret is the OAuth2/OIDC client secret stored in a Kubernetes Secret for Envoy Gateway.
	ClientSecret pulumi.StringInput
	// RedirectURL optionally overrides the fixed OAuth2 callback URL (e.g. "https://auth.based.cloudvoyant.io/oauth2/callback") for IdPs like Google Workspace that disallow wildcard redirect URIs.
	RedirectURL pulumi.StringInput
	// CookieDomain optionally scopes Envoy Gateway's OIDC session cookie to a shared parent domain (e.g. "based.cloudvoyant.io") so one fixed callback host authenticates all subdomains.
	CookieDomain pulumi.StringInput
	// CookieSuffix optionally overrides Envoy Gateway's oidc.cookieNames.suffix (defaults to DefaultOIDCCookieSuffix "openbase") so the shared callback SecurityPolicy and all protected service SecurityPolicies share OAuth2 cookies across namespaces.
	CookieSuffix string
	// AuthorizationEndpoint optionally overrides the OIDC discovery authorization endpoint URL.
	AuthorizationEndpoint pulumi.StringInput
	// TokenEndpoint optionally overrides the OIDC discovery token endpoint URL.
	TokenEndpoint pulumi.StringInput
}

// JWTAuthConfig configures Bearer JWT validation via JWKS on an Envoy Gateway SecurityPolicy (works on both HTTP/1.1 and gRPC h2c).
type JWTAuthConfig struct {
	// IssuerURL is the JWT issuer URL (such as a Kinde tenant IssuerURL or CI OIDC issuer).
	IssuerURL pulumi.StringInput
	// JWKSURI optionally overrides the remote JWKS URI (defaults to "<IssuerURL>/.well-known/jwks.json").
	JWKSURI pulumi.StringInput
	// Audiences lists accepted Bearer JWT audiences validated by Envoy Gateway.
	Audiences []string
}

// BypassAuthConfig configures an API-key header bypass on an Envoy Gateway SecurityPolicy for CI and smoke tests.
type BypassAuthConfig struct {
	// HeaderName sets the API-key header name (defaults to "x-openbase-protection-bypass").
	HeaderName string
	// Secret optionally supplies the bypass secret; auto-generated and exported on ManagedCluster when omitted.
	Secret pulumi.StringInput
}

// GatewayConfig groups optional Gateway API and TLS overrides for a ManagedCluster.
type GatewayConfig struct {
	// ClassName selects the Gateway API GatewayClass for PublicGateway (defaults to "eg").
	ClassName string
	// Namespace sets the namespace hosting OpenBase Gateways and wildcard TLS Secrets (defaults to "openbase-gateway").
	Namespace string
	// InternalClassName optionally selects a dedicated GatewayClass for a separate network-private InternalGateway.
	InternalClassName string
	// InternalBaseDomain optionally overrides the wildcard base domain for InternalGateway (defaults to ManagedClusterArgs.BaseDomain).
	InternalBaseDomain pulumi.StringInput
	// TLSSecretName references a pre-existing TLS Secret in Namespace for Gateway HTTPS listeners.
	TLSSecretName pulumi.StringInput
	// TLSClusterIssuer names a cert-manager ClusterIssuer used to mint a wildcard Certificate when TLSSecretName is empty.
	TLSClusterIssuer string
	// ExtraDomains lists additional apex or wildcard vanity domains (such as "difflab.io" or "*.difflab.io") served by PublicGateway; mints per-domain cert-manager Certificates and SNI HTTPS listeners when TLSClusterIssuer is set.
	ExtraDomains []string
}

// ResourceLimits configures default or per-workload Kubernetes CPU, memory, and optional ephemeral storage requests and limits.
type ResourceLimits struct {
	// CPURequest sets the container CPU request (defaults to "100m" on ManagedCluster or cluster policy on workloads).
	CPURequest string
	// MemoryRequest sets the container memory request (defaults to "256Mi" on ManagedCluster or cluster policy on workloads).
	MemoryRequest string
	// CPULimit sets the container CPU limit (defaults to "1" on ManagedCluster or cluster policy on workloads).
	CPULimit string
	// MemoryLimit sets the container memory limit (defaults to "1Gi" on ManagedCluster or cluster policy on workloads).
	MemoryLimit string
	// EphemeralStorageRequest optionally sets the container ephemeral-storage request (for example "2Gi" for mise toolchains).
	EphemeralStorageRequest string
	// EphemeralStorageLimit optionally sets the container ephemeral-storage limit (for example "10Gi" for mise toolchains).
	EphemeralStorageLimit string
}

// AddonResourcesConfig configures CPU and memory requests and limits for cluster add-on workloads installed by NewManagedCluster.
// Omitted fields fall back to right-sized defaults with generous burst limits so small clusters keep ample pod-scheduling headroom.
type AddonResourcesConfig struct {
	// EnvoyGateway overrides resources for the Envoy Gateway controller and EnvoyProxy data-plane proxies.
	EnvoyGateway *EnvoyGatewayResourcesConfig
	// Knative overrides resources for the Knative Serving and net-gateway-api control-plane Deployments.
	Knative *KnativeResourcesConfig
}

// EnvoyGatewayResourcesConfig configures CPU and memory requests and limits for Envoy Gateway components.
type EnvoyGatewayResourcesConfig struct {
	// Controller overrides resources for the envoy-gateway controller Deployment (default: 25m/128Mi requests, 1/1Gi limits).
	Controller *ResourceLimits
	// Proxy overrides resources for EnvoyProxy data-plane containers on PublicGateway and knative-local-gateway (default: 50m/128Mi requests, 1/512Mi limits).
	Proxy *ResourceLimits
}

// KnativeResourcesConfig configures CPU and memory requests and limits for Knative Serving control-plane Deployments.
type KnativeResourcesConfig struct {
	// Activator overrides resources for knative-serving/activator (default: 50m/60Mi requests, 1/600Mi limits).
	Activator *ResourceLimits
	// Autoscaler overrides resources for knative-serving/autoscaler (default: 25m/100Mi requests, 1/1000Mi limits).
	Autoscaler *ResourceLimits
	// Controller overrides resources for knative-serving/controller (default: 25m/100Mi requests, 1/1000Mi limits).
	Controller *ResourceLimits
	// Webhook overrides resources for knative-serving/webhook (default: 25m/100Mi requests, 500m/500Mi limits).
	Webhook *ResourceLimits
	// NetGatewayController overrides resources for knative-serving/net-gateway-api-controller (default: 25m/100Mi requests, 1/1000Mi limits).
	NetGatewayController *ResourceLimits
	// NetGatewayWebhook overrides resources for knative-serving/net-gateway-api-webhook (default: 10m/20Mi requests, 200m/200Mi limits).
	NetGatewayWebhook *ResourceLimits
}

// ManagedClusterArgs configures an OpenBase managed cluster layer (Helm-managed ingress/TLS/Knative/sandbox add-ons and Gateway policies) on top of a provisioned ClusterTarget.
type ManagedClusterArgs struct {
	// Org overrides the organization slug used in canonical naming and labels.
	Org string
	// Default marks this cluster as the default placement target when multiple clusters exist in the stack (at most one Default: true allowed).
	Default bool
	// Target attaches the provisioned backing cluster (for example a *gcp.GKECluster or openbase.Kubeconfig(...)).
	Target core.ClusterTarget
	// BaseDomain sets the wildcard base domain served by the cluster's PublicGateway (for example "based.cloudvoyant.io").
	BaseDomain string
	// InternalAuth configures cluster-default Envoy Gateway authentication for internal and preview-* workloads.
	InternalAuth *AuthConfig
	// Gateway optionally overrides Gateway API GatewayClass, Namespace, InternalGateway, ExtraDomains, or TLS settings.
	Gateway *GatewayConfig
	// Resources optionally overrides default container CPU/memory requests and limits for application workloads.
	Resources *ResourceLimits
	// AddonResources optionally overrides CPU/memory requests and limits for Envoy Gateway and Knative Serving add-on workloads.
	AddonResources *AddonResourcesConfig
	// AllowedProjects optionally restricts which OpenBase projects may deploy onto this cluster (empty allows all projects).
	AllowedProjects []string
	// ACMEEmail sets the Let's Encrypt registration email for the ClusterIssuer (defaults to "ops@<baseDomain>").
	ACMEEmail string
	// SkipAddons disables installing Envoy Gateway, cert-manager, Knative Serving, and agent-sandbox add-ons (useful for pre-bootstrapped BYO or kind clusters).
	SkipAddons bool
	// ExtraLabels appends additional labels onto cluster-owned Kubernetes resources.
	ExtraLabels map[string]string
}

// ManagedCluster is the provisioned OpenBase cluster handle managing the Kubernetes provider, Helm add-ons, Gateways, certificates, and auth policies.
type ManagedCluster struct {
	pulumi.ResourceState
	core.AccountMeta

	// Provider is the configured Pulumi Kubernetes provider targeting this cluster.
	Provider *kubernetes.Provider
	// GatewayNamespaceResource is the Kubernetes Namespace hosting OpenBase Gateways.
	GatewayNamespaceResource *corev1.Namespace
	// PublicGateway is the Gateway API PublicGateway resource managed by this cluster.
	PublicGateway *apiextensions.CustomResource
	// InternalGateway is the optional separate Gateway API InternalGateway resource.
	InternalGateway *apiextensions.CustomResource
	// WildcardCertificate is the optional cert-manager Certificate minted via TLSClusterIssuer.
	WildcardCertificate *apiextensions.CustomResource
	// ExtraCertificates holds optional cert-manager Certificates minted for Gateway.ExtraDomains.
	ExtraCertificates []*apiextensions.CustomResource
	// OIDCCallbackSecret is the Kubernetes Secret storing InternalAuth.OIDC.ClientSecret in GatewayNamespace for the shared callback route.
	OIDCCallbackSecret *corev1.Secret
	// OIDCCallbackHTTPRoute is the shared Gateway API HTTPRoute serving InternalAuth.OIDC.RedirectURL (such as auth.<baseDomain>/oauth2/callback).
	OIDCCallbackHTTPRoute *apiextensions.CustomResource
	// OIDCCallbackSecurityPolicy is the Envoy Gateway SecurityPolicy enforcing OIDC token exchange on OIDCCallbackHTTPRoute with aligned cookieNames.suffix.
	OIDCCallbackSecurityPolicy *apiextensions.CustomResource
	// BypassPassword is the auto-generated random password backing ProtectionBypassSecret when Bypass.Secret is omitted.
	BypassPassword *random.RandomPassword
	// AddonResources lists the Helm releases and controller manifests provisioned by NewManagedCluster.
	AddonResources []pulumi.Resource

	// ClusterID is the stable cluster identifier exported in openbaseManifest.
	ClusterID pulumi.StringOutput
	// ClusterName is the backing cloud or orchestrator cluster name.
	ClusterName pulumi.StringOutput
	// Cloud identifies the backing cloud provider ("gcp", "aws", "byo", etc.).
	Cloud pulumi.StringOutput
	// Orchestrator identifies the cluster orchestrator ("k8s", "nomad", "swarm").
	Orchestrator pulumi.StringOutput
	// Endpoint is the cluster API server endpoint.
	Endpoint pulumi.StringOutput
	// BaseDomain is the normalized wildcard base domain served by PublicGateway.
	BaseDomain pulumi.StringOutput
	// GatewayNamespace is the Kubernetes namespace hosting OpenBase Gateways.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the Kubernetes resource name of PublicGateway.
	PublicGatewayName pulumi.StringOutput
	// PublicGatewayIP is the external IP address assigned to PublicGateway (populated once provisioned).
	PublicGatewayIP pulumi.StringOutput
	// ProtectionBypassHeader is the HTTP header accepted by Envoy Gateway apiKeyAuth.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret token accepted in ProtectionBypassHeader.
	ProtectionBypassSecret pulumi.StringOutput
	// ACMEClusterIssuer is the cert-manager ClusterIssuer name ("letsencrypt-dns", or empty when TLS issuer is unused).
	ACMEClusterIssuer pulumi.StringOutput
	// ACMEDNSZoneName is the isolated ACME DNS-01 challenge zone DNS name.
	ACMEDNSZoneName pulumi.StringOutput
	// ACMEDNSNameServers lists the authoritative name servers for ACME DNS NS delegation.
	ACMEDNSNameServers pulumi.StringArrayOutput
	// ACMEServiceAccountEmail is the keyless IAM service account email bound to cert-manager.
	ACMEServiceAccountEmail pulumi.StringOutput
	// WorkloadIdentityPool is the cluster workload identity pool (for example "<gcp-project>.svc.id.goog").
	WorkloadIdentityPool pulumi.StringOutput
	// GCPProject is the backing GCP project ID when hosted on GKE.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the numeric backing GCP project number when hosted on GKE.
	GCPProjectNumber pulumi.StringOutput

	data            managedClusterData
	targetInfo      core.ClusterTargetInfo
	isDefault       bool
	name            string
	hasInternalAuth bool
	hasOIDCAuth     bool
	hasJWTAuth      bool
}

// ManagedClusterRef provides typed cross-stack access to an openbase.ManagedCluster (or legacy k8s.Cluster) exported in openbaseManifest.
type ManagedClusterRef struct {
	// ClusterID is the stable cluster identifier read from openbaseManifest.
	ClusterID pulumi.StringOutput
	// ClusterName is the backing cloud cluster name read from openbaseManifest.
	ClusterName pulumi.StringOutput
	// Cloud identifies the backing cloud provider read from openbaseManifest.
	Cloud pulumi.StringOutput
	// Orchestrator identifies the cluster orchestrator read from openbaseManifest.
	Orchestrator pulumi.StringOutput
	// BaseDomain is the wildcard base domain read from openbaseManifest.
	BaseDomain pulumi.StringOutput
	// GatewayNamespace is the Gateway namespace read from openbaseManifest.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the PublicGateway resource name read from openbaseManifest.
	PublicGatewayName pulumi.StringOutput
	// PublicGatewayIP is the PublicGateway external IP read from openbaseManifest.
	PublicGatewayIP pulumi.StringOutput
	// ProtectionBypassHeader is the protection bypass header name read from openbaseManifest.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret protection bypass token read from openbaseManifest.
	ProtectionBypassSecret pulumi.StringOutput
	// WorkloadIdentityPool is the cluster workload identity pool read from openbaseManifest.
	WorkloadIdentityPool pulumi.StringOutput
	// GCPProjectNumber is the numeric backing GCP project number read from openbaseManifest.
	GCPProjectNumber pulumi.StringOutput

	data managedClusterData
	name string
}

// Kubeconfig returns a BYO Kubernetes core.ClusterTarget backed by an existing kubeconfig YAML and optional context name.
func Kubeconfig(kubeconfig pulumi.StringInput, context ...string) core.ClusterTarget {
	ctxName := ""
	if len(context) > 0 {
		ctxName = strings.TrimSpace(context[0])
	}
	return kubeconfigTarget{kubeconfig: kubeconfig, context: ctxName}
}

// NewManagedCluster bootstraps OpenBase cluster add-ons (Helm Envoy Gateway, cert-manager, Knative, agent-sandbox), Gateways, TLS, and auth policies onto a provisioned ClusterTarget.
func NewManagedCluster(ctx *pulumi.Context, name string, args *ManagedClusterArgs, opts ...pulumi.ResourceOption) (*ManagedCluster, error) {
	spec, name, targetInfo, orch, err := prepareManagedClusterInput(ctx, name, args)
	if err != nil {
		return nil, err
	}
	orgScope := core.OrgScope(spec.Org, ctx.Organization())
	res := &ManagedCluster{targetInfo: targetInfo, isDefault: spec.Default, name: name}
	info, err := core.InitAccount(ctx, "openbase:openbase:ManagedCluster", "openbase-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}

	cfg := normalizeManagedClusterConfig(info, spec, targetInfo)
	initManagedClusterState(ctx, name, info, orch, spec, cfg, targetInfo, res)
	parent := pulumi.Parent(res)

	// 1. Optional InternalAuth bypass secret (auto-generated RandomPassword when Secret is omitted).
	if err := initManagedClusterAuth(ctx, name, spec.InternalAuth, parent, res); err != nil {
		return nil, err
	}

	// 2. Pulumi Kubernetes Provider targeting this cluster.
	prov, err := kubernetes.NewProvider(ctx, name+"-provider", buildClusterProviderArgs(targetInfo), buildClusterProviderOpts(parent, targetInfo.DependsOn)...)
	if err != nil {
		return nil, err
	}
	res.Provider = prov
	k8sProv := pulumi.Provider(prov)

	// 3. Optional Helm-managed Envoy Gateway, cert-manager, Knative Serving, and agent-sandbox add-ons.
	if !spec.SkipAddons {
		addons, err := installManagedClusterAddons(ctx, name, cfg.baseDomainStr, &cfg.gw, spec, targetInfo, prov, res)
		if err != nil {
			return nil, err
		}
		res.AddonResources = addons
	}

	// 4. Gateway Namespace hosting PublicGateway, optional InternalGateway, and TLS Secrets.
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")
	gwNamespace, err := corev1.NewNamespace(ctx, name+"-gw-ns", &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(cfg.gwNS), Labels: labels},
	}, parent, k8sProv, pulumi.DependsOn(res.AddonResources))
	if err != nil {
		return nil, err
	}
	res.GatewayNamespaceResource = gwNamespace
	gwNSDep := pulumi.DependsOn([]pulumi.Resource{gwNamespace})

	// 5. Optional cert-manager Certificates, PublicGateway, InternalGateway, and shared OIDC callback route.
	if err := createManagedClusterGateways(ctx, name, spec.InternalAuth, cfg, labels, parent, k8sProv, gwNSDep, res); err != nil {
		return nil, err
	}

	// 6. Publish cross-stack manifest attributes and register Pulumi outputs.
	res.PublishLink(ctx, buildManagedClusterLink(info, res))
	if err := ctx.RegisterResourceOutputs(res, buildManagedClusterResourceOutputs(res)); err != nil {
		return nil, err
	}
	return res, nil
}

// LookupManagedCluster resolves an openbase.ManagedCluster (or legacy k8s.Cluster) from a platform or shared ScopeRef.
// When multiple clusters exist in openbaseManifest and no alias is supplied, resolves the unique Default: true cluster or fails with core.ErrAmbiguousResource.
func LookupManagedCluster(scope *core.ScopeRef, name ...string) *ManagedClusterRef {
	if scope == nil {
		return nil
	}
	alias := ""
	if len(name) > 0 {
		alias = strings.TrimSpace(name[0])
	}
	providerKey := goutils.OrDefault(alias, "openbase")
	kinds := []string{"openbase-cluster", "k8s-cluster"}
	return buildManagedClusterRef(alias, providerKey, func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Unsecret(scope.ManifestKindsAttr(kinds, name, key, fallback...))
	}, func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Secret(scope.ManifestKindsAttr(kinds, name, key, fallback...))
	})
}

// IdentityBroker returns the cluster's keyless cloud IdentityBroker (such as GKE Workload Identity) for cross-provider Links.
func (c *ManagedCluster) IdentityBroker() core.IdentityBroker {
	if c == nil {
		return nil
	}
	if c.targetInfo.IdentityBroker != nil {
		return c.targetInfo.IdentityBroker
	}
	return clusterWorkloadIdentityBroker{
		gcpProjectNumber:     c.GCPProjectNumber,
		workloadIdentityPool: c.WorkloadIdentityPool,
	}
}

// IdentityBroker returns a keyless cloud IdentityBroker backed by this looked-up cluster's workload identity pool.
func (r *ManagedClusterRef) IdentityBroker() core.IdentityBroker {
	if r == nil {
		return nil
	}
	return clusterWorkloadIdentityBroker{
		gcpProjectNumber:     r.GCPProjectNumber,
		workloadIdentityPool: r.WorkloadIdentityPool,
	}
}

// Private helpers ------------------------------------------------------------

const knativeLocalServiceName = "knative-local-gateway"

type managedClusterData struct {
	local                *ManagedCluster
	providerKey          string
	name                 string
	broker               core.IdentityBroker
	clusterID            pulumi.StringOutput
	kubeconfig           pulumi.StringOutput
	contextName          pulumi.StringOutput
	gatewayClassName     pulumi.StringOutput
	gatewayNamespace     pulumi.StringOutput
	publicGatewayName    pulumi.StringOutput
	internalGatewayName  pulumi.StringOutput
	baseDomain           pulumi.StringOutput
	internalBaseDomain   pulumi.StringOutput
	tlsSecretName        pulumi.StringOutput
	bypassHeader         pulumi.StringOutput
	bypassSecret         pulumi.StringOutput
	defaultCPURequest    pulumi.StringOutput
	defaultMemoryRequest pulumi.StringOutput
	defaultCPULimit      pulumi.StringOutput
	defaultMemoryLimit   pulumi.StringOutput
	oidcIssuerURL        pulumi.StringOutput
	oidcClientID         pulumi.StringOutput
	oidcClientSecret     pulumi.StringOutput
	oidcRedirectURL      pulumi.StringOutput
	oidcCookieDomain     pulumi.StringOutput
	oidcCookieSuffix     pulumi.StringOutput
	oidcAuthEndpoint     pulumi.StringOutput
	oidcTokenEndpoint    pulumi.StringOutput
	jwtIssuerURL         pulumi.StringOutput
	jwtJWKSURI           pulumi.StringOutput
	jwtAudiences         pulumi.StringOutput
	publicPaths          pulumi.StringOutput
	hasInternalAuthKnown bool
	hasInternalAuth      bool
	hasInternalAuthOut   pulumi.BoolOutput
	allowedProjectsKnown bool
	allowedProjects      []string
	allowedProjectsOut   pulumi.StringOutput
}

type resolvedResources struct {
	cpuReq, memReq, cpuLim, memLim pulumi.StringOutput
}

func (c *ManagedCluster) openbaseClusterValues() managedClusterData {
	if c == nil {
		return managedClusterData{}
	}
	out := c.data
	out.local = c
	out.name = c.name
	out.broker = c.IdentityBroker()
	out.providerKey = goutils.OrDefault(c.OpenBaseAccount().Name, "openbase")
	out.clusterID = c.ClusterID
	out.gatewayNamespace = c.GatewayNamespace
	out.publicGatewayName = c.PublicGatewayName
	out.baseDomain = c.BaseDomain
	out.bypassHeader = c.ProtectionBypassHeader
	out.bypassSecret = c.ProtectionBypassSecret
	out.hasInternalAuthKnown = true
	out.hasInternalAuth = c.hasInternalAuth
	out.hasInternalAuthOut = pulumi.Bool(c.hasInternalAuth).ToBoolOutput()
	return out
}

func (r *ManagedClusterRef) openbaseClusterValues() managedClusterData {
	if r == nil {
		return managedClusterData{}
	}
	out := r.data
	out.name = r.name
	out.broker = r.IdentityBroker()
	return out
}

type kubeconfigTarget struct {
	kubeconfig pulumi.StringInput
	context    string
}

func (t kubeconfigTarget) ClusterTargetInfo() core.ClusterTargetInfo {
	return core.ClusterTargetInfo{
		Orchestrator: "k8s",
		Cloud:        "byo",
		Kubeconfig:   pulumix.OptionalSecretString(t.kubeconfig),
		Context:      t.context,
	}
}

type clusterWorkloadIdentityBroker struct {
	gcpProjectNumber     pulumi.StringOutput
	workloadIdentityPool pulumi.StringOutput
}

func (clusterWorkloadIdentityBroker) BrokerProvider() string { return "gcp" }

func (b clusterWorkloadIdentityBroker) ResolvePrincipal(_ *pulumi.Context, _ core.ResourceMeta, sub core.Subject) (core.PrincipalGrant, error) {
	if sub.Provider != "k8s" || !pulumix.IsSet(b.gcpProjectNumber) || !pulumix.IsSet(b.workloadIdentityPool) {
		return core.PrincipalGrant{Provider: "gcp"}, nil
	}
	nsOut, hasNS := sub.Claims["namespace"]
	if !hasNS || !pulumix.IsSet(nsOut) {
		return core.PrincipalGrant{Provider: "gcp"}, nil
	}
	saOut := pulumix.OrDefaultString(sub.Claims["serviceAccount"], "default")
	member := pulumi.All(b.gcpProjectNumber, b.workloadIdentityPool, nsOut, saOut).ApplyT(func(vs []any) string {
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

func prepareManagedClusterInput(ctx *pulumi.Context, name string, args *ManagedClusterArgs) (ManagedClusterArgs, string, core.ClusterTargetInfo, string, error) {
	if args == nil || args.Target == nil {
		return ManagedClusterArgs{}, "", core.ClusterTargetInfo{}, "", ErrTargetRequired
	}
	name = goutils.OrDefault(strings.TrimSpace(name), "cluster")
	spec := *args
	if err := core.RecordClusterRegistration(ctx, name, spec.Default); err != nil {
		return ManagedClusterArgs{}, "", core.ClusterTargetInfo{}, "", err
	}
	targetInfo := spec.Target.ClusterTargetInfo()
	orch := goutils.OrDefault(strings.TrimSpace(targetInfo.Orchestrator), "k8s")
	if orch != "k8s" {
		return ManagedClusterArgs{}, "", core.ClusterTargetInfo{}, "", fmt.Errorf("%w: %q", ErrUnsupportedOrchestrator, orch)
	}
	return spec, name, targetInfo, orch, nil
}

type normalizedClusterConfig struct {
	gw                                    GatewayConfig
	limits                                ResourceLimits
	gwNS, gwClass, pubGWName, intGWName   string
	baseDomainStr                         string
	baseDomain, internalDomain, tlsSecret pulumi.StringOutput
	mintWildcardCert                      bool
	extraDomains                          []crds.ExtraTLSListener
}

func normalizeManagedClusterConfig(info core.AccountInfo, spec ManagedClusterArgs, targetInfo core.ClusterTargetInfo) normalizedClusterConfig {
	var gw GatewayConfig
	if spec.Gateway != nil {
		gw = *spec.Gateway
	}
	hasACMEDNS := pulumix.IsSet(targetInfo.ACMEDNSZoneID)
	if gw.TLSClusterIssuer == "" && gw.TLSSecretName == nil && (hasACMEDNS || strings.TrimSpace(spec.ACMEEmail) != "") {
		gw.TLSClusterIssuer = DefaultACMEClusterIssuerName
	}
	var limits ResourceLimits
	if spec.Resources != nil {
		limits = *spec.Resources
	}
	baseDomainStr := core.NormalizeDomain(spec.BaseDomain)
	baseDomain := pulumi.String(baseDomainStr).ToStringOutput()
	internalDomain := baseDomain
	if gw.InternalBaseDomain != nil {
		internalDomain = normalizedDomainOutput(gw.InternalBaseDomain)
	}
	tlsSecret := pulumi.String("").ToStringOutput()
	mintWildcard := false
	if gw.TLSSecretName != nil {
		tlsSecret = gw.TLSSecretName.ToStringOutput()
	} else if gw.TLSClusterIssuer != "" && baseDomainStr != "" {
		tlsSecret = pulumi.String(core.BoundedName(info.Name+"-wildcard-tls", 63)).ToStringOutput()
		mintWildcard = true
	}
	return normalizedClusterConfig{
		gw:               gw,
		limits:           limits,
		gwNS:             goutils.OrDefault(gw.Namespace, DefaultGatewayNamespace),
		gwClass:          goutils.OrDefault(gw.ClassName, DefaultGatewayClassName),
		pubGWName:        core.BoundedName(info.Name+"-public", 63),
		intGWName:        core.BoundedName(info.Name+"-internal", 63),
		baseDomainStr:    baseDomainStr,
		baseDomain:       baseDomain,
		internalDomain:   internalDomain,
		tlsSecret:        tlsSecret,
		mintWildcardCert: mintWildcard,
		extraDomains:     normalizeExtraDomains(info.Name, gw),
	}
}

func initManagedClusterState(
	ctx *pulumi.Context,
	name string,
	info core.AccountInfo,
	orch string,
	spec ManagedClusterArgs,
	cfg normalizedClusterConfig,
	targetInfo core.ClusterTargetInfo,
	res *ManagedCluster,
) {
	empty := pulumi.String("").ToStringOutput()
	res.ClusterID = resolveManagedClusterID(ctx, name, info.CanonicalName)
	res.ClusterName = pulumix.OrDefaultString(targetInfo.ClusterName, name)
	res.Cloud = pulumi.String(goutils.OrDefault(targetInfo.Cloud, "byo")).ToStringOutput()
	res.Orchestrator = pulumi.String(orch).ToStringOutput()
	res.Endpoint = pulumix.OrDefaultString(targetInfo.Endpoint, "")
	res.BaseDomain = cfg.baseDomain
	res.GatewayNamespace = pulumi.String(cfg.gwNS).ToStringOutput()
	res.PublicGatewayName = pulumi.String(cfg.pubGWName).ToStringOutput()
	res.PublicGatewayIP = empty
	res.ProtectionBypassHeader = pulumi.String(DefaultBypassHeaderName).ToStringOutput()
	res.ProtectionBypassSecret = empty
	res.ACMEClusterIssuer = pulumix.OrDefaultString(targetInfo.ACMEClusterIssuer, "")
	res.ACMEDNSZoneName = pulumix.OrDefaultString(targetInfo.ACMEDNSZoneName, "")
	if targetInfo.ACMEDNSNameServers != (pulumi.StringArrayOutput{}) {
		res.ACMEDNSNameServers = targetInfo.ACMEDNSNameServers
	} else {
		res.ACMEDNSNameServers = pulumi.StringArray{}.ToStringArrayOutput()
	}
	res.ACMEServiceAccountEmail = pulumix.OrDefaultString(targetInfo.ACMEServiceAccountEmail, "")
	res.WorkloadIdentityPool = pulumix.OrDefaultString(targetInfo.WorkloadIdentityPool, "")
	res.GCPProject = pulumix.OrDefaultString(targetInfo.GCPProject, "")
	res.GCPProjectNumber = pulumix.OrDefaultString(targetInfo.GCPProjectNumber, "")
	res.data = managedClusterData{
		kubeconfig:           pulumix.OptionalSecretString(targetInfo.Kubeconfig),
		contextName:          pulumi.String(targetInfo.Context).ToStringOutput(),
		gatewayClassName:     pulumi.String(cfg.gwClass).ToStringOutput(),
		internalGatewayName:  res.PublicGatewayName,
		internalBaseDomain:   cfg.internalDomain,
		tlsSecretName:        cfg.tlsSecret,
		defaultCPURequest:    pulumi.String(goutils.OrDefault(cfg.limits.CPURequest, DefaultCPURequest)).ToStringOutput(),
		defaultMemoryRequest: pulumi.String(goutils.OrDefault(cfg.limits.MemoryRequest, DefaultMemoryRequest)).ToStringOutput(),
		defaultCPULimit:      pulumi.String(goutils.OrDefault(cfg.limits.CPULimit, DefaultCPULimit)).ToStringOutput(),
		defaultMemoryLimit:   pulumi.String(goutils.OrDefault(cfg.limits.MemoryLimit, DefaultMemoryLimit)).ToStringOutput(),
		oidcIssuerURL:        empty, oidcClientID: empty, oidcClientSecret: empty, oidcRedirectURL: empty, oidcCookieDomain: empty,
		oidcCookieSuffix: pulumi.String(DefaultOIDCCookieSuffix).ToStringOutput(),
		oidcAuthEndpoint: empty, oidcTokenEndpoint: empty,
		jwtIssuerURL: empty, jwtJWKSURI: empty, jwtAudiences: empty, publicPaths: empty,
		allowedProjectsKnown: true,
		allowedProjects:      append([]string(nil), spec.AllowedProjects...),
		allowedProjectsOut:   pulumi.String(strings.Join(spec.AllowedProjects, ",")).ToStringOutput(),
	}
}

func resolveManagedClusterID(ctx *pulumi.Context, name, canonicalName string) pulumi.StringOutput {
	clusterIDOut := pulumi.String(canonicalName).ToStringOutput()
	if strings.EqualFold(ctx.Stack(), string(core.EnvShared)) {
		if plat, pErr := core.DefaultPlatform(ctx); pErr == nil && plat != nil {
			clusterIDOut = core.CheckCrossTierClusterConflict(plat, name, clusterIDOut)
		}
	}
	return clusterIDOut
}

func buildClusterProviderArgs(targetInfo core.ClusterTargetInfo) *kubernetes.ProviderArgs {
	args := &kubernetes.ProviderArgs{}
	if pulumix.IsSet(targetInfo.Kubeconfig) {
		args.Kubeconfig = targetInfo.Kubeconfig
	}
	if targetInfo.Context != "" {
		args.Context = pulumi.String(targetInfo.Context)
	}
	return args
}

func buildClusterProviderOpts(parent pulumi.ResourceOption, deps []pulumi.Resource) []pulumi.ResourceOption {
	opts := []pulumi.ResourceOption{parent}
	if len(deps) > 0 {
		opts = append(opts, pulumi.DependsOn(deps))
	}
	return opts
}

func initManagedClusterAuth(ctx *pulumi.Context, name string, auth *AuthConfig, parent pulumi.ResourceOption, res *ManagedCluster) error {
	if auth == nil {
		return nil
	}
	populateClusterAuthFields(auth, res)
	if auth.Bypass != nil && auth.Bypass.Secret != nil {
		res.ProtectionBypassSecret = pulumix.Secret(auth.Bypass.Secret.ToStringOutput())
		return nil
	}
	pw, err := random.NewRandomPassword(ctx, name+"-bypass-secret", &random.RandomPasswordArgs{
		Length:  pulumi.Int(32),
		Special: pulumi.Bool(false),
	}, parent)
	if err != nil {
		return err
	}
	res.BypassPassword = pw
	res.ProtectionBypassSecret = pulumix.Secret(pw.Result)
	return nil
}

func createManagedClusterGateways(
	ctx *pulumi.Context,
	name string,
	auth *AuthConfig,
	cfg normalizedClusterConfig,
	labels pulumi.StringMap,
	parent, k8sProv, gwNSDep pulumi.ResourceOption,
	res *ManagedCluster,
) error {
	if cfg.mintWildcardCert {
		cert, err := crds.NewCertificate(ctx, name+"-wildcard-cert", crds.CertificateArgs{
			Name: cfg.tlsSecret, Namespace: cfg.gwNS, Labels: labels,
			SecretName: cfg.tlsSecret, ClusterIssuer: cfg.gw.TLSClusterIssuer,
			DNSNames: pulumi.StringArray{pulumi.Sprintf("*.%s", cfg.baseDomain)},
		}, parent, k8sProv, gwNSDep)
		if err != nil {
			return err
		}
		res.WildcardCertificate = cert
	}
	if err := createExtraDomainCerts(ctx, name, cfg, labels, parent, k8sProv, gwNSDep, res); err != nil {
		return err
	}
	pubGW, err := crds.NewGateway(ctx, name+"-public-gw", crds.GatewayArgs{
		Name: cfg.pubGWName, Namespace: cfg.gwNS, Labels: labels,
		GatewayClassName: cfg.gwClass, BaseDomain: cfg.baseDomain, TLSSecretName: cfg.tlsSecret,
		ExtraListeners: cfg.extraDomains,
	}, parent, k8sProv, gwNSDep)
	if err != nil {
		return err
	}
	res.PublicGateway = pubGW
	res.PublicGatewayIP = extractGatewayIP(pubGW)

	if cfg.gw.InternalClassName != "" {
		intGW, err := crds.NewGateway(ctx, name+"-internal-gw", crds.GatewayArgs{
			Name: cfg.intGWName, Namespace: cfg.gwNS, Labels: labels,
			GatewayClassName: cfg.gw.InternalClassName, BaseDomain: cfg.internalDomain, TLSSecretName: cfg.tlsSecret,
		}, parent, k8sProv, gwNSDep)
		if err != nil {
			return err
		}
		res.InternalGateway = intGW
		res.data.internalGatewayName = pulumi.String(cfg.intGWName).ToStringOutput()
	}
	return createManagedClusterOIDCCallback(ctx, name, auth, cfg, labels, parent, k8sProv, gwNSDep, res)
}

func createExtraDomainCerts(
	ctx *pulumi.Context,
	name string,
	cfg normalizedClusterConfig,
	labels pulumi.StringMap,
	parent, k8sProv, gwNSDep pulumi.ResourceOption,
	res *ManagedCluster,
) error {
	for _, ed := range cfg.extraDomains {
		if ed.SecretName == "" {
			continue
		}
		cert, err := crds.NewCertificate(ctx, fmt.Sprintf("%s-cert-%s", name, ed.Slug), crds.CertificateArgs{
			Name: pulumi.String(ed.SecretName), Namespace: cfg.gwNS, Labels: labels,
			SecretName: pulumi.String(ed.SecretName), ClusterIssuer: cfg.gw.TLSClusterIssuer,
			DNSNames: pulumi.ToStringArray([]string{ed.Domain}),
		}, parent, k8sProv, gwNSDep)
		if err != nil {
			return err
		}
		res.ExtraCertificates = append(res.ExtraCertificates, cert)
	}
	return nil
}

func createManagedClusterOIDCCallback(
	ctx *pulumi.Context,
	name string,
	auth *AuthConfig,
	cfg normalizedClusterConfig,
	labels pulumi.StringMap,
	parent, k8sProv, gwNSDep pulumi.ResourceOption,
	res *ManagedCluster,
) error {
	if auth == nil || auth.OIDC == nil || auth.OIDC.IssuerURL == nil || auth.OIDC.RedirectURL == nil {
		return nil
	}
	secretName := core.BoundedName(name+"-oidc-callback-auth", 63)
	cbSec, err := corev1.NewSecret(ctx, name+"-oidc-callback-auth", &corev1.SecretArgs{
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(secretName), Namespace: pulumi.String(cfg.gwNS), Labels: labels},
		Type:       pulumi.String("Opaque"),
		StringData: pulumi.StringMap{"client-secret": res.data.oidcClientSecret},
	}, parent, k8sProv, gwNSDep)
	if err != nil {
		return err
	}
	res.OIDCCallbackSecret = cbSec

	routeName := core.BoundedName(name+"-oidc-callback-route", 63)
	cbRoute, err := crds.NewOIDCCallbackHTTPRoute(ctx, name+"-oidc-callback-route", crds.OIDCCallbackHTTPRouteArgs{
		Name: routeName, Namespace: cfg.gwNS, Labels: labels,
		GatewayName: res.PublicGatewayName, GatewayNamespace: res.GatewayNamespace,
		RedirectURL: res.data.oidcRedirectURL, FallbackHost: res.BaseDomain,
	}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{res.PublicGateway}))
	if err != nil {
		return err
	}
	res.OIDCCallbackHTTPRoute = cbRoute

	cbPol, err := crds.NewOIDCCallbackSecurityPolicy(ctx, name+"-oidc-callback-policy", crds.OIDCCallbackSecurityPolicyArgs{
		Name: core.BoundedName(name+"-oidc-callback", 63), Namespace: cfg.gwNS, RouteName: routeName,
		Labels: labels, OIDCSecretName: secretName,
		OIDCIssuerURL: res.data.oidcIssuerURL, OIDCClientID: res.data.oidcClientID,
		OIDCRedirectURL: res.data.oidcRedirectURL, OIDCCookieDomain: res.data.oidcCookieDomain,
		OIDCCookieSuffix:          res.data.oidcCookieSuffix,
		OIDCAuthorizationEndpoint: res.data.oidcAuthEndpoint, OIDCTokenEndpoint: res.data.oidcTokenEndpoint,
	}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{cbRoute, cbSec}))
	if err != nil {
		return err
	}
	res.OIDCCallbackSecurityPolicy = cbPol
	return nil
}

func populateClusterAuthFields(auth *AuthConfig, res *ManagedCluster) {
	res.hasInternalAuth = true
	res.data.publicPaths = pulumi.String(strings.Join(auth.PublicPaths, ",")).ToStringOutput()
	if auth.Bypass != nil && auth.Bypass.HeaderName != "" {
		res.ProtectionBypassHeader = pulumi.String(auth.Bypass.HeaderName).ToStringOutput()
	}
	if oidc := auth.OIDC; oidc != nil {
		res.hasOIDCAuth = oidc.IssuerURL != nil
		res.data.oidcIssuerURL = pulumix.OptionalString(oidc.IssuerURL)
		res.data.oidcClientID = pulumix.OptionalString(oidc.ClientID)
		res.data.oidcClientSecret = pulumix.OptionalSecretString(oidc.ClientSecret)
		res.data.oidcRedirectURL = pulumix.OptionalString(oidc.RedirectURL)
		res.data.oidcCookieDomain = pulumix.OptionalString(oidc.CookieDomain)
		res.data.oidcCookieSuffix = pulumi.String(goutils.OrDefault(strings.TrimSpace(oidc.CookieSuffix), DefaultOIDCCookieSuffix)).ToStringOutput()
		res.data.oidcAuthEndpoint = pulumix.OptionalString(oidc.AuthorizationEndpoint)
		res.data.oidcTokenEndpoint = pulumix.OptionalString(oidc.TokenEndpoint)
	}
	if jwt := auth.JWT; jwt != nil {
		res.hasJWTAuth = jwt.IssuerURL != nil
		res.data.jwtIssuerURL = pulumix.OptionalString(jwt.IssuerURL)
		res.data.jwtJWKSURI = resolveJWKSURI(jwt.IssuerURL, jwt.JWKSURI)
		res.data.jwtAudiences = pulumi.String(strings.Join(jwt.Audiences, ",")).ToStringOutput()
	}
}

func installManagedClusterAddons(
	ctx *pulumi.Context,
	prefix, baseDomain string,
	gw *GatewayConfig,
	spec ManagedClusterArgs,
	targetInfo core.ClusterTargetInfo,
	prov *kubernetes.Provider,
	res *ManagedCluster,
) ([]pulumi.Resource, error) {
	gwClassName := goutils.OrDefault(gw.ClassName, DefaultGatewayClassName)
	parent := pulumi.Parent(res)
	k8sProv := pulumi.Provider(prov)
	addonRes := resolveAddonResources(spec.AddonResources)

	// 1. Envoy Gateway via Helm release (with Backend extension API enabled and right-sized controller resources via chart values).
	egRelease, err := helm.NewRelease(ctx, prefix+"-helm-envoy-gateway", &helm.ReleaseArgs{
		Name:            pulumi.String("envoy-gateway"),
		Chart:           pulumi.String("oci://docker.io/envoyproxy/gateway-helm"),
		Version:         pulumi.String(DefaultEnvoyGatewayVersion),
		Namespace:       pulumi.String("envoy-gateway-system"),
		CreateNamespace: pulumi.Bool(true),
		Values:          buildEnvoyGatewayHelmValues(addonRes.envoyController),
	}, parent, k8sProv)
	if err != nil {
		return nil, err
	}
	allDeps := []pulumi.Resource{egRelease}

	// 2. Default EnvoyProxy parameters + Envoy GatewayClass ("eg") so PublicGateway and future Gateways inherit right-sized proxy resources.
	defaultProxy, err := apiextensions.NewCustomResource(ctx, prefix+"-eg-default-proxy", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("EnvoyProxy"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-default-proxy"), Namespace: pulumi.String("envoy-gateway-system")},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"provider": map[string]any{
					"type": "Kubernetes",
					"kubernetes": map[string]any{
						"envoyDeployment": map[string]any{
							"container": map[string]any{"resources": envoyProxyContainerResources(addonRes.envoyProxy)},
						},
					},
				},
			},
		},
	}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{egRelease}))
	if err != nil {
		return nil, err
	}
	allDeps = append(allDeps, defaultProxy)

	gwClass, err := apiextensions.NewCustomResource(ctx, prefix+"-eg-gatewayclass", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("GatewayClass"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(gwClassName)},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"controllerName": "gateway.envoyproxy.io/gatewayclass-controller",
				"parametersRef": map[string]any{
					"group":     "gateway.envoyproxy.io",
					"kind":      "EnvoyProxy",
					"name":      "openbase-default-proxy",
					"namespace": "envoy-gateway-system",
				},
			},
		},
	}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{egRelease, defaultProxy}))
	if err != nil {
		return nil, err
	}
	allDeps = append(allDeps, gwClass)

	// 3. Optional cert-manager via Helm release (with crds.enabled=true and keyless GKE WIF annotation via values) + ClusterIssuer.
	if gw.TLSClusterIssuer != "" {
		cmRelease, err := helm.NewRelease(ctx, prefix+"-helm-cert-manager", &helm.ReleaseArgs{
			Name:            pulumi.String("cert-manager"),
			Chart:           pulumi.String("cert-manager"),
			Version:         pulumi.String(DefaultCertManagerVersion),
			Namespace:       pulumi.String("cert-manager"),
			CreateNamespace: pulumi.Bool(true),
			RepositoryOpts:  &helm.RepositoryOptsArgs{Repo: pulumi.String("https://charts.jetstack.io")},
			Values:          buildCertManagerHelmValues(targetInfo),
		}, parent, k8sProv)
		if err != nil {
			return nil, err
		}
		allDeps = append(allDeps, cmRelease)

		if acmeEmail := resolveACMEEmail(spec.ACMEEmail, baseDomain); acmeEmail != "" {
			issuer, err := apiextensions.NewCustomResource(ctx, prefix+"-cert-manager-cluster-issuer", &apiextensions.CustomResourceArgs{
				ApiVersion: pulumi.String("cert-manager.io/v1"),
				Kind:       pulumi.String("ClusterIssuer"),
				Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(gw.TLSClusterIssuer)},
				OtherFields: kubernetes.UntypedArgs{
					"spec": map[string]any{
						"acme": map[string]any{
							"email":  acmeEmail,
							"server": "https://acme-v02.api.letsencrypt.org/directory",
							"privateKeySecretRef": map[string]any{
								"name": gw.TLSClusterIssuer + "-account-key",
							},
							"solvers": buildACMESolvers(baseDomain, targetInfo, res),
						},
					},
				},
			}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{cmRelease}))
			if err != nil {
				return nil, err
			}
			allDeps = append(allDeps, issuer)
		}
	}

	// 4. Knative Serving + net-gateway-api + agent-sandbox release manifests.
	var knDeps []pulumi.Resource
	prevDeps := []pulumi.Resource{egRelease}
	for _, m := range managedClusterManifests {
		cf, err := yamlv2.NewConfigFile(ctx, fmt.Sprintf("%s-addon-%s", prefix, m.suffix), &yamlv2.ConfigFileArgs{
			File: pulumi.String(m.url),
		}, parent, k8sProv, pulumi.DependsOn(prevDeps))
		if err != nil {
			return nil, err
		}
		knDeps = append(knDeps, cf)
		prevDeps = []pulumi.Resource{cf}
	}
	allDeps = append(allDeps, knDeps...)

	// 5. Knative local ClusterIP EnvoyProxy + Gateway + BackendTrafficPolicy timeout override + ConfigMap & Deployment resource patches.
	localResources, err := installKnativeLocalGateway(ctx, prefix, gwClassName, addonRes, parent, k8sProv, gwClass, knDeps)
	if err != nil {
		return nil, err
	}
	return append(allDeps, localResources...), nil
}

func installKnativeLocalGateway(
	ctx *pulumi.Context,
	prefix, gwClassName string,
	addonRes resolvedAddonResources,
	parent, k8sProv pulumi.ResourceOption,
	gwClass pulumi.Resource,
	knDeps []pulumi.Resource,
) ([]pulumi.Resource, error) {
	localProxy, err := apiextensions.NewCustomResource(ctx, prefix+"-knative-local-proxy", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("EnvoyProxy"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String("knative-local-proxy"), Namespace: pulumi.String("knative-serving")},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"provider": map[string]any{
					"type": "Kubernetes",
					"kubernetes": map[string]any{
						"envoyService": map[string]any{"name": knativeLocalServiceName, "type": "ClusterIP"},
						"envoyDeployment": map[string]any{
							"container": map[string]any{"resources": envoyProxyContainerResources(addonRes.envoyProxy)},
						},
					},
				},
			},
		},
	}, parent, k8sProv, pulumi.DependsOn(knDeps))
	if err != nil {
		return nil, err
	}

	localGWDeps := append(append([]pulumi.Resource(nil), knDeps...), gwClass, localProxy)
	localGW, err := apiextensions.NewCustomResource(ctx, prefix+"-knative-local-gw", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("Gateway"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String("knative-local-gateway"), Namespace: pulumi.String("knative-serving")},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"gatewayClassName": gwClassName,
				"infrastructure": map[string]any{
					"parametersRef": map[string]any{"group": "gateway.envoyproxy.io", "kind": "EnvoyProxy", "name": "knative-local-proxy"},
				},
				"listeners": []map[string]any{
					{"name": "http", "protocol": "HTTP", "port": 80, "allowedRoutes": map[string]any{"namespaces": map[string]any{"from": "All"}}},
				},
			},
		},
	}, parent, k8sProv, pulumi.DependsOn(localGWDeps))
	if err != nil {
		return nil, err
	}

	// Disable Envoy Gateway's 15s default HTTP request timeout on the internal Knative hop so the outer
	// service HTTPRoute timeouts (Scale.TimeoutSecs) and Knative revision timeoutSeconds govern long requests and SSE streams.
	localTimeouts, err := apiextensions.NewCustomResource(ctx, prefix+"-knative-local-gw-timeouts", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("BackendTrafficPolicy"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String("knative-local-gateway-timeouts"), Namespace: pulumi.String("knative-serving")},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"targetRefs": []map[string]any{
					{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "knative-local-gateway"},
				},
				"timeout": map[string]any{
					"http": map[string]any{
						"requestTimeout":    "0s",
						"maxStreamDuration": "0s",
						"streamIdleTimeout": "3600s",
					},
				},
			},
		},
	}, parent, k8sProv, pulumi.DependsOn([]pulumi.Resource{localGW}))
	if err != nil {
		return nil, err
	}

	out := []pulumi.Resource{localProxy, localGW, localTimeouts}
	patchDeps := append(append([]pulumi.Resource(nil), knDeps...), localGW)
	for _, p := range knativeConfigPatches(gwClassName) {
		cm, err := corev1.NewConfigMapPatch(ctx, prefix+"-"+p.resSuffix, &corev1.ConfigMapPatchArgs{
			Metadata: &metav1.ObjectMetaPatchArgs{Name: pulumi.String(p.cmName), Namespace: pulumi.String("knative-serving")},
			Data:     p.data,
		}, parent, k8sProv, pulumi.DependsOn(patchDeps))
		if err != nil {
			return nil, err
		}
		out = append(out, cm)
	}
	knPatches, err := patchKnativeDeploymentResources(ctx, prefix, addonRes, parent, k8sProv, knDeps)
	if err != nil {
		return nil, err
	}
	return append(out, knPatches...), nil
}

type resolvedAddonResources struct {
	envoyController ResourceLimits
	envoyProxy      ResourceLimits
	knative         []knativeDeploymentResourceSpec
}

type knativeDeploymentResourceSpec struct {
	deployment string
	container  string
	limits     ResourceLimits
}

func resolveAddonResources(cfg *AddonResourcesConfig) resolvedAddonResources {
	var egCfg EnvoyGatewayResourcesConfig
	var knCfg KnativeResourcesConfig
	if cfg != nil {
		if cfg.EnvoyGateway != nil {
			egCfg = *cfg.EnvoyGateway
		}
		if cfg.Knative != nil {
			knCfg = *cfg.Knative
		}
	}
	return resolvedAddonResources{
		envoyController: mergeResourceLimits(ResourceLimits{
			CPURequest:    DefaultEnvoyControllerCPURequest,
			MemoryRequest: DefaultEnvoyControllerMemoryRequest,
			CPULimit:      DefaultEnvoyControllerCPULimit,
			MemoryLimit:   DefaultEnvoyControllerMemoryLimit,
		}, egCfg.Controller),
		envoyProxy: mergeResourceLimits(ResourceLimits{
			CPURequest:    DefaultEnvoyProxyCPURequest,
			MemoryRequest: DefaultEnvoyProxyMemoryRequest,
			CPULimit:      DefaultEnvoyProxyCPULimit,
			MemoryLimit:   DefaultEnvoyProxyMemoryLimit,
		}, egCfg.Proxy),
		knative: []knativeDeploymentResourceSpec{
			{
				deployment: "activator", container: "activator",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "50m", MemoryRequest: "60Mi", CPULimit: "1", MemoryLimit: "600Mi"}, knCfg.Activator),
			},
			{
				deployment: "autoscaler", container: "autoscaler",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "25m", MemoryRequest: "100Mi", CPULimit: "1", MemoryLimit: "1000Mi"}, knCfg.Autoscaler),
			},
			{
				deployment: "controller", container: "controller",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "25m", MemoryRequest: "100Mi", CPULimit: "1", MemoryLimit: "1000Mi"}, knCfg.Controller),
			},
			{
				deployment: "webhook", container: "webhook",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "25m", MemoryRequest: "100Mi", CPULimit: "500m", MemoryLimit: "500Mi"}, knCfg.Webhook),
			},
			{
				deployment: "net-gateway-api-controller", container: "controller",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "25m", MemoryRequest: "100Mi", CPULimit: "1", MemoryLimit: "1000Mi"}, knCfg.NetGatewayController),
			},
			{
				deployment: "net-gateway-api-webhook", container: "webhook",
				limits: mergeResourceLimits(ResourceLimits{CPURequest: "10m", MemoryRequest: "20Mi", CPULimit: "200m", MemoryLimit: "200Mi"}, knCfg.NetGatewayWebhook),
			},
		},
	}
}

func mergeResourceLimits(base ResourceLimits, override *ResourceLimits) ResourceLimits {
	if override == nil {
		return base
	}
	base.CPURequest = goutils.OrDefault(strings.TrimSpace(override.CPURequest), base.CPURequest)
	base.MemoryRequest = goutils.OrDefault(strings.TrimSpace(override.MemoryRequest), base.MemoryRequest)
	base.CPULimit = goutils.OrDefault(strings.TrimSpace(override.CPULimit), base.CPULimit)
	base.MemoryLimit = goutils.OrDefault(strings.TrimSpace(override.MemoryLimit), base.MemoryLimit)
	return base
}

func buildEnvoyGatewayHelmValues(ctrl ResourceLimits) pulumi.Map {
	return pulumi.Map{
		"config": pulumi.Map{
			"envoyGateway": pulumi.Map{
				"extensionApis": pulumi.Map{"enableBackend": pulumi.Bool(true)},
				"gateway":       pulumi.Map{"controllerName": pulumi.String("gateway.envoyproxy.io/gatewayclass-controller")},
				"provider":      pulumi.Map{"type": pulumi.String("Kubernetes")},
			},
		},
		"deployment": pulumi.Map{
			"envoyGateway": pulumi.Map{
				"resources": pulumi.Map{
					"requests": pulumi.Map{
						"cpu":    pulumi.String(ctrl.CPURequest),
						"memory": pulumi.String(ctrl.MemoryRequest),
					},
					"limits": pulumi.Map{
						"cpu":    pulumi.String(ctrl.CPULimit),
						"memory": pulumi.String(ctrl.MemoryLimit),
					},
				},
			},
		},
	}
}

func envoyProxyContainerResources(proxy ResourceLimits) map[string]any {
	return map[string]any{
		"requests": map[string]any{
			"cpu":    proxy.CPURequest,
			"memory": proxy.MemoryRequest,
		},
		"limits": map[string]any{
			"cpu":    proxy.CPULimit,
			"memory": proxy.MemoryLimit,
		},
	}
}

func patchKnativeDeploymentResources(
	ctx *pulumi.Context,
	prefix string,
	addonRes resolvedAddonResources,
	parent, k8sProv pulumi.ResourceOption,
	knDeps []pulumi.Resource,
) ([]pulumi.Resource, error) {
	deps := pulumi.DependsOn(knDeps)
	patches := make([]pulumi.Resource, 0, len(addonRes.knative))
	for _, spec := range addonRes.knative {
		dp, err := appsv1.NewDeploymentPatch(ctx, prefix+"-knative-res-"+spec.deployment, &appsv1.DeploymentPatchArgs{
			Metadata: &metav1.ObjectMetaPatchArgs{
				Name:        pulumi.String(spec.deployment),
				Namespace:   pulumi.String("knative-serving"),
				Annotations: pulumi.StringMap{"pulumi.com/patchForce": pulumi.String("true")},
			},
			Spec: &appsv1.DeploymentSpecPatchArgs{
				Template: &corev1.PodTemplateSpecPatchArgs{
					Spec: &corev1.PodSpecPatchArgs{
						Containers: corev1.ContainerPatchArray{
							&corev1.ContainerPatchArgs{
								Name: pulumi.String(spec.container),
								Resources: &corev1.ResourceRequirementsPatchArgs{
									Requests: pulumi.StringMap{
										"cpu":    pulumi.String(spec.limits.CPURequest),
										"memory": pulumi.String(spec.limits.MemoryRequest),
									},
									Limits: pulumi.StringMap{
										"cpu":    pulumi.String(spec.limits.CPULimit),
										"memory": pulumi.String(spec.limits.MemoryLimit),
									},
								},
							},
						},
					},
				},
			},
		}, parent, k8sProv, deps)
		if err != nil {
			return nil, err
		}
		patches = append(patches, dp)
	}
	return patches, nil
}

var managedClusterManifests = []struct{ suffix, url string }{
	{"knative-crds", "https://github.com/knative/serving/releases/download/" + DefaultKnativeServingVersion + "/serving-crds.yaml"},
	{"knative-core", "https://github.com/knative/serving/releases/download/" + DefaultKnativeServingVersion + "/serving-core.yaml"},
	{"knative-net-gateway", "https://github.com/knative-extensions/net-gateway-api/releases/download/" + DefaultKnativeNetGatewayVersion + "/net-gateway-api.yaml"},
	{"agent-sandbox", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/" + DefaultAgentSandboxVersion + "/sandbox-with-extensions.yaml"},
}

type knativeConfigPatch struct {
	resSuffix string
	cmName    string
	data      pulumi.StringMap
}

func knativeConfigPatches(gwClassName string) []knativeConfigPatch {
	return []knativeConfigPatch{
		{"knative-config-network", "config-network", pulumi.StringMap{"ingress-class": pulumi.String("gateway-api.ingress.networking.knative.dev")}},
		{"knative-config-gateway", "config-gateway", pulumi.StringMap{"local-gateways": pulumi.String(fmt.Sprintf("- class: %s\n  gateway: knative-serving/knative-local-gateway\n  service: envoy-gateway-system/%s\n", gwClassName, knativeLocalServiceName))}},
		{"knative-config-defaults", "config-defaults", pulumi.StringMap{"max-revision-timeout-seconds": pulumi.String("3600"), "revision-timeout-seconds": pulumi.String("300")}},
		{"knative-config-deployment", "config-deployment", pulumi.StringMap{"queue-sidecar-cpu-request": pulumi.String("10m"), "queue-sidecar-memory-request": pulumi.String("32Mi")}},
	}
}

func buildCertManagerHelmValues(targetInfo core.ClusterTargetInfo) pulumi.Map {
	cmValues := pulumi.Map{
		"crds": pulumi.Map{"enabled": pulumi.Bool(true)},
	}
	if pulumix.IsSet(targetInfo.ACMEServiceAccountEmail) {
		cmValues["serviceAccount"] = pulumi.Map{
			"annotations": pulumi.Map{
				"iam.gke.io/gcp-service-account": targetInfo.ACMEServiceAccountEmail,
			},
		}
	}
	return cmValues
}

func resolveACMEEmail(explicit, baseDomain string) string {
	if email := strings.TrimSpace(explicit); email != "" {
		return email
	}
	if baseDomain != "" {
		return "ops@" + baseDomain
	}
	return ""
}

func buildACMESolvers(baseDomain string, targetInfo core.ClusterTargetInfo, res *ManagedCluster) []map[string]any {
	var solvers []map[string]any
	if baseDomain != "" && pulumix.IsSet(targetInfo.ACMEDNSZoneID) && pulumix.IsSet(targetInfo.GCPProject) {
		solvers = append(solvers, map[string]any{
			"selector": map[string]any{"dnsZones": []string{baseDomain}},
			"dns01": map[string]any{
				"cnameStrategy": "Follow",
				"cloudDNS": map[string]any{
					"project":        targetInfo.GCPProject,
					"hostedZoneName": targetInfo.ACMEDNSZoneID,
				},
			},
		})
	}
	solvers = append(solvers, map[string]any{
		"http01": map[string]any{
			"gatewayHTTPRoute": map[string]any{
				"parentRefs": []map[string]any{
					{
						"name":      res.PublicGatewayName,
						"namespace": res.GatewayNamespace,
						"kind":      "Gateway",
					},
				},
			},
		},
	})
	return solvers
}

func normalizeExtraDomains(clusterName string, gw GatewayConfig) []crds.ExtraTLSListener {
	seen := map[string]bool{}
	var out []crds.ExtraTLSListener
	for _, raw := range gw.ExtraDomains {
		d := strings.ToLower(strings.TrimSpace(raw))
		d = strings.TrimPrefix(d, "https://")
		d = strings.TrimPrefix(d, "http://")
		d = strings.TrimRight(d, "/.")
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		slug := core.BoundedName(strings.NewReplacer("*", "wild", ".", "-").Replace(d), 40)
		secName := ""
		if gw.TLSClusterIssuer != "" && gw.TLSSecretName == nil {
			secName = core.BoundedName(clusterName+"-tls-"+slug, 63)
		}
		out = append(out, crds.ExtraTLSListener{Domain: d, Slug: slug, SecretName: secName})
	}
	return out
}

func buildManagedClusterRef(
	alias, providerKey string,
	attr func(key string, fallback ...string) pulumi.StringOutput,
	secAttr func(key string, fallback ...string) pulumi.StringOutput,
) *ManagedClusterRef {
	clusterID := attr("clusterId")
	baseDomain := attr("baseDomain", "k8sBaseDomain")
	gwNS := attr("gatewayNamespace")
	pubGW := attr("publicGatewayName")
	bypassHdr := attr("protectionBypassHeader")
	bypassSec := secAttr("protectionBypassSecret")
	return &ManagedClusterRef{
		ClusterID:              clusterID,
		ClusterName:            attr("clusterName", "gkeClusterName"),
		Cloud:                  attr("cloud"),
		Orchestrator:           attr("orchestrator"),
		BaseDomain:             baseDomain,
		GatewayNamespace:       gwNS,
		PublicGatewayName:      pubGW,
		PublicGatewayIP:        attr("publicGatewayIp", "publicGatewayIp"),
		ProtectionBypassHeader: bypassHdr,
		ProtectionBypassSecret: bypassSec,
		WorkloadIdentityPool:   attr("workloadIdentityPool", "gkeWorkloadIdentityPool"),
		GCPProjectNumber:       attr("gcpProjectNumber"),
		name:                   alias,
		data: managedClusterData{
			providerKey:          providerKey,
			clusterID:            clusterID,
			kubeconfig:           secAttr("kubeconfig"),
			contextName:          attr("context"),
			gatewayNamespace:     gwNS,
			publicGatewayName:    pubGW,
			internalGatewayName:  attr("internalGatewayName"),
			baseDomain:           baseDomain,
			internalBaseDomain:   attr("internalBaseDomain"),
			tlsSecretName:        attr("tlsSecretName"),
			bypassHeader:         bypassHdr,
			bypassSecret:         bypassSec,
			defaultCPURequest:    attr("defaultCpuRequest"),
			defaultMemoryRequest: attr("defaultMemoryRequest"),
			defaultCPULimit:      attr("defaultCpuLimit"),
			defaultMemoryLimit:   attr("defaultMemoryLimit"),
			oidcIssuerURL:        attr("internalAuthOidcIssuerUrl"),
			oidcClientID:         attr("internalAuthOidcClientId"),
			oidcClientSecret:     secAttr("internalAuthOidcClientSecret"),
			oidcRedirectURL:      attr("internalAuthOidcRedirectUrl"),
			oidcCookieDomain:     attr("internalAuthOidcCookieDomain"),
			oidcCookieSuffix:     pulumix.OrDefaultString(attr("internalAuthOidcCookieSuffix"), DefaultOIDCCookieSuffix),
			oidcAuthEndpoint:     attr("internalAuthOidcAuthorizationEndpoint"),
			oidcTokenEndpoint:    attr("internalAuthOidcTokenEndpoint"),
			jwtIssuerURL:         attr("internalAuthJwtIssuerUrl"),
			jwtJWKSURI:           attr("internalAuthJwtJwksUri"),
			jwtAudiences:         attr("internalAuthJwtAudiences"),
			publicPaths:          attr("internalAuthPublicPaths"),
			hasInternalAuthOut:   pulumix.BoolFromString(attr("hasInternalAuth"), false),
			allowedProjectsOut:   attr("allowedProjects"),
		},
	}
}

func buildManagedClusterLink(info core.AccountInfo, res *ManagedCluster) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"clusterId":                             res.ClusterID,
		"clusterName":                           res.ClusterName,
		"cloud":                                 res.Cloud,
		"orchestrator":                          res.Orchestrator,
		"default":                               pulumi.String(strconv.FormatBool(res.isDefault)).ToStringOutput(),
		"endpoint":                              res.Endpoint,
		"kubeconfig":                            res.data.kubeconfig,
		"context":                               res.data.contextName,
		"gatewayClassName":                      res.data.gatewayClassName,
		"gatewayNamespace":                      res.GatewayNamespace,
		"publicGatewayName":                     res.PublicGatewayName,
		"publicGatewayIp":                       res.PublicGatewayIP,
		"internalGatewayName":                   res.data.internalGatewayName,
		"baseDomain":                            res.BaseDomain,
		"internalBaseDomain":                    res.data.internalBaseDomain,
		"tlsSecretName":                         res.data.tlsSecretName,
		"protectionBypassHeader":                res.ProtectionBypassHeader,
		"protectionBypassSecret":                res.ProtectionBypassSecret,
		"defaultCpuRequest":                     res.data.defaultCPURequest,
		"defaultMemoryRequest":                  res.data.defaultMemoryRequest,
		"defaultCpuLimit":                       res.data.defaultCPULimit,
		"defaultMemoryLimit":                    res.data.defaultMemoryLimit,
		"hasInternalAuth":                       pulumi.String(strconv.FormatBool(res.hasInternalAuth)).ToStringOutput(),
		"internalAuthOidcIssuerUrl":             res.data.oidcIssuerURL,
		"internalAuthOidcClientId":              res.data.oidcClientID,
		"internalAuthOidcClientSecret":          res.data.oidcClientSecret,
		"internalAuthOidcRedirectUrl":           res.data.oidcRedirectURL,
		"internalAuthOidcCookieDomain":          res.data.oidcCookieDomain,
		"internalAuthOidcCookieSuffix":          res.data.oidcCookieSuffix,
		"internalAuthOidcAuthorizationEndpoint": res.data.oidcAuthEndpoint,
		"internalAuthOidcTokenEndpoint":         res.data.oidcTokenEndpoint,
		"internalAuthJwtIssuerUrl":              res.data.jwtIssuerURL,
		"internalAuthJwtJwksUri":                res.data.jwtJWKSURI,
		"internalAuthJwtAudiences":              res.data.jwtAudiences,
		"internalAuthPublicPaths":               res.data.publicPaths,
		"allowedProjects":                       res.data.allowedProjectsOut,
		"workloadIdentityPool":                  res.WorkloadIdentityPool,
		"gcpProject":                            res.GCPProject,
		"gcpProjectNumber":                      res.GCPProjectNumber,
		"acmeClusterIssuer":                     res.ACMEClusterIssuer,
		"acmeDnsZoneName":                       res.ACMEDNSZoneName,
		"acmeServiceAccountEmail":               res.ACMEServiceAccountEmail,
	}
	for k, v := range res.targetInfo.ExtraAttributes {
		attrs[k] = v
	}
	exports := map[string]pulumi.Input{
		"k8sClusterId":           res.ClusterID,
		"k8sBaseDomain":          res.BaseDomain,
		"publicGatewayIp":        res.PublicGatewayIP,
		"protectionBypassSecret": res.ProtectionBypassSecret,
	}
	if pulumix.IsSet(res.targetInfo.ACMEDNSZoneName) {
		exports["acmeDnsNameServers"] = res.ACMEDNSNameServers
		exports["acmeDnsZoneName"] = res.ACMEDNSZoneName
		exports["acmeServiceAccountEmail"] = res.ACMEServiceAccountEmail
	}
	return core.LinkDescriptor{
		Name:         info.Name,
		Kind:         info.Kind,
		Attributes:   attrs,
		StackExports: exports,
	}
}

func buildManagedClusterResourceOutputs(res *ManagedCluster) pulumi.Map {
	return pulumi.Map{
		"clusterId":               res.ClusterID,
		"clusterName":             res.ClusterName,
		"cloud":                   res.Cloud,
		"orchestrator":            res.Orchestrator,
		"endpoint":                res.Endpoint,
		"baseDomain":              res.BaseDomain,
		"gatewayNamespace":        res.GatewayNamespace,
		"publicGatewayName":       res.PublicGatewayName,
		"publicGatewayIp":         res.PublicGatewayIP,
		"protectionBypassHeader":  res.ProtectionBypassHeader,
		"protectionBypassSecret":  res.ProtectionBypassSecret,
		"acmeClusterIssuer":       res.ACMEClusterIssuer,
		"acmeDnsZoneName":         res.ACMEDNSZoneName,
		"acmeDnsNameServers":      res.ACMEDNSNameServers,
		"acmeServiceAccountEmail": res.ACMEServiceAccountEmail,
		"workloadIdentityPool":    res.WorkloadIdentityPool,
		"gcpProject":              res.GCPProject,
		"gcpProjectNumber":        res.GCPProjectNumber,
	}
}

func resolveContainerResources(explicit *ResourceLimits, data managedClusterData) resolvedResources {
	var l ResourceLimits
	if explicit != nil {
		l = *explicit
	}
	pick := func(val string, clusterOut pulumi.StringOutput, fallback string) pulumi.StringOutput {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			return pulumi.String(trimmed).ToStringOutput()
		}
		return pulumix.OrDefaultString(clusterOut, fallback)
	}
	return resolvedResources{
		cpuReq: pick(l.CPURequest, data.defaultCPURequest, DefaultCPURequest),
		memReq: pick(l.MemoryRequest, data.defaultMemoryRequest, DefaultMemoryRequest),
		cpuLim: pick(l.CPULimit, data.defaultCPULimit, DefaultCPULimit),
		memLim: pick(l.MemoryLimit, data.defaultMemoryLimit, DefaultMemoryLimit),
	}
}

func checkClusterProjectAllowed(project string, data managedClusterData) error {
	if !data.allowedProjectsKnown || len(data.allowedProjects) == 0 {
		return nil
	}
	for _, allowed := range data.allowedProjects {
		if strings.TrimSpace(allowed) == project {
			return nil
		}
	}
	return fmt.Errorf("%w: project %q is not permitted by ManagedClusterArgs.AllowedProjects", ErrProjectNotAllowed, project)
}

func enforceRemoteClusterProjectAllowed(project string, data managedClusterData, passThrough pulumi.StringOutput) pulumi.StringOutput {
	if data.allowedProjectsKnown || !pulumix.IsSet(data.allowedProjectsOut) {
		return passThrough
	}
	return pulumi.All(data.allowedProjectsOut, passThrough).ApplyT(func(vs []any) (string, error) {
		csv, _ := vs[0].(string)
		val, _ := vs[1].(string)
		allowed := goutils.SplitCSV(csv)
		if len(allowed) == 0 {
			return val, nil
		}
		for _, p := range allowed {
			if p == project {
				return val, nil
			}
		}
		return "", fmt.Errorf("%w: project %q is not permitted by ManagedClusterArgs.AllowedProjects", ErrProjectNotAllowed, project)
	}).(pulumi.StringOutput)
}

type stackNamespaceState struct {
	Namespace          *corev1.Namespace
	LimitRange         *corev1.LimitRange
	ServiceAccount     *corev1.ServiceAccount
	Name               string
	ServiceAccountName string
}

var (
	memoMu         sync.Mutex
	memoProviders  = map[*pulumi.Context]map[string]*kubernetes.Provider{}
	memoNamespaces = map[*pulumi.Context]map[string]*stackNamespaceState{}
)

func resolveClusterProvider(ctx *pulumi.Context, data managedClusterData) (*kubernetes.Provider, error) {
	if data.local != nil && data.local.Provider != nil {
		return data.local.Provider, nil
	}
	memoMu.Lock()
	byKey, ok := memoProviders[ctx]
	if !ok {
		byKey = map[string]*kubernetes.Provider{}
		memoProviders[ctx] = byKey
	}
	if existing, found := byKey[data.providerKey]; found {
		memoMu.Unlock()
		return existing, nil
	}
	memoMu.Unlock()

	provArgs := &kubernetes.ProviderArgs{}
	if pulumix.IsSet(data.kubeconfig) {
		provArgs.Kubeconfig = data.kubeconfig
	}
	if pulumix.IsSet(data.contextName) {
		provArgs.Context = data.contextName
	}
	prov, err := kubernetes.NewProvider(ctx, core.BoundedName("openbase-k8s-provider-"+data.providerKey, 63), provArgs)
	if err != nil {
		return nil, err
	}
	memoMu.Lock()
	memoProviders[ctx][data.providerKey] = prov
	memoMu.Unlock()
	return prov, nil
}

func ensureStackNamespace(
	ctx *pulumi.Context,
	provider *kubernetes.Provider,
	data managedClusterData,
	meta core.ResourceMeta,
	extraLabels map[string]string,
) (*stackNamespaceState, error) {
	nsName := core.BoundedName(fmt.Sprintf("%s-%s", meta.Project, meta.Environment), 63)
	memoKey := data.providerKey + "/" + nsName

	memoMu.Lock()
	byKey, ok := memoNamespaces[ctx]
	if !ok {
		byKey = map[string]*stackNamespaceState{}
		memoNamespaces[ctx] = byKey
	}
	if existing, found := byKey[memoKey]; found {
		memoMu.Unlock()
		return existing, nil
	}
	memoMu.Unlock()

	labels := canonicalK8sLabels(meta, extraLabels)
	nsOpts := []pulumi.ResourceOption{pulumi.Provider(provider)}
	if meta.Environment.IsProtected() {
		nsOpts = append(nsOpts, pulumi.Protect(true))
	}
	ns, err := corev1.NewNamespace(ctx, "k8s-ns-"+nsName, &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(nsName), Labels: labels},
	}, nsOpts...)
	if err != nil {
		return nil, err
	}

	r := resolveContainerResources(nil, data)
	lr, err := corev1.NewLimitRange(ctx, "k8s-lr-"+nsName, &corev1.LimitRangeArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-defaults"), Namespace: pulumi.String(nsName), Labels: labels},
		Spec: &corev1.LimitRangeSpecArgs{
			Limits: corev1.LimitRangeItemArray{
				&corev1.LimitRangeItemArgs{
					Type:           pulumi.String("Container"),
					DefaultRequest: pulumi.StringMap{"cpu": r.cpuReq, "memory": r.memReq},
					Default:        pulumi.StringMap{"cpu": r.cpuLim, "memory": r.memLim},
				},
			},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return nil, err
	}

	sa, err := corev1.NewServiceAccount(ctx, "k8s-sa-"+nsName, &corev1.ServiceAccountArgs{
		Metadata:                     &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-workload"), Namespace: pulumi.String(nsName), Labels: labels},
		AutomountServiceAccountToken: pulumi.Bool(false),
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return nil, err
	}

	role, err := rbacv1.NewRole(ctx, "k8s-role-"+nsName, &rbacv1.RoleArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-workload-role"), Namespace: pulumi.String(nsName), Labels: labels},
		Rules: rbacv1.PolicyRuleArray{
			&rbacv1.PolicyRuleArgs{
				ApiGroups: pulumi.ToStringArray([]string{""}),
				Resources: pulumi.ToStringArray([]string{"configmaps"}),
				Verbs:     pulumi.ToStringArray([]string{"get", "list", "watch"}),
			},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return nil, err
	}

	_, err = rbacv1.NewRoleBinding(ctx, "k8s-rb-"+nsName, &rbacv1.RoleBindingArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-workload-binding"), Namespace: pulumi.String(nsName), Labels: labels},
		RoleRef:  &rbacv1.RoleRefArgs{ApiGroup: pulumi.String("rbac.authorization.k8s.io"), Kind: pulumi.String("Role"), Name: role.Metadata.Name().Elem()},
		Subjects: rbacv1.SubjectArray{
			&rbacv1.SubjectArgs{Kind: pulumi.String("ServiceAccount"), Name: sa.Metadata.Name().Elem(), Namespace: pulumi.String(nsName)},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{sa, role}))
	if err != nil {
		return nil, err
	}

	state := &stackNamespaceState{Namespace: ns, LimitRange: lr, ServiceAccount: sa, Name: nsName, ServiceAccountName: "openbase-workload"}
	memoMu.Lock()
	memoNamespaces[ctx][memoKey] = state
	memoMu.Unlock()
	return state, nil
}

func canonicalK8sLabels(meta core.ResourceMeta, extra map[string]string) pulumi.StringMap {
	labels := core.GCPLabels(meta, extra)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")
	return labels
}

func normalizedDomainOutput(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return in.ToStringOutput().ApplyT(core.NormalizeDomain).(pulumi.StringOutput)
}

func resolveJWKSURI(issuer, explicit pulumi.StringInput) pulumi.StringOutput {
	if explicit != nil {
		return explicit.ToStringOutput()
	}
	if issuer == nil {
		return pulumi.String("").ToStringOutput()
	}
	return issuer.ToStringOutput().ApplyT(func(s string) string {
		if trimmed := strings.TrimRight(strings.TrimSpace(s), "/"); trimmed != "" {
			return trimmed + "/.well-known/jwks.json"
		}
		return ""
	}).(pulumi.StringOutput)
}

func extractGatewayIP(gw *apiextensions.CustomResource) pulumi.StringOutput {
	if gw == nil {
		return pulumi.String("").ToStringOutput()
	}
	return gw.OtherFields.ApplyT(func(fields map[string]any) string {
		status, ok := fields["status"].(map[string]any)
		if !ok {
			return ""
		}
		addrs, ok := status["addresses"].([]any)
		if !ok || len(addrs) == 0 {
			return ""
		}
		first, ok := addrs[0].(map[string]any)
		if !ok {
			return ""
		}
		ip, _ := first["value"].(string)
		return strings.TrimSpace(ip)
	}).(pulumi.StringOutput)
}
