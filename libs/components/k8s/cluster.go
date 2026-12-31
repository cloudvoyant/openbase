// Package k8s provides vendor-neutral OpenBase Pulumi components for Kubernetes clusters, services, and isolated agent sandbox pools.
package k8s

import (
	"errors"
	"fmt"
	"strconv"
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
	"github.com/cloudvoyant/openbase/libs/components/k8s/internal/crds"
	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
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

var (
	// ErrClusterRequired reports a missing Cluster reference on ServiceArgs or SandboxPoolArgs.
	ErrClusterRequired = errors.New("k8s: cluster is required")
	// ErrProjectNotAllowed reports deploying a Service or SandboxPool from a project not permitted by ClusterArgs.AllowedProjects.
	ErrProjectNotAllowed = errors.New("k8s: project is not allowed on this cluster")
)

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
	// RedirectURL optionally overrides the fixed OAuth2 callback URL (e.g. "https://auth.based.cloudvoyant.io/oauth2/callback") for IdPs like Google Workspace that disallow wildcard redirect URIs.
	RedirectURL pulumi.StringInput
	// CookieDomain optionally scopes Envoy Gateway's OIDC session cookie to a shared parent domain (e.g. "based.cloudvoyant.io") so one fixed callback host authenticates all subdomains.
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

// GatewayConfig groups optional Gateway API and TLS overrides for a Kubernetes Cluster.
type GatewayConfig struct {
	// ClassName selects the Gateway API GatewayClass for PublicGateway (defaults to "eg").
	ClassName string
	// Namespace sets the namespace hosting OpenBase Gateways and wildcard TLS Secrets (defaults to "openbase-gateway").
	Namespace string
	// InternalClassName optionally selects a dedicated GatewayClass for a separate network-private InternalGateway.
	InternalClassName string
	// InternalBaseDomain optionally overrides the wildcard base domain for InternalGateway (defaults to ClusterArgs.BaseDomain).
	InternalBaseDomain pulumi.StringInput
	// TLSSecretName references a pre-existing TLS Secret in Namespace for Gateway HTTPS listeners.
	TLSSecretName pulumi.StringInput
	// TLSClusterIssuer names a cert-manager ClusterIssuer used to mint a wildcard Certificate when TLSSecretName is empty.
	TLSClusterIssuer string
	// ExtraDomains lists additional apex or wildcard vanity domains (such as "difflab.io" or "*.difflab.io") served by PublicGateway; mints per-domain cert-manager Certificates and SNI HTTPS listeners when TLSClusterIssuer is set.
	ExtraDomains []string
}

// ResourceLimits configures default or per-workload Kubernetes CPU and memory requests and limits.
type ResourceLimits struct {
	// CPURequest sets the container CPU request (defaults to "100m" on Cluster or Cluster policy on workloads).
	CPURequest string
	// MemoryRequest sets the container memory request (defaults to "256Mi" on Cluster or Cluster policy on workloads).
	MemoryRequest string
	// CPULimit sets the container CPU limit (defaults to "1" on Cluster or Cluster policy on workloads).
	CPULimit string
	// MemoryLimit sets the container memory limit (defaults to "1Gi" on Cluster or Cluster policy on workloads).
	MemoryLimit string
}

// ClusterArgs configures an organization-level Kubernetes cluster foundation in infra/platform.
type ClusterArgs struct {
	// Org overrides the organization slug used in canonical account naming and labels.
	Org string
	// Kubeconfig supplies the raw kubeconfig YAML used to connect the Pulumi Kubernetes provider.
	Kubeconfig pulumi.StringInput
	// Context optionally selects a kubeconfig context name.
	Context string
	// BaseDomain sets the wildcard base domain routed through PublicGateway (e.g. "based.cloudvoyant.io").
	BaseDomain pulumi.StringInput
	// InternalAuth configures cluster-default Envoy Gateway authentication for internal and preview-* services.
	InternalAuth *AuthConfig
	// Gateway optionally overrides Gateway API GatewayClass, Namespace, InternalGateway, and TLS settings.
	Gateway *GatewayConfig
	// Resources optionally overrides org-wide LimitRange and default pod CPU/memory requests and limits.
	Resources *ResourceLimits
	// AllowedProjects optionally restricts which OpenBase projects may deploy onto this cluster (empty allows all projects by default).
	AllowedProjects []string
	// InstallAddons optionally applies upstream Apache-2.0 Envoy Gateway, cert-manager, Knative Serving, and agent-sandbox manifests via Pulumi.
	InstallAddons bool
	// ProviderDependsOn optionally delays Kubernetes provider creation until backing cloud infrastructure (such as GKE nodes) is ready.
	ProviderDependsOn []pulumi.Resource
	// PreGatewayHook optionally installs cluster add-ons (such as Helm releases) using the created Provider before GatewayNamespace, Certificates, and Gateways are provisioned.
	PreGatewayHook func(prov *kubernetes.Provider, cluster *Cluster) ([]pulumi.Resource, error)
	// SkipManifestPublish omits publishing this k8s.Cluster into openbaseManifest when wrapped by a higher-level openbase.ManagedCluster component.
	SkipManifestPublish bool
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
	// ExtraCertificates holds optional cert-manager Certificates minted for Gateway.ExtraDomains.
	ExtraCertificates []*apiextensions.CustomResource
	// BypassPassword is the auto-generated random password backing ProtectionBypassSecret when BypassSecret is omitted.
	BypassPassword *random.RandomPassword
	// AddonResources holds optional cluster controller ConfigFile resources when InstallAddons is true.
	AddonResources []pulumi.Resource

	// ClusterID is the stable identifier exported in openbaseManifest for cross-cluster Links resolution.
	ClusterID pulumi.StringOutput
	// BaseDomain is the normalized wildcard base domain for PublicGateway.
	BaseDomain pulumi.StringOutput
	// GatewayNamespace is the Kubernetes namespace hosting cluster Gateways.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the Kubernetes resource name of PublicGateway.
	PublicGatewayName pulumi.StringOutput
	// ProtectionBypassHeader is the header name accepted by Envoy Gateway apiKeyAuth.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret token accepted in ProtectionBypassHeader.
	ProtectionBypassSecret pulumi.StringOutput

	data            k8sClusterData
	hasInternalAuth bool
	hasOIDCAuth     bool
	hasJWTAuth      bool
}

// ClusterRef provides typed cross-stack access to a k8s.Cluster exported in infra/platform.
type ClusterRef struct {
	// ClusterID is the stable cluster identifier read from openbaseManifest.
	ClusterID pulumi.StringOutput
	// BaseDomain is the wildcard base domain read from openbaseManifest.
	BaseDomain pulumi.StringOutput
	// GatewayNamespace is the Gateway namespace read from openbaseManifest.
	GatewayNamespace pulumi.StringOutput
	// PublicGatewayName is the PublicGateway resource name read from openbaseManifest.
	PublicGatewayName pulumi.StringOutput
	// ProtectionBypassHeader is the protection bypass header name read from openbaseManifest.
	ProtectionBypassHeader pulumi.StringOutput
	// ProtectionBypassSecret is the secret protection bypass token read from openbaseManifest.
	ProtectionBypassSecret pulumi.StringOutput

	data k8sClusterData
}

// NewCluster provisions an organization-level Kubernetes Cluster component satisfying core.AccountResource.
func NewCluster(ctx *pulumi.Context, name string, args *ClusterArgs, opts ...pulumi.ResourceOption) (*Cluster, error) {
	spec, name := normalizeClusterInput(name, args)
	res := &Cluster{}
	info, err := core.InitAccount(ctx, "openbase:k8s:Cluster", "k8s-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  core.OrgScope(spec.Org, ctx.Organization()),
	}, opts...)
	if err != nil {
		return nil, err
	}

	cfg := normalizeClusterConfig(info, spec)
	empty := pulumi.String("").ToStringOutput()
	res.ClusterID = pulumi.String(info.CanonicalName).ToStringOutput()
	res.BaseDomain = cfg.baseDomain
	res.GatewayNamespace = pulumi.String(cfg.gwNS).ToStringOutput()
	res.PublicGatewayName = pulumi.String(cfg.pubGWName).ToStringOutput()
	res.ProtectionBypassHeader = pulumi.String(DefaultBypassHeaderName).ToStringOutput()
	res.ProtectionBypassSecret = empty
	res.data = k8sClusterData{
		kubeconfig:           pulumix.OptionalSecretString(spec.Kubeconfig),
		contextName:          pulumi.String(spec.Context).ToStringOutput(),
		gatewayClassName:     pulumi.String(cfg.gwClass).ToStringOutput(),
		internalGatewayName:  res.PublicGatewayName,
		internalBaseDomain:   cfg.internalDomain,
		tlsSecretName:        cfg.tlsSecret,
		defaultCPURequest:    pulumi.String(goutils.OrDefault(cfg.limits.CPURequest, DefaultCPURequest)).ToStringOutput(),
		defaultMemoryRequest: pulumi.String(goutils.OrDefault(cfg.limits.MemoryRequest, DefaultMemoryRequest)).ToStringOutput(),
		defaultCPULimit:      pulumi.String(goutils.OrDefault(cfg.limits.CPULimit, DefaultCPULimit)).ToStringOutput(),
		defaultMemoryLimit:   pulumi.String(goutils.OrDefault(cfg.limits.MemoryLimit, DefaultMemoryLimit)).ToStringOutput(),
		oidcIssuerURL:        empty, oidcClientID: empty, oidcClientSecret: empty, oidcRedirectURL: empty, oidcCookieDomain: empty,
		jwtIssuerURL: empty, jwtJWKSURI: empty, jwtAudiences: empty, publicPaths: empty,
		allowedProjectsKnown: true,
		allowedProjects:      append([]string(nil), spec.AllowedProjects...),
		allowedProjectsOut:   pulumi.String(strings.Join(spec.AllowedProjects, ",")).ToStringOutput(),
	}

	// 1. Optional InternalAuth bypass secret (auto-generated RandomPassword when Secret is omitted).
	if err := initClusterAuth(ctx, name, spec.InternalAuth, res); err != nil {
		return nil, err
	}

	// 2. Pulumi Kubernetes Provider targeting this cluster.
	prov, err := createClusterProvider(ctx, name, spec, res)
	if err != nil {
		return nil, err
	}
	res.Provider = prov

	// 3. Optional pinned Apache-2.0 cluster controllers (Envoy Gateway, cert-manager, Knative, agent-sandbox) or caller PreGatewayHook.
	if err := runClusterAddonsAndHook(ctx, name, spec, cfg, prov, res); err != nil {
		return nil, err
	}

	// 4. Gateway Namespace hosting PublicGateway, optional InternalGateway, and TLS Secrets.
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")
	gwNamespace, err := corev1.NewNamespace(ctx, name+"-gw-ns", &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(cfg.gwNS), Labels: labels},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(res.AddonResources))
	if err != nil {
		return nil, err
	}
	res.GatewayNamespaceResource = gwNamespace

	// 5. Optional cert-manager wildcard Certificate and vanity ExtraDomains Certificates.
	if cfg.mintWildcardCert {
		cert, err := crds.NewCertificate(ctx, name+"-wildcard-cert", crds.CertificateArgs{
			Name: cfg.tlsSecret, Namespace: cfg.gwNS, Labels: labels,
			SecretName: cfg.tlsSecret, ClusterIssuer: cfg.gw.TLSClusterIssuer,
			DNSNames: pulumi.StringArray{pulumi.Sprintf("*.%s", cfg.baseDomain)},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{gwNamespace}))
		if err != nil {
			return nil, err
		}
		res.WildcardCertificate = cert
	}

	if err := createExtraDomainCerts(ctx, name, cfg.gwNS, cfg.gw.TLSClusterIssuer, cfg.extraDomains, labels, prov, gwNamespace, res); err != nil {
		return nil, err
	}

	// 6. PublicGateway (Gateway API v1) handling external HTTP/HTTPS routes and vanity SNI listeners.
	pubGW, err := crds.NewGateway(ctx, name+"-public-gw", crds.GatewayArgs{
		Name: cfg.pubGWName, Namespace: cfg.gwNS, Labels: labels,
		GatewayClassName: cfg.gwClass, BaseDomain: cfg.baseDomain, TLSSecretName: cfg.tlsSecret,
		ExtraListeners: cfg.extraDomains,
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{gwNamespace}))
	if err != nil {
		return nil, err
	}
	res.PublicGateway = pubGW

	// 7. Optional separate InternalGateway when InternalClassName is set.
	if cfg.gw.InternalClassName != "" {
		intGW, err := crds.NewGateway(ctx, name+"-internal-gw", crds.GatewayArgs{
			Name: cfg.intGWName, Namespace: cfg.gwNS, Labels: labels,
			GatewayClassName: cfg.gw.InternalClassName, BaseDomain: cfg.internalDomain, TLSSecretName: cfg.tlsSecret,
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{gwNamespace}))
		if err != nil {
			return nil, err
		}
		res.InternalGateway = intGW
		res.data.internalGatewayName = pulumi.String(cfg.intGWName).ToStringOutput()
	}

	// 8. Publish cross-stack manifest attributes and register Pulumi outputs.
	publishClusterLinkIfEnabled(ctx, info, spec, res)
	if err := ctx.RegisterResourceOutputs(res, pulumi.Map{
		"clusterId":              res.ClusterID,
		"gatewayNamespace":       res.GatewayNamespace,
		"publicGatewayName":      res.PublicGatewayName,
		"baseDomain":             res.BaseDomain,
		"protectionBypassHeader": res.ProtectionBypassHeader,
		"protectionBypassSecret": res.ProtectionBypassSecret,
	}); err != nil {
		return nil, err
	}
	return res, nil
}

