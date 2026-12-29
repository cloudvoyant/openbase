// Package k8s provides vendor-neutral OpenBase Pulumi components for Kubernetes clusters, services, and isolated agent sandbox pools.
package k8s

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	corev1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/core/v1"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	rbacv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/rbac/v1"
	yamlv2 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/yaml/v2"
	"github.com/pulumi/pulumi-random/sdk/v4/go/random"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.AccountResource = (*Cluster)(nil)
	_ ClusterInput         = (*Cluster)(nil)
	_ ClusterInput         = (*ClusterRef)(nil)
)

const (
	// DefaultGatewayClassName is the default Envoy Gateway GatewayClass name.
	DefaultGatewayClassName = "eg"
	// DefaultGatewayNamespace is the default namespace hosting OpenBase cluster Gateways.
	DefaultGatewayNamespace = "openbase-gateway"
	// DefaultBypassHeaderName is the default HTTP header carrying the OpenBase protection bypass secret.
	DefaultBypassHeaderName = "x-openbase-protection-bypass"
	// DefaultCPURequest is the default pod CPU request stamped for LimitRange and GKE Cost Allocation.
	DefaultCPURequest = "100m"
	// DefaultMemoryRequest is the default pod memory request stamped for LimitRange and GKE Cost Allocation.
	DefaultMemoryRequest = "256Mi"
	// DefaultCPULimit is the default pod CPU limit configured in stack-root LimitRange objects.
	DefaultCPULimit = "1"
	// DefaultMemoryLimit is the default pod memory limit configured in stack-root LimitRange objects.
	DefaultMemoryLimit = "1Gi"
)

// ErrClusterRequired reports a missing Cluster reference on ServiceArgs or SandboxPoolArgs.
var ErrClusterRequired = errors.New("k8s: cluster is required")

// ClusterInput is satisfied by in-memory *Cluster handles and cross-stack *ClusterRef lookups.
type ClusterInput interface {
	k8sClusterValues() k8sClusterData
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
	// RedirectURL optionally overrides the fixed OAuth2 callback URL (e.g. "https://auth.gcp.cloudvoyant.io/oauth2/callback") for IdPs like Google Workspace that disallow wildcard redirect URIs.
	RedirectURL pulumi.StringInput
	// CookieDomain optionally scopes Envoy Gateway's OIDC session cookie to a shared parent domain (e.g. "gcp.cloudvoyant.io") so one fixed callback host authenticates all subdomains.
	CookieDomain pulumi.StringInput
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
	// Secret optionally supplies the bypass secret; auto-generated and exported on Cluster when omitted.
	Secret pulumi.StringInput
}

// ClusterArgs configures an organization-level Kubernetes cluster foundation in infra/platform.
type ClusterArgs struct {
	// Org overrides the organization slug used in canonical account naming and labels.
	Org string
	// Kubeconfig supplies the raw kubeconfig YAML used to connect the Pulumi Kubernetes provider.
	Kubeconfig pulumi.StringInput
	// Context optionally selects a kubeconfig context name.
	Context string
	// ClusterID sets the stable cluster identifier used for same-cluster vs cross-cluster Links routing (defaults to canonical name).
	ClusterID string
	// GatewayClassName selects the Gateway API GatewayClass for PublicGateway (defaults to "eg").
	GatewayClassName string
	// GatewayNamespace sets the namespace for OpenBase Gateways and cluster TLS Secrets (defaults to "openbase-gateway").
	GatewayNamespace string
	// InternalGatewayClassName optionally selects a dedicated GatewayClass for a network-private InternalGateway.
	InternalGatewayClassName string
	// BaseDomain sets the wildcard base domain routed through PublicGateway (e.g. "gcp.cloudvoyant.io").
	BaseDomain pulumi.StringInput
	// InternalBaseDomain optionally overrides the wildcard base domain for InternalGateway (defaults to BaseDomain).
	InternalBaseDomain pulumi.StringInput
	// TLSSecretName references a pre-existing TLS Secret in GatewayNamespace for Gateway HTTPS listeners.
	TLSSecretName pulumi.StringInput
	// TLSClusterIssuer names a cert-manager ClusterIssuer used to mint a wildcard Certificate when TLSSecretName is empty.
	TLSClusterIssuer string
	// EnableCertManager controls cert-manager bootstrap when InstallAddons is enabled (defaults to true when TLSClusterIssuer is set).
	EnableCertManager *bool
	// InternalAuth configures cluster-default Envoy Gateway authentication for internal and preview-* services.
	InternalAuth *AuthConfig
	// DefaultCPURequest sets the org-wide pod CPU request default and stack LimitRange request (defaults to "100m").
	DefaultCPURequest string
	// DefaultMemoryRequest sets the org-wide pod memory request default and stack LimitRange request (defaults to "256Mi").
	DefaultMemoryRequest string
	// DefaultCPULimit sets the org-wide stack LimitRange CPU limit (defaults to "1").
	DefaultCPULimit string
	// DefaultMemoryLimit sets the org-wide stack LimitRange memory limit (defaults to "1Gi").
	DefaultMemoryLimit string
	// EnableKnative records whether Knative Serving is enabled on the cluster (defaults to true).
	EnableKnative *bool
	// EnableAgentSandbox records whether kubernetes-sigs/agent-sandbox is enabled on the cluster (defaults to true).
	EnableAgentSandbox *bool
	// InstallAddons optionally applies upstream Apache-2.0 Envoy Gateway, cert-manager, Knative Serving, and agent-sandbox manifests via Pulumi.
	InstallAddons bool
	// WorkloadIdentityPool optionally supplies a GKE Workload Identity pool ("<gcp-project>.svc.id.goog") for keyless GCP Links.
	WorkloadIdentityPool pulumi.StringInput
	// GCPProjectNumber optionally supplies the numeric GCP project number for Workload Identity principal bindings.
	GCPProjectNumber pulumi.StringInput
	// ExtraLabels appends additional Kubernetes labels to cluster-owned namespaces and resources.
	ExtraLabels map[string]string
}

// Cluster is the provisioned organization-level Kubernetes cluster handle satisfying core.AccountResource.
type Cluster struct {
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
	// BypassPassword is the auto-generated random password backing ProtectionBypassSecret when BypassSecret is omitted.
	BypassPassword *random.RandomPassword
	// AddonResources holds optional cluster controller ConfigFile resources when InstallAddons is true.
	AddonResources []pulumi.Resource

	// ClusterID is the stable identifier exported in openbaseManifest for cross-cluster Links resolution.
	ClusterID pulumi.StringOutput
	// Kubeconfig is the secret kubeconfig string exported for cross-stack LookupCluster consumers.
	Kubeconfig pulumi.StringOutput
	// Context is the kubeconfig context name.
	Context pulumi.StringOutput
	// GatewayClassName is the Gateway API GatewayClass name for PublicGateway.
	GatewayClassName pulumi.StringOutput
	// GatewayNamespace is the Kubernetes namespace hosting cluster Gateways.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the Kubernetes resource name of PublicGateway.
	PublicGatewayName pulumi.StringOutput
	// InternalGatewayName is the Kubernetes resource name of InternalGateway (equals PublicGatewayName when shared).
	InternalGatewayName pulumi.StringOutput
	// InternalGatewayClassName is the optional separate GatewayClass name for InternalGateway.
	InternalGatewayClassName pulumi.StringOutput
	// BaseDomain is the normalized wildcard base domain for PublicGateway.
	BaseDomain pulumi.StringOutput
	// InternalBaseDomain is the normalized wildcard base domain for InternalGateway.
	InternalBaseDomain pulumi.StringOutput
	// TLSSecretName is the TLS Secret name attached to HTTPS Gateway listeners.
	TLSSecretName pulumi.StringOutput
	// TLSClusterIssuer is the cert-manager ClusterIssuer name when configured.
	TLSClusterIssuer pulumi.StringOutput
	// ProtectionBypassHeader is the header name accepted by Envoy Gateway apiKeyAuth.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret token accepted in ProtectionBypassHeader.
	ProtectionBypassSecret pulumi.StringOutput
	// DefaultCPURequest is the org-wide pod CPU request default.
	DefaultCPURequest pulumi.StringOutput
	// DefaultMemoryRequest is the org-wide pod memory request default.
	DefaultMemoryRequest pulumi.StringOutput
	// DefaultCPULimit is the org-wide LimitRange CPU limit default.
	DefaultCPULimit pulumi.StringOutput
	// DefaultMemoryLimit is the org-wide LimitRange memory limit default.
	DefaultMemoryLimit pulumi.StringOutput
	// EnableKnative indicates whether Knative Serving is enabled on the cluster.
	EnableKnative pulumi.BoolOutput
	// EnableAgentSandbox indicates whether agent-sandbox is enabled on the cluster.
	EnableAgentSandbox pulumi.BoolOutput
	// WorkloadIdentityPool is the optional GKE Workload Identity pool identifier.
	WorkloadIdentityPool pulumi.StringOutput
	// GCPProjectNumber is the optional numeric GCP project number for Workload Identity bindings.
	GCPProjectNumber pulumi.StringOutput
	// InternalAuthOIDCIssuerURL is the cluster-default staff OIDC issuer URL.
	InternalAuthOIDCIssuerURL pulumi.StringOutput
	// InternalAuthOIDCClientID is the cluster-default staff OIDC client ID.
	InternalAuthOIDCClientID pulumi.StringOutput
	// InternalAuthOIDCClientSecret is the secret cluster-default staff OIDC client secret.
	InternalAuthOIDCClientSecret pulumi.StringOutput
	// InternalAuthOIDCRedirectURL is the optional fixed OAuth2 callback URL shared across wildcard hosts.
	InternalAuthOIDCRedirectURL pulumi.StringOutput
	// InternalAuthOIDCCookieDomain is the optional shared parent cookie domain for OIDC session cookies.
	InternalAuthOIDCCookieDomain pulumi.StringOutput
	// InternalAuthJWTIssuerURL is the cluster-default M2M/CI JWT issuer URL.
	InternalAuthJWTIssuerURL pulumi.StringOutput
	// InternalAuthJWTJWKSURI is the cluster-default JWKS URI.
	InternalAuthJWTJWKSURI pulumi.StringOutput
	// InternalAuthJWTAudiences is the comma-separated list of accepted JWT audiences.
	InternalAuthJWTAudiences pulumi.StringOutput
	// InternalAuthPublicPaths is the comma-separated list of cluster-default public path prefixes.
	InternalAuthPublicPaths pulumi.StringOutput

	hasInternalAuth bool
	hasOIDCAuth     bool
	hasJWTAuth      bool
}