// LookupCluster resolves a k8s.Cluster (or openbase.ManagedCluster) by optional alias name from an infra/platform ScopeRef.
// When multiple clusters exist in openbaseManifest and no alias is supplied, resolving outputs fails with core.ErrAmbiguousResource.
func LookupCluster(plat *core.ScopeRef, name ...string) *ClusterRef {
	if plat == nil {
		return nil
	}
	providerKey := "k8s"
	if len(name) > 0 {
		providerKey = goutils.OrDefault(name[0], "k8s")
	}
	return buildClusterRef(providerKey, func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Unsecret(plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, name, key, fallback...))
	}, func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Secret(plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, name, key, fallback...))
	})
}

// LookupClusterByName resolves a k8s.Cluster (or openbase.ManagedCluster) using a dynamic cluster alias Output (for example openbase.Project.DefaultCluster).
func LookupClusterByName(plat *core.ScopeRef, dynamicName pulumi.StringOutput) *ClusterRef {
	if plat == nil {
		return nil
	}
	return buildClusterRef("openbase-dynamic", func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Unsecret(plat.ManifestKindsAttrByName([]string{"openbase-cluster", "k8s-cluster"}, dynamicName, key, fallback...))
	}, func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Secret(plat.ManifestKindsAttrByName([]string{"openbase-cluster", "k8s-cluster"}, dynamicName, key, fallback...))
	})
}