// ClusterRef provides typed cross-stack access to a k8s.Cluster exported in infra/platform.
type ClusterRef struct {
	// ClusterID is the stable cluster identifier read from openbaseManifest.
	ClusterID pulumi.StringOutput
	// Kubeconfig is the secret kubeconfig read from openbaseManifest.
	Kubeconfig pulumi.StringOutput
	// Context is the kubeconfig context name read from openbaseManifest.
	Context pulumi.StringOutput
	// GatewayClassName is the GatewayClass name read from openbaseManifest.
	GatewayClassName pulumi.StringOutput
	// GatewayNamespace is the Gateway namespace read from openbaseManifest.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the PublicGateway resource name read from openbaseManifest.
	PublicGatewayName pulumi.StringOutput
	// InternalGatewayName is the InternalGateway resource name read from openbaseManifest.
	InternalGatewayName pulumi.StringOutput
	// InternalGatewayClassName is the optional separate InternalGateway GatewayClass name.
	InternalGatewayClassName pulumi.StringOutput
	// BaseDomain is the wildcard base domain read from openbaseManifest.
	BaseDomain pulumi.StringOutput
	// InternalBaseDomain is the internal wildcard base domain read from openbaseManifest.
	InternalBaseDomain pulumi.StringOutput
	// TLSSecretName is the Gateway TLS Secret name read from openbaseManifest.
	TLSSecretName pulumi.StringOutput
	// TLSClusterIssuer is the cert-manager ClusterIssuer name read from openbaseManifest.
	TLSClusterIssuer pulumi.StringOutput
	// ProtectionBypassHeader is the protection bypass header name read from openbaseManifest.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret protection bypass token read from openbaseManifest.
	ProtectionBypassSecret pulumi.StringOutput
	// DefaultCPURequest is the org-wide pod CPU request default read from openbaseManifest.
	DefaultCPURequest pulumi.StringOutput
	// DefaultMemoryRequest is the org-wide pod memory request default read from openbaseManifest.
	DefaultMemoryRequest pulumi.StringOutput
	// DefaultCPULimit is the org-wide LimitRange CPU limit read from openbaseManifest.
	DefaultCPULimit pulumi.StringOutput
	// DefaultMemoryLimit is the org-wide LimitRange memory limit read from openbaseManifest.
	DefaultMemoryLimit pulumi.StringOutput
	// EnableKnative indicates whether Knative Serving is enabled on the referenced cluster.
	EnableKnative pulumi.BoolOutput
	// EnableAgentSandbox indicates whether agent-sandbox is enabled on the referenced cluster.
	EnableAgentSandbox pulumi.BoolOutput
	// WorkloadIdentityPool is the optional GKE Workload Identity pool identifier.
	WorkloadIdentityPool pulumi.StringOutput
	// GCPProjectNumber is the optional numeric GCP project number for Workload Identity bindings.
	GCPProjectNumber pulumi.StringOutput
	// InternalAuthOIDCIssuerURL is the cluster-default staff OIDC issuer URL.
	InternalAuthOIDCIssuerURL pulumi.StringOutput
	// InternalAuthOIDCClientID is the cluster-default staff OIDC client ID.
	InternalAuthOIDCClientID pulumi.StringOutput
	// InternalAuthOIDCClientSecret is the secret cluster-default staff OIDC client secret.
	InternalAuthOIDCClientSecret pulumi.StringOutput
	// InternalAuthOIDCRedirectURL is the optional fixed OAuth2 callback URL shared across wildcard hosts.
	InternalAuthOIDCRedirectURL pulumi.StringOutput
	// InternalAuthOIDCCookieDomain is the optional shared parent cookie domain for OIDC session cookies.
	InternalAuthOIDCCookieDomain pulumi.StringOutput
	// InternalAuthJWTIssuerURL is the cluster-default M2M/CI JWT issuer URL.
	InternalAuthJWTIssuerURL pulumi.StringOutput
	// InternalAuthJWTJWKSURI is the cluster-default JWKS URI.
	InternalAuthJWTJWKSURI pulumi.StringOutput
	// InternalAuthJWTAudiences is the comma-separated list of accepted JWT audiences.
	InternalAuthJWTAudiences pulumi.StringOutput
	// InternalAuthPublicPaths is the comma-separated list of cluster-default public path prefixes.
	InternalAuthPublicPaths pulumi.StringOutput

	aliasName string
	hasAuth   pulumi.BoolOutput
}

// NewCluster provisions an organization-level Kubernetes Cluster component satisfying core.AccountResource.
func NewCluster(ctx *pulumi.Context, name string, args *ClusterArgs, opts ...pulumi.ResourceOption) (*Cluster, error) {
	if args == nil {
		args = &ClusterArgs{}
	}
	name = defaultK8sStr(name, "k8s")
	orgScope := core.OrgScope(args.Org, ctx.Organization())
	res := &Cluster{}
	info, err := core.InitAccount(ctx, "openbase:k8s:Cluster", "k8s-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionCluster(ctx, name, info, *args, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildClusterLink(info, res))
	return res, registerClusterOutputs(ctx, res)
}

// LookupCluster resolves a k8s.Cluster by optional alias name from an infra/platform ScopeRef.
// When multiple clusters exist in openbaseManifest and no alias is supplied, resolving outputs fails with core.ErrAmbiguousResource.
func LookupCluster(plat *core.ScopeRef, name ...string) *ClusterRef {
	if plat == nil {
		return nil
	}
	aliasName := firstAlias(name)
	return &ClusterRef{
		ClusterID:                    unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "clusterId")),
		Kubeconfig:                   secretAttr(plat.ManifestAttr("k8s-cluster", name, "kubeconfig")),
		Context:                      unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "context")),
		GatewayClassName:             unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "gatewayClassName")),
		GatewayNamespace:             unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "gatewayNamespace")),
		PublicGatewayName:            unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "publicGatewayName")),
		InternalGatewayName:          unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalGatewayName")),
		InternalGatewayClassName:     unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalGatewayClassName")),
		BaseDomain:                   unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "baseDomain", "k8sBaseDomain")),
		InternalBaseDomain:           unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalBaseDomain")),
		TLSSecretName:                unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "tlsSecretName")),
		TLSClusterIssuer:             unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "tlsClusterIssuer")),
		ProtectionBypassHeader:       unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "protectionBypassHeader")),
		ProtectionBypassSecret:       secretAttr(plat.ManifestAttr("k8s-cluster", name, "protectionBypassSecret")),
		DefaultCPURequest:            unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultCpuRequest")),
		DefaultMemoryRequest:         unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultMemoryRequest")),
		DefaultCPULimit:              unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultCpuLimit")),
		DefaultMemoryLimit:           unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultMemoryLimit")),
		EnableKnative:                boolAttr(unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "enableKnative")), true),
		EnableAgentSandbox:           boolAttr(unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "enableAgentSandbox")), true),
		WorkloadIdentityPool:         unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "workloadIdentityPool")),
		GCPProjectNumber:             unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "gcpProjectNumber")),
		InternalAuthOIDCIssuerURL:    unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcIssuerUrl")),
		InternalAuthOIDCClientID:     unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcClientId")),
		InternalAuthOIDCClientSecret: secretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcClientSecret")),
		InternalAuthOIDCRedirectURL:  unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcRedirectUrl")),
		InternalAuthOIDCCookieDomain: unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcCookieDomain")),
		InternalAuthJWTIssuerURL:     unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtIssuerUrl")),
		InternalAuthJWTJWKSURI:       unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtJwksUri")),
		InternalAuthJWTAudiences:     unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtAudiences")),
		InternalAuthPublicPaths:      unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthPublicPaths")),
		aliasName:                    aliasName,
		hasAuth:                      boolAttr(unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "hasInternalAuth")), false),
	}
}

// Private helpers ------------------------------------------------------------

const (
	envoyGatewayInstallURL = "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml"
	certManagerInstallURL  = "https://github.com/cert-manager/cert-manager/releases/download/v1.22.0/cert-manager.yaml"
	knativeCRDsURL         = "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml"
	knativeCoreURL         = "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml"
	knativeNetGatewayURL   = "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml"
	agentSandboxInstallURL = "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml"
)