// ManifestAttributes returns all cross-stack manifest attributes describing this k8s.Cluster (used by openbase.NewManagedCluster).
func (c *Cluster) ManifestAttributes() map[string]pulumi.StringOutput {
	if c == nil {
		return nil
	}
	return buildClusterLink(c.OpenBaseAccount(), c).Attributes
}

func buildClusterRef(
	providerKey string,
	attr func(key string, fallback ...string) pulumi.StringOutput,
	secAttr func(key string, fallback ...string) pulumi.StringOutput,
) *ClusterRef {
	clusterID := attr("clusterId")
	baseDomain := attr("baseDomain", "k8sBaseDomain")
	gwNS := attr("gatewayNamespace")
	pubGW := attr("publicGatewayName")
	bypassHdr := attr("protectionBypassHeader")
	bypassSec := secAttr("protectionBypassSecret")
	return &ClusterRef{
		ClusterID:              clusterID,
		BaseDomain:             baseDomain,
		GatewayNamespace:       gwNS,
		PublicGatewayName:      pubGW,
		ProtectionBypassHeader: bypassHdr,
		ProtectionBypassSecret: bypassSec,
		data: k8sClusterData{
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
			jwtIssuerURL:         attr("internalAuthJwtIssuerUrl"),
			jwtJWKSURI:           attr("internalAuthJwtJwksUri"),
			jwtAudiences:         attr("internalAuthJwtAudiences"),
			publicPaths:          attr("internalAuthPublicPaths"),
			hasInternalAuthOut:   pulumix.BoolFromString(attr("hasInternalAuth"), false),
			allowedProjectsOut:   attr("allowedProjects"),
		},
	}
}