type k8sClusterData struct {
	local                *Cluster
	providerKey          string
	clusterID            pulumi.StringOutput
	kubeconfig           pulumi.StringOutput
	contextName          pulumi.StringOutput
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
	enableKnative        pulumi.BoolOutput
	workloadIdentityPool pulumi.StringOutput
	gcpProjectNumber     pulumi.StringOutput
	oidcIssuerURL        pulumi.StringOutput
	oidcClientID         pulumi.StringOutput
	oidcClientSecret     pulumi.StringOutput
	oidcRedirectURL      pulumi.StringOutput
	oidcCookieDomain     pulumi.StringOutput
	jwtIssuerURL         pulumi.StringOutput
	jwtJWKSURI           pulumi.StringOutput
	jwtAudiences         pulumi.StringOutput
	publicPaths          pulumi.StringOutput
	hasInternalAuthKnown bool
	hasInternalAuth      bool
	hasInternalAuthOut   pulumi.BoolOutput
}

func (c *Cluster) k8sClusterValues() k8sClusterData {
	if c == nil {
		return k8sClusterData{}
	}
	return k8sClusterData{
		local:                c,
		providerKey:          defaultK8sStr(c.OpenBaseAccount().Name, "k8s"),
		clusterID:            c.ClusterID,
		kubeconfig:           c.Kubeconfig,
		contextName:          c.Context,
		gatewayNamespace:     c.GatewayNamespace,
		publicGatewayName:    c.PublicGatewayName,
		internalGatewayName:  c.InternalGatewayName,
		baseDomain:           c.BaseDomain,
		internalBaseDomain:   c.InternalBaseDomain,
		tlsSecretName:        c.TLSSecretName,
		bypassHeader:         c.ProtectionBypassHeader,
		bypassSecret:         c.ProtectionBypassSecret,
		defaultCPURequest:    c.DefaultCPURequest,
		defaultMemoryRequest: c.DefaultMemoryRequest,
		defaultCPULimit:      c.DefaultCPULimit,
		defaultMemoryLimit:   c.DefaultMemoryLimit,
		enableKnative:        c.EnableKnative,
		workloadIdentityPool: c.WorkloadIdentityPool,
		gcpProjectNumber:     c.GCPProjectNumber,
		oidcIssuerURL:        c.InternalAuthOIDCIssuerURL,
		oidcClientID:         c.InternalAuthOIDCClientID,
		oidcClientSecret:     c.InternalAuthOIDCClientSecret,
		oidcRedirectURL:      c.InternalAuthOIDCRedirectURL,
		oidcCookieDomain:     c.InternalAuthOIDCCookieDomain,
		jwtIssuerURL:         c.InternalAuthJWTIssuerURL,
		jwtJWKSURI:           c.InternalAuthJWTJWKSURI,
		jwtAudiences:         c.InternalAuthJWTAudiences,
		publicPaths:          c.InternalAuthPublicPaths,
		hasInternalAuthKnown: true,
		hasInternalAuth:      c.hasInternalAuth,
		hasInternalAuthOut:   pulumi.Bool(c.hasInternalAuth).ToBoolOutput(),
	}
}

func (r *ClusterRef) k8sClusterValues() k8sClusterData {
	if r == nil {
		return k8sClusterData{}
	}
	return k8sClusterData{
		providerKey:          defaultK8sStr(r.aliasName, "k8s"),
		clusterID:            r.ClusterID,
		kubeconfig:           r.Kubeconfig,
		contextName:          r.Context,
		gatewayNamespace:     r.GatewayNamespace,
		publicGatewayName:    r.PublicGatewayName,
		internalGatewayName:  r.InternalGatewayName,
		baseDomain:           r.BaseDomain,
		internalBaseDomain:   r.InternalBaseDomain,
		tlsSecretName:        r.TLSSecretName,
		bypassHeader:         r.ProtectionBypassHeader,
		bypassSecret:         r.ProtectionBypassSecret,
		defaultCPURequest:    r.DefaultCPURequest,
		defaultMemoryRequest: r.DefaultMemoryRequest,
		defaultCPULimit:      r.DefaultCPULimit,
		defaultMemoryLimit:   r.DefaultMemoryLimit,
		enableKnative:        r.EnableKnative,
		workloadIdentityPool: r.WorkloadIdentityPool,
		gcpProjectNumber:     r.GCPProjectNumber,
		oidcIssuerURL:        r.InternalAuthOIDCIssuerURL,
		oidcClientID:         r.InternalAuthOIDCClientID,
		oidcClientSecret:     r.InternalAuthOIDCClientSecret,
		oidcRedirectURL:      r.InternalAuthOIDCRedirectURL,
		oidcCookieDomain:     r.InternalAuthOIDCCookieDomain,
		jwtIssuerURL:         r.InternalAuthJWTIssuerURL,
		jwtJWKSURI:           r.InternalAuthJWTJWKSURI,
		jwtAudiences:         r.InternalAuthJWTAudiences,
		publicPaths:          r.InternalAuthPublicPaths,
		hasInternalAuthKnown: false,
		hasInternalAuthOut:   r.hasAuth,
	}
}

type stackNamespaceState struct {
	Namespace          *corev1.Namespace
	LimitRange         *corev1.LimitRange
	ServiceAccount     *corev1.ServiceAccount
	Role               *rbacv1.Role
	RoleBinding        *rbacv1.RoleBinding
	Name               string
	ServiceAccountName string
}

var (
	memoMu         sync.Mutex
	memoProviders  = map[*pulumi.Context]map[string]*kubernetes.Provider{}
	memoNamespaces = map[*pulumi.Context]map[string]*stackNamespaceState{}
)

func resolveClusterProvider(ctx *pulumi.Context, data k8sClusterData) (*kubernetes.Provider, error) {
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

	provName := core.BoundedName("openbase-k8s-provider-"+data.providerKey, 63)
	provArgs := &kubernetes.ProviderArgs{}
	if isK8sOutputSet(data.kubeconfig) {
		provArgs.Kubeconfig = data.kubeconfig
	}
	if isK8sOutputSet(data.contextName) {
		provArgs.Context = data.contextName
	}
	prov, err := kubernetes.NewProvider(ctx, provName, provArgs)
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
	data k8sClusterData,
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

	state, err := createStackNamespace(ctx, provider, data, meta, nsName, extraLabels)
	if err != nil {
		return nil, err
	}
	memoMu.Lock()
	memoNamespaces[ctx][memoKey] = state
	memoMu.Unlock()
	return state, nil
}