// Private helpers ------------------------------------------------------------

type normalizedClusterConfig struct {
	gw                                    GatewayConfig
	limits                                ResourceLimits
	gwNS, gwClass, pubGWName, intGWName   string
	baseDomain, internalDomain, tlsSecret pulumi.StringOutput
	mintWildcardCert                      bool
	extraDomains                          []crds.ExtraTLSListener
}

func normalizeClusterConfig(info core.AccountInfo, args ClusterArgs) normalizedClusterConfig {
	var gw GatewayConfig
	if args.Gateway != nil {
		gw = *args.Gateway
	}
	var limits ResourceLimits
	if args.Resources != nil {
		limits = *args.Resources
	}
	baseDomain := normalizedDomainOutput(args.BaseDomain)
	internalDomain := baseDomain
	if gw.InternalBaseDomain != nil {
		internalDomain = normalizedDomainOutput(gw.InternalBaseDomain)
	}
	tlsSecret := pulumi.String("").ToStringOutput()
	mintWildcard := false
	if gw.TLSSecretName != nil {
		tlsSecret = gw.TLSSecretName.ToStringOutput()
	} else if gw.TLSClusterIssuer != "" && args.BaseDomain != nil {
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
		baseDomain:       baseDomain,
		internalDomain:   internalDomain,
		tlsSecret:        tlsSecret,
		mintWildcardCert: mintWildcard,
		extraDomains:     normalizeExtraDomains(info.Name, gw),
	}
}