func createStackNamespace(
	ctx *pulumi.Context,
	provider *kubernetes.Provider,
	data k8sClusterData,
	meta core.ResourceMeta,
	nsName string,
	extraLabels map[string]string,
) (*stackNamespaceState, error) {
	labels := canonicalK8sLabels(meta, extraLabels)
	nsOpts := []pulumi.ResourceOption{pulumi.Provider(provider)}
	if meta.Environment.IsProtected() {
		nsOpts = append(nsOpts, pulumi.Protect(true))
	}
	ns, err := corev1.NewNamespace(ctx, "k8s-ns-"+nsName, &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:   pulumi.String(nsName),
			Labels: labels,
		},
	}, nsOpts...)
	if err != nil {
		return nil, err
	}
	lr, err := createNamespaceLimitRange(ctx, provider, ns, nsName, labels, data)
	if err != nil {
		return nil, err
	}
	sa, role, binding, err := createBaselineRBAC(ctx, provider, ns, nsName, labels)
	if err != nil {
		return nil, err
	}
	return &stackNamespaceState{
		Namespace:          ns,
		LimitRange:         lr,
		ServiceAccount:     sa,
		Role:               role,
		RoleBinding:        binding,
		Name:               nsName,
		ServiceAccountName: "openbase-workload",
	}, nil
}

func createNamespaceLimitRange(
	ctx *pulumi.Context,
	provider *kubernetes.Provider,
	ns *corev1.Namespace,
	nsName string,
	labels pulumi.StringMap,
	data k8sClusterData,
) (*corev1.LimitRange, error) {
	return corev1.NewLimitRange(ctx, "k8s-lr-"+nsName, &corev1.LimitRangeArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("openbase-defaults"),
			Namespace: ns.Metadata.Name(),
			Labels:    labels,
		},
		Spec: &corev1.LimitRangeSpecArgs{
			Limits: corev1.LimitRangeItemArray{
				&corev1.LimitRangeItemArgs{
					Type: pulumi.String("Container"),
					DefaultRequest: pulumi.StringMap{
						"cpu":    nonEmptyOutputOr(data.defaultCPURequest, DefaultCPURequest),
						"memory": nonEmptyOutputOr(data.defaultMemoryRequest, DefaultMemoryRequest),
					},
					Default: pulumi.StringMap{
						"cpu":    nonEmptyOutputOr(data.defaultCPULimit, DefaultCPULimit),
						"memory": nonEmptyOutputOr(data.defaultMemoryLimit, DefaultMemoryLimit),
					},
				},
			},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
}

func createBaselineRBAC(
	ctx *pulumi.Context,
	provider *kubernetes.Provider,
	ns *corev1.Namespace,
	nsName string,
	labels pulumi.StringMap,
) (*corev1.ServiceAccount, *rbacv1.Role, *rbacv1.RoleBinding, error) {
	saName := "openbase-workload"
	sa, err := corev1.NewServiceAccount(ctx, "k8s-sa-"+nsName, &corev1.ServiceAccountArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(saName),
			Namespace: ns.Metadata.Name(),
			Labels:    labels,
		},
		AutomountServiceAccountToken: pulumi.Bool(false),
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return nil, nil, nil, err
	}
	role, err := rbacv1.NewRole(ctx, "k8s-role-"+nsName, &rbacv1.RoleArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("openbase-workload-role"),
			Namespace: ns.Metadata.Name(),
			Labels:    labels,
		},
		Rules: rbacv1.PolicyRuleArray{
			&rbacv1.PolicyRuleArgs{
				ApiGroups: pulumi.ToStringArray([]string{""}),
				Resources: pulumi.ToStringArray([]string{"configmaps"}),
				Verbs:     pulumi.ToStringArray([]string{"get", "list", "watch"}),
			},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return nil, nil, nil, err
	}
	binding, err := rbacv1.NewRoleBinding(ctx, "k8s-rb-"+nsName, &rbacv1.RoleBindingArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("openbase-workload-binding"),
			Namespace: ns.Metadata.Name(),
			Labels:    labels,
		},
		RoleRef: &rbacv1.RoleRefArgs{
			ApiGroup: pulumi.String("rbac.authorization.k8s.io"),
			Kind:     pulumi.String("Role"),
			Name:     role.Metadata.Name().Elem(),
		},
		Subjects: rbacv1.SubjectArray{
			&rbacv1.SubjectArgs{
				Kind:      pulumi.String("ServiceAccount"),
				Name:      sa.Metadata.Name().Elem(),
				Namespace: ns.Metadata.Name(),
			},
		},
	}, pulumi.Provider(provider), pulumi.DependsOn([]pulumi.Resource{sa, role}))
	return sa, role, binding, err
}

func provisionCluster(ctx *pulumi.Context, name string, info core.AccountInfo, spec ClusterArgs, res *Cluster) error {
	initClusterFields(info, spec, res)
	prov, err := createClusterProvider(ctx, name, spec, res)
	if err != nil {
		return err
	}
	res.Provider = prov
	if err := initClusterInternalAuth(ctx, name, spec, res); err != nil {
		return err
	}
	if err := installOptionalAddons(ctx, name, spec, prov, res); err != nil {
		return err
	}
	return createClusterGateways(ctx, name, info, spec, prov, res)
}