func normalizeClusterInput(name string, args *ClusterArgs) (ClusterArgs, string) {
	var spec ClusterArgs
	if args != nil {
		spec = *args
	}
	return spec, goutils.OrDefault(name, "k8s")
}

func initClusterAuth(ctx *pulumi.Context, name string, auth *AuthConfig, res *Cluster) error {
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
	}, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.BypassPassword = pw
	res.ProtectionBypassSecret = pulumix.Secret(pw.Result)
	return nil
}

func createClusterProvider(ctx *pulumi.Context, name string, spec ClusterArgs, parent pulumi.Resource) (*kubernetes.Provider, error) {
	provArgs := &kubernetes.ProviderArgs{Kubeconfig: spec.Kubeconfig}
	if spec.Context != "" {
		provArgs.Context = pulumi.String(spec.Context)
	}
	provOpts := []pulumi.ResourceOption{pulumi.Parent(parent)}
	if len(spec.ProviderDependsOn) > 0 {
		provOpts = append(provOpts, pulumi.DependsOn(spec.ProviderDependsOn))
	}
	return kubernetes.NewProvider(ctx, name+"-provider", provArgs, provOpts...)
}

func runClusterAddonsAndHook(
	ctx *pulumi.Context,
	name string,
	spec ClusterArgs,
	cfg normalizedClusterConfig,
	prov *kubernetes.Provider,
	res *Cluster,
) error {
	if err := installClusterAddons(ctx, name, spec.InstallAddons, cfg.gw.TLSClusterIssuer != "", prov, res); err != nil {
		return err
	}
	if spec.PreGatewayHook == nil {
		return nil
	}
	hookDeps, err := spec.PreGatewayHook(prov, res)
	if err != nil {
		return err
	}
	res.AddonResources = append(res.AddonResources, hookDeps...)
	return nil
}