func initClusterFields(info core.AccountInfo, spec ClusterArgs, res *Cluster) {
	clusterID := defaultK8sStr(spec.ClusterID, info.CanonicalName)
	gwClass := defaultK8sStr(spec.GatewayClassName, DefaultGatewayClassName)
	gwNS := defaultK8sStr(spec.GatewayNamespace, DefaultGatewayNamespace)
	baseDomain := normalizedDomainOutput(spec.BaseDomain)
	internalDomain := baseDomain
	if spec.InternalBaseDomain != nil {
		internalDomain = normalizedDomainOutput(spec.InternalBaseDomain)
	}
	enableKnative := boolPtrOrDefault(spec.EnableKnative, true)
	enableSandbox := boolPtrOrDefault(spec.EnableAgentSandbox, true)

	res.ClusterID = pulumi.String(clusterID).ToStringOutput()
	res.Kubeconfig = optionalSecretInput(spec.Kubeconfig)
	res.Context = pulumi.String(spec.Context).ToStringOutput()
	res.GatewayClassName = pulumi.String(gwClass).ToStringOutput()
	res.GatewayNamespace = pulumi.String(gwNS).ToStringOutput()
	res.InternalGatewayClassName = pulumi.String(spec.InternalGatewayClassName).ToStringOutput()
	res.BaseDomain = baseDomain
	res.InternalBaseDomain = internalDomain
	res.TLSClusterIssuer = pulumi.String(spec.TLSClusterIssuer).ToStringOutput()
	res.TLSSecretName = resolveClusterTLSSecretName(info.Name, spec)
	res.DefaultCPURequest = pulumi.String(defaultK8sStr(spec.DefaultCPURequest, DefaultCPURequest)).ToStringOutput()
	res.DefaultMemoryRequest = pulumi.String(defaultK8sStr(spec.DefaultMemoryRequest, DefaultMemoryRequest)).ToStringOutput()
	res.DefaultCPULimit = pulumi.String(defaultK8sStr(spec.DefaultCPULimit, DefaultCPULimit)).ToStringOutput()
	res.DefaultMemoryLimit = pulumi.String(defaultK8sStr(spec.DefaultMemoryLimit, DefaultMemoryLimit)).ToStringOutput()
	res.EnableKnative = pulumi.Bool(enableKnative).ToBoolOutput()
	res.EnableAgentSandbox = pulumi.Bool(enableSandbox).ToBoolOutput()
	res.WorkloadIdentityPool = optionalStringInput(spec.WorkloadIdentityPool)
	res.GCPProjectNumber = optionalStringInput(spec.GCPProjectNumber)
}

func resolveClusterTLSSecretName(name string, spec ClusterArgs) pulumi.StringOutput {
	if spec.TLSSecretName != nil {
		return spec.TLSSecretName.ToStringOutput()
	}
	if spec.TLSClusterIssuer != "" && spec.BaseDomain != nil {
		return pulumi.String(core.BoundedName(name+"-wildcard-tls", 63)).ToStringOutput()
	}
	return pulumi.String("").ToStringOutput()
}

func createClusterProvider(ctx *pulumi.Context, name string, spec ClusterArgs, parent pulumi.Resource) (*kubernetes.Provider, error) {
	provArgs := &kubernetes.ProviderArgs{}
	if spec.Kubeconfig != nil {
		provArgs.Kubeconfig = spec.Kubeconfig
	}
	if spec.Context != "" {
		provArgs.Context = pulumi.String(spec.Context)
	}
	return kubernetes.NewProvider(ctx, name+"-provider", provArgs, pulumi.Parent(parent))
}

func initClusterInternalAuth(ctx *pulumi.Context, name string, spec ClusterArgs, res *Cluster) error {
	auth := spec.InternalAuth
	if auth == nil {
		setEmptyInternalAuth(res)
		return nil
	}
	res.hasInternalAuth = true
	res.hasOIDCAuth = auth.OIDC != nil && auth.OIDC.IssuerURL != nil
	res.hasJWTAuth = auth.JWT != nil && auth.JWT.IssuerURL != nil
	if err := initClusterBypassAuth(ctx, name, auth.Bypass, res); err != nil {
		return err
	}
	initClusterOIDCAuth(auth.OIDC, res)
	initClusterJWTAuth(auth.JWT, res)
	res.InternalAuthPublicPaths = pulumi.String(strings.Join(auth.PublicPaths, ",")).ToStringOutput()
	return nil
}