func publishClusterLinkIfEnabled(ctx *pulumi.Context, info core.AccountInfo, spec ClusterArgs, res *Cluster) {
	if !spec.SkipManifestPublish {
		res.PublishLink(ctx, buildClusterLink(info, res))
	}
}

func installClusterAddons(ctx *pulumi.Context, name string, install, enableCertManager bool, prov *kubernetes.Provider, res *Cluster) error {
	var addonDeps []pulumi.Resource
	for _, addon := range clusterAddons(install, enableCertManager) {
		cf, err := yamlv2.NewConfigFile(ctx, fmt.Sprintf("%s-addon-%s", name, addon.suffix), &yamlv2.ConfigFileArgs{
			File: pulumi.String(addon.url),
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(addonDeps))
		if err != nil {
			return err
		}
		res.AddonResources = append(res.AddonResources, cf)
		addonDeps = []pulumi.Resource{cf}
	}
	return nil
}

func createExtraDomainCerts(
	ctx *pulumi.Context,
	name, gwNS, issuer string,
	domains []crds.ExtraTLSListener,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	gwNamespace *corev1.Namespace,
	res *Cluster,
) error {
	for _, ed := range domains {
		if ed.SecretName == "" {
			continue
		}
		cert, err := crds.NewCertificate(ctx, fmt.Sprintf("%s-cert-%s", name, ed.Slug), crds.CertificateArgs{
			Name: pulumi.String(ed.SecretName), Namespace: gwNS, Labels: labels,
			SecretName: pulumi.String(ed.SecretName), ClusterIssuer: issuer,
			DNSNames: pulumi.ToStringArray([]string{ed.Domain}),
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{gwNamespace}))
		if err != nil {
			return err
		}
		res.ExtraCertificates = append(res.ExtraCertificates, cert)
	}
	return nil
}

func populateClusterAuthFields(auth *AuthConfig, res *Cluster) {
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
	}
	if jwt := auth.JWT; jwt != nil {
		res.hasJWTAuth = jwt.IssuerURL != nil
		res.data.jwtIssuerURL = pulumix.OptionalString(jwt.IssuerURL)
		res.data.jwtJWKSURI = resolveJWKSURI(jwt.IssuerURL, jwt.JWKSURI)
		res.data.jwtAudiences = pulumi.String(strings.Join(jwt.Audiences, ",")).ToStringOutput()
	}
}

type addonManifest struct{ suffix, url string }

func clusterAddons(install, enableCertManager bool) []addonManifest {
	if !install {
		return nil
	}
	out := []addonManifest{
		{"envoy-gateway", "https://github.com/envoyproxy/gateway/releases/download/v1.10.1/install.yaml"},
	}
	if enableCertManager {
		out = append(out, addonManifest{"cert-manager", "https://github.com/cert-manager/cert-manager/releases/download/v1.22.0/cert-manager.yaml"})
	}
	return append(out,
		addonManifest{"knative-crds", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-crds.yaml"},
		addonManifest{"knative-core", "https://github.com/knative/serving/releases/download/knative-v1.24.2/serving-core.yaml"},
		addonManifest{"knative-net-gateway", "https://github.com/knative-extensions/net-gateway-api/releases/download/knative-v1.24.1/net-gateway-api.yaml"},
		addonManifest{"agent-sandbox", "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/v1.0.15/sandbox-with-extensions.yaml"},
	)
}

type k8sClusterData struct {
	local                *Cluster
	providerKey          string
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

func resolveContainerResources(explicit *ResourceLimits, data k8sClusterData) resolvedResources {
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

func (c *Cluster) k8sClusterValues() k8sClusterData {
	if c == nil {
		return k8sClusterData{}
	}
	out := c.data
	out.local = c
	out.providerKey = goutils.OrDefault(c.OpenBaseAccount().Name, "k8s")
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

func (r *ClusterRef) k8sClusterValues() k8sClusterData {
	if r == nil {
		return k8sClusterData{}
	}
	return r.data
}

func checkClusterProjectAllowed(project string, data k8sClusterData) error {
	if !data.allowedProjectsKnown || len(data.allowedProjects) == 0 {
		return nil
	}
	for _, allowed := range data.allowedProjects {
		if strings.TrimSpace(allowed) == project {
			return nil
		}
	}
	return fmt.Errorf("%w: project %q is not permitted by ClusterArgs.AllowedProjects", ErrProjectNotAllowed, project)
}

func enforceRemoteClusterProjectAllowed(project string, data k8sClusterData, passThrough pulumi.StringOutput) pulumi.StringOutput {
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
		return "", fmt.Errorf("%w: project %q is not permitted by ClusterArgs.AllowedProjects", ErrProjectNotAllowed, project)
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

func buildClusterLink(info core.AccountInfo, res *Cluster) core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: info.Name,
		Kind: info.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"clusterId":                    res.ClusterID,
			"kubeconfig":                   res.data.kubeconfig,
			"context":                      res.data.contextName,
			"gatewayClassName":             res.data.gatewayClassName,
			"gatewayNamespace":             res.GatewayNamespace,
			"publicGatewayName":            res.PublicGatewayName,
			"internalGatewayName":          res.data.internalGatewayName,
			"baseDomain":                   res.BaseDomain,
			"internalBaseDomain":           res.data.internalBaseDomain,
			"tlsSecretName":                res.data.tlsSecretName,
			"protectionBypassHeader":       res.ProtectionBypassHeader,
			"protectionBypassSecret":       res.ProtectionBypassSecret,
			"defaultCpuRequest":            res.data.defaultCPURequest,
			"defaultMemoryRequest":         res.data.defaultMemoryRequest,
			"defaultCpuLimit":              res.data.defaultCPULimit,
			"defaultMemoryLimit":           res.data.defaultMemoryLimit,
			"hasInternalAuth":              pulumi.String(strconv.FormatBool(res.hasInternalAuth)).ToStringOutput(),
			"internalAuthOidcIssuerUrl":    res.data.oidcIssuerURL,
			"internalAuthOidcClientId":     res.data.oidcClientID,
			"internalAuthOidcClientSecret": res.data.oidcClientSecret,
			"internalAuthOidcRedirectUrl":  res.data.oidcRedirectURL,
			"internalAuthOidcCookieDomain": res.data.oidcCookieDomain,
			"internalAuthJwtIssuerUrl":     res.data.jwtIssuerURL,
			"internalAuthJwtJwksUri":       res.data.jwtJWKSURI,
			"internalAuthJwtAudiences":     res.data.jwtAudiences,
			"internalAuthPublicPaths":      res.data.publicPaths,
			"allowedProjects":              res.data.allowedProjectsOut,
		},
		StackExports: map[string]pulumi.Input{
			"k8sClusterId":           res.ClusterID,
			"k8sBaseDomain":          res.BaseDomain,
			"protectionBypassSecret": res.ProtectionBypassSecret,
		},
	}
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