func initClusterBypassAuth(ctx *pulumi.Context, name string, bypass *BypassAuthConfig, res *Cluster) error {
	hdr := DefaultBypassHeaderName
	if bypass != nil && bypass.HeaderName != "" {
		hdr = bypass.HeaderName
	}
	res.ProtectionBypassHeader = pulumi.String(hdr).ToStringOutput()
	if bypass != nil && bypass.Secret != nil {
		res.ProtectionBypassSecret = pulumi.ToSecret(bypass.Secret.ToStringOutput()).(pulumi.StringOutput)
		return nil
	}
	pw, err := random.NewRandomPassword(ctx, name+"-bypass-secret", &random.RandomPasswordArgs{
		Length:  pulumi.Int(32),
		Special: pulumi.Bool(false),
	}, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.BypassPassword = pw
	res.ProtectionBypassSecret = pulumi.ToSecret(pw.Result).(pulumi.StringOutput)
	return nil
}

func initClusterOIDCAuth(oidc *OIDCAuthConfig, res *Cluster) {
	if oidc == nil {
		empty := pulumi.String("").ToStringOutput()
		res.InternalAuthOIDCIssuerURL = empty
		res.InternalAuthOIDCClientID = empty
		res.InternalAuthOIDCClientSecret = empty
		res.InternalAuthOIDCRedirectURL = empty
		res.InternalAuthOIDCCookieDomain = empty
		return
	}
	res.InternalAuthOIDCIssuerURL = optionalStringInput(oidc.IssuerURL)
	res.InternalAuthOIDCClientID = optionalStringInput(oidc.ClientID)
	res.InternalAuthOIDCClientSecret = optionalSecretInput(oidc.ClientSecret)
	res.InternalAuthOIDCRedirectURL = optionalStringInput(oidc.RedirectURL)
	res.InternalAuthOIDCCookieDomain = optionalStringInput(oidc.CookieDomain)
}

func initClusterJWTAuth(jwt *JWTAuthConfig, res *Cluster) {
	if jwt == nil {
		empty := pulumi.String("").ToStringOutput()
		res.InternalAuthJWTIssuerURL = empty
		res.InternalAuthJWTJWKSURI = empty
		res.InternalAuthJWTAudiences = empty
		return
	}
	res.InternalAuthJWTIssuerURL = optionalStringInput(jwt.IssuerURL)
	res.InternalAuthJWTJWKSURI = resolveJWKSURI(jwt.IssuerURL, jwt.JWKSURI)
	res.InternalAuthJWTAudiences = pulumi.String(strings.Join(jwt.Audiences, ",")).ToStringOutput()
}

func setEmptyInternalAuth(res *Cluster) {
	empty := pulumi.String("").ToStringOutput()
	res.ProtectionBypassHeader = pulumi.String(DefaultBypassHeaderName).ToStringOutput()
	res.ProtectionBypassSecret = empty
	res.InternalAuthOIDCIssuerURL = empty
	res.InternalAuthOIDCClientID = empty
	res.InternalAuthOIDCClientSecret = empty
	res.InternalAuthOIDCRedirectURL = empty
	res.InternalAuthOIDCCookieDomain = empty
	res.InternalAuthJWTIssuerURL = empty
	res.InternalAuthJWTJWKSURI = empty
	res.InternalAuthJWTAudiences = empty
	res.InternalAuthPublicPaths = empty
}

func installOptionalAddons(
	ctx *pulumi.Context,
	name string,
	spec ClusterArgs,
	prov *kubernetes.Provider,
	res *Cluster,
) error {
	if !spec.InstallAddons {
		return nil
	}
	addons := []struct {
		suffix string
		url    string
		enable bool
	}{
		{suffix: "envoy-gateway", url: envoyGatewayInstallURL, enable: true},
		{suffix: "cert-manager", url: certManagerInstallURL, enable: boolPtrOrDefault(spec.EnableCertManager, spec.TLSClusterIssuer != "")},
		{suffix: "knative-crds", url: knativeCRDsURL, enable: boolPtrOrDefault(spec.EnableKnative, true)},
		{suffix: "knative-core", url: knativeCoreURL, enable: boolPtrOrDefault(spec.EnableKnative, true)},
		{suffix: "knative-net-gateway", url: knativeNetGatewayURL, enable: boolPtrOrDefault(spec.EnableKnative, true)},
		{suffix: "agent-sandbox", url: agentSandboxInstallURL, enable: boolPtrOrDefault(spec.EnableAgentSandbox, true)},
	}
	var prev []pulumi.Resource
	for _, addon := range addons {
		if !addon.enable {
			continue
		}
		cf, err := yamlv2.NewConfigFile(ctx, fmt.Sprintf("%s-addon-%s", name, addon.suffix), &yamlv2.ConfigFileArgs{
			File: pulumi.String(addon.url),
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(prev))
		if err != nil {
			return err
		}
		res.AddonResources = append(res.AddonResources, cf)
		prev = []pulumi.Resource{cf}
	}
	return nil
}

func createClusterGateways(
	ctx *pulumi.Context,
	name string,
	info core.AccountInfo,
	spec ClusterArgs,
	prov *kubernetes.Provider,
	res *Cluster,
) error {
	gwNSName := defaultK8sStr(spec.GatewayNamespace, DefaultGatewayNamespace)
	gwClass := defaultK8sStr(spec.GatewayClassName, DefaultGatewayClassName)
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")

	nsDeps := append([]pulumi.Resource(nil), res.AddonResources...)
	ns, err := corev1.NewNamespace(ctx, name+"-gw-ns", &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:   pulumi.String(gwNSName),
			Labels: labels,
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(nsDeps))
	if err != nil {
		return err
	}
	res.GatewayNamespaceResource = ns

	if err := createOptionalWildcardCert(ctx, name, gwNSName, labels, spec, prov, ns, res); err != nil {
		return err
	}

	pubGWName := core.BoundedName(name+"-public", 63)
	pubGW, err := createGatewayCR(ctx, name+"-public-gw", pubGWName, gwNSName, gwClass, labels, res.BaseDomain, res.TLSSecretName, prov, ns, res)
	if err != nil {
		return err
	}
	res.PublicGateway = pubGW
	res.PublicGatewayName = pulumi.String(pubGWName).ToStringOutput()

	if spec.InternalGatewayClassName == "" {
		res.InternalGatewayName = res.PublicGatewayName
		return nil
	}
	intGWName := core.BoundedName(name+"-internal", 63)
	intGW, err := createGatewayCR(ctx, name+"-internal-gw", intGWName, gwNSName, spec.InternalGatewayClassName, labels, res.InternalBaseDomain, res.TLSSecretName, prov, ns, res)
	if err != nil {
		return err
	}
	res.InternalGateway = intGW
	res.InternalGatewayName = pulumi.String(intGWName).ToStringOutput()
	return nil
}

func createOptionalWildcardCert(
	ctx *pulumi.Context,
	name, gwNS string,
	labels pulumi.StringMap,
	spec ClusterArgs,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	res *Cluster,
) error {
	if spec.TLSClusterIssuer == "" || spec.BaseDomain == nil || spec.TLSSecretName != nil {
		return nil
	}
	cert, err := apiextensions.NewCustomResource(ctx, name+"-wildcard-cert", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("cert-manager.io/v1"),
		Kind:       pulumi.String("Certificate"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      res.TLSSecretName,
			Namespace: pulumi.String(gwNS),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"secretName": res.TLSSecretName,
				"issuerRef": map[string]any{
					"name": spec.TLSClusterIssuer,
					"kind": "ClusterIssuer",
				},
				"dnsNames": pulumi.StringArray{
					pulumi.Sprintf("*.%s", res.BaseDomain),
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return err
	}
	res.WildcardCertificate = cert
	return nil
}

func createGatewayCR(
	ctx *pulumi.Context,
	logicalName, gwName, gwNS, gwClass string,
	labels pulumi.StringMap,
	baseDomain, tlsSecretName pulumi.StringOutput,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	parent pulumi.Resource,
) (*apiextensions.CustomResource, error) {
	listeners := buildGatewayListeners(baseDomain, tlsSecretName)
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("Gateway"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(gwName),
			Namespace: pulumi.String(gwNS),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"gatewayClassName": gwClass,
				"listeners":        listeners,
			},
		},
	}, pulumi.Parent(parent), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
}

func buildGatewayListeners(baseDomain, tlsSecretName pulumi.StringOutput) pulumi.Output {
	return pulumi.All(baseDomain, tlsSecretName).ApplyT(func(vs []any) []map[string]any {
		domain, _ := vs[0].(string)
		tlsSecret, _ := vs[1].(string)
		allowed := map[string]any{
			"namespaces": map[string]any{"from": "All"},
		}
		httpListener := map[string]any{
			"name":          "http",
			"protocol":      "HTTP",
			"port":          80,
			"allowedRoutes": allowed,
		}
		if domain != "" {
			httpListener["hostname"] = "*." + domain
		}
		listeners := []map[string]any{httpListener}
		if tlsSecret != "" {
			httpsListener := map[string]any{
				"name":          "https",
				"protocol":      "HTTPS",
				"port":          443,
				"allowedRoutes": allowed,
				"tls": map[string]any{
					"mode": "Terminate",
					"certificateRefs": []map[string]any{
						{"kind": "Secret", "name": tlsSecret},
					},
				},
			}
			if domain != "" {
				httpsListener["hostname"] = "*." + domain
			}
			listeners = append(listeners, httpsListener)
		}
		return listeners
	})
}

func buildClusterLink(info core.AccountInfo, res *Cluster) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"clusterId":                    res.ClusterID,
		"kubeconfig":                   res.Kubeconfig,
		"context":                      res.Context,
		"gatewayClassName":             res.GatewayClassName,
		"gatewayNamespace":             res.GatewayNamespace,
		"publicGatewayName":            res.PublicGatewayName,
		"internalGatewayName":          res.InternalGatewayName,
		"internalGatewayClassName":     res.InternalGatewayClassName,
		"baseDomain":                   res.BaseDomain,
		"internalBaseDomain":           res.InternalBaseDomain,
		"tlsSecretName":                res.TLSSecretName,
		"tlsClusterIssuer":             res.TLSClusterIssuer,
		"protectionBypassHeader":       res.ProtectionBypassHeader,
		"protectionBypassSecret":       res.ProtectionBypassSecret,
		"defaultCpuRequest":            res.DefaultCPURequest,
		"defaultMemoryRequest":         res.DefaultMemoryRequest,
		"defaultCpuLimit":              res.DefaultCPULimit,
		"defaultMemoryLimit":           res.DefaultMemoryLimit,
		"enableKnative":                boolOutputToString(res.EnableKnative),
		"enableAgentSandbox":           boolOutputToString(res.EnableAgentSandbox),
		"workloadIdentityPool":         res.WorkloadIdentityPool,
		"gcpProjectNumber":             res.GCPProjectNumber,
		"hasInternalAuth":              pulumi.String(boolToStr(res.hasInternalAuth)).ToStringOutput(),
		"internalAuthOidcIssuerUrl":    res.InternalAuthOIDCIssuerURL,
		"internalAuthOidcClientId":     res.InternalAuthOIDCClientID,
		"internalAuthOidcClientSecret": res.InternalAuthOIDCClientSecret,
		"internalAuthOidcRedirectUrl":  res.InternalAuthOIDCRedirectURL,
		"internalAuthOidcCookieDomain": res.InternalAuthOIDCCookieDomain,
		"internalAuthJwtIssuerUrl":     res.InternalAuthJWTIssuerURL,
		"internalAuthJwtJwksUri":       res.InternalAuthJWTJWKSURI,
		"internalAuthJwtAudiences":     res.InternalAuthJWTAudiences,
		"internalAuthPublicPaths":      res.InternalAuthPublicPaths,
	}
	return core.LinkDescriptor{
		Name:       info.Name,
		Kind:       info.Kind,
		Attributes: attrs,
		StackExports: map[string]pulumi.Input{
			"k8sClusterId":           res.ClusterID,
			"k8sBaseDomain":          res.BaseDomain,
			"protectionBypassSecret": res.ProtectionBypassSecret,
		},
	}
}

func registerClusterOutputs(ctx *pulumi.Context, res *Cluster) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"clusterId":              res.ClusterID,
		"gatewayClassName":       res.GatewayClassName,
		"gatewayNamespace":       res.GatewayNamespace,
		"publicGatewayName":      res.PublicGatewayName,
		"internalGatewayName":    res.InternalGatewayName,
		"baseDomain":             res.BaseDomain,
		"internalBaseDomain":     res.InternalBaseDomain,
		"tlsSecretName":          res.TLSSecretName,
		"protectionBypassHeader": res.ProtectionBypassHeader,
		"protectionBypassSecret": res.ProtectionBypassSecret,
		"enableKnative":          res.EnableKnative,
		"enableAgentSandbox":     res.EnableAgentSandbox,
	})
}

func canonicalK8sLabels(meta core.ResourceMeta, extra map[string]string) pulumi.StringMap {
	labels := core.GCPLabels(meta, extra)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")
	return labels
}

func defaultK8sStr(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return strings.TrimSpace(val)
	}
	return fallback
}

func firstAlias(names []string) string {
	for _, n := range names {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func boolPtrOrDefault(ptr *bool, fallback bool) bool {
	if ptr == nil {
		return fallback
	}
	return *ptr
}

func boolToStr(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func boolOutputToString(out pulumi.BoolOutput) pulumi.StringOutput {
	return out.ApplyT(func(v bool) string {
		return boolToStr(v)
	}).(pulumi.StringOutput)
}

func boolAttr(out pulumi.StringOutput, fallback bool) pulumi.BoolOutput {
	return out.ApplyT(func(v string) bool {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true":
			return true
		case "false":
			return false
		default:
			return fallback
		}
	}).(pulumi.BoolOutput)
}

func secretAttr(out pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.ToSecret(out).(pulumi.StringOutput)
}

func unsecretAttr(out pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.Unsecret(out).(pulumi.StringOutput)
}

func optionalStringInput(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return in.ToStringOutput()
}

func optionalSecretInput(in pulumi.StringInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return pulumi.ToSecret(in.ToStringOutput()).(pulumi.StringOutput)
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
		trimmed := strings.TrimRight(strings.TrimSpace(s), "/")
		if trimmed == "" {
			return ""
		}
		return trimmed + "/.well-known/jwks.json"
	}).(pulumi.StringOutput)
}

func isK8sOutputSet(out pulumi.StringOutput) bool {
	return !reflect.ValueOf(out).IsZero()
}

func nonEmptyOutputOr(out pulumi.StringOutput, fallback string) pulumi.StringOutput {
	if !isK8sOutputSet(out) {
		return pulumi.String(fallback).ToStringOutput()
	}
	return out.ApplyT(func(v string) string {
		if strings.TrimSpace(v) == "" {
			return fallback
		}
		return v
	}).(pulumi.StringOutput)
}
