// Package k8s provides vendor-neutral OpenBase Pulumi components for Kubernetes clusters, services, and isolated agent sandbox pools.
package k8s

import (
	"errors"
	"fmt"
	"reflect"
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
	"github.com/cloudvoyant/openbase/libs/goutils"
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
	if args == nil {
		args = &ClusterArgs{}
	}
	name = goutils.DefaultString(name, "k8s")
	res := &Cluster{}
	info, err := core.InitAccount(ctx, "openbase:k8s:Cluster", "k8s-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  core.OrgScope(args.Org, ctx.Organization()),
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
	providerKey := "k8s"
	if len(name) > 0 {
		providerKey = goutils.DefaultString(name[0], "k8s")
	}
	attr := func(key string, fallback ...string) pulumi.StringOutput {
		return goutils.UnsecretStringOutput(plat.ManifestAttr("k8s-cluster", name, key, fallback...))
	}
	secAttr := func(key string, fallback ...string) pulumi.StringOutput {
		return goutils.SecretStringOutput(plat.ManifestAttr("k8s-cluster", name, key, fallback...))
	}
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
			hasInternalAuthOut:   goutils.BoolStringOutput(attr("hasInternalAuth"), false),
			allowedProjectsOut:   attr("allowedProjects"),
		},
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

// resourceDecl declares one conditional sub-resource inside a component's provisioning table.
type resourceDecl struct {
	when  bool
	build func() error
}

func applyDecls(decls ...resourceDecl) error {
	for _, d := range decls {
		if !d.when {
			continue
		}
		if err := d.build(); err != nil {
			return err
		}
	}
	return nil
}

// k8sBuilder captures shared Pulumi context, parent, provider, namespace, and labels for declarative resource tables.
type k8sBuilder struct {
	ctx       *pulumi.Context
	parent    pulumi.Resource
	provider  *kubernetes.Provider
	namespace string
	labels    pulumi.StringMap
}

func (b k8sBuilder) opts(deps ...pulumi.Resource) []pulumi.ResourceOption {
	var filtered []pulumi.Resource
	for _, d := range deps {
		if d == nil {
			continue
		}
		if rv := reflect.ValueOf(d); rv.Kind() == reflect.Pointer && rv.IsNil() {
			continue
		}
		filtered = append(filtered, d)
	}
	out := []pulumi.ResourceOption{pulumi.Provider(b.provider)}
	if b.parent != nil {
		out = append(out, pulumi.Parent(b.parent))
	}
	if len(filtered) > 0 {
		out = append(out, pulumi.DependsOn(filtered))
	}
	return out
}

type crdSpec struct {
	logicalName string
	apiVersion  string
	kind        string
	name        pulumi.StringInput
	labels      pulumi.StringMap
	annotations pulumi.StringMap
	spec        any
	deps        []pulumi.Resource
	into        **apiextensions.CustomResource
}

func (b k8sBuilder) crd(c crdSpec) error {
	labels := c.labels
	if labels == nil {
		labels = b.labels
	}
	cr, err := apiextensions.NewCustomResource(b.ctx, c.logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion:  pulumi.String(c.apiVersion),
		Kind:        pulumi.String(c.kind),
		Metadata:    &metav1.ObjectMetaArgs{Name: c.name, Namespace: pulumi.String(b.namespace), Labels: labels, Annotations: c.annotations},
		OtherFields: kubernetes.UntypedArgs{"spec": c.spec},
	}, b.opts(c.deps...)...)
	if err != nil {
		return err
	}
	if c.into != nil {
		*c.into = cr
	}
	return nil
}

func (b k8sBuilder) namespaceObj(logicalName string, protect bool, into **corev1.Namespace, deps ...pulumi.Resource) error {
	opts := b.opts(deps...)
	if protect {
		opts = append(opts, pulumi.Protect(true))
	}
	ns, err := corev1.NewNamespace(b.ctx, logicalName, &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(b.namespace), Labels: b.labels},
	}, opts...)
	if err != nil {
		return err
	}
	if into != nil {
		*into = ns
	}
	return nil
}

func (b k8sBuilder) limitRange(logicalName, lrName string, r resolvedResources, into **corev1.LimitRange, deps ...pulumi.Resource) error {
	lr, err := corev1.NewLimitRange(b.ctx, logicalName, &corev1.LimitRangeArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(lrName), Namespace: pulumi.String(b.namespace), Labels: b.labels},
		Spec: &corev1.LimitRangeSpecArgs{
			Limits: corev1.LimitRangeItemArray{
				&corev1.LimitRangeItemArgs{
					Type:           pulumi.String("Container"),
					DefaultRequest: pulumi.StringMap{"cpu": r.cpuReq, "memory": r.memReq},
					Default:        pulumi.StringMap{"cpu": r.cpuLim, "memory": r.memLim},
				},
			},
		},
	}, b.opts(deps...)...)
	if err != nil {
		return err
	}
	if into != nil {
		*into = lr
	}
	return nil
}

func (b k8sBuilder) secret(logicalName, secName string, data pulumi.StringMap, into **corev1.Secret, deps ...pulumi.Resource) error {
	sec, err := corev1.NewSecret(b.ctx, logicalName, &corev1.SecretArgs{
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(secName), Namespace: pulumi.String(b.namespace), Labels: b.labels},
		Type:       pulumi.String("Opaque"),
		StringData: data,
	}, b.opts(deps...)...)
	if err != nil {
		return err
	}
	if into != nil {
		*into = sec
	}
	return nil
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
		return goutils.NonEmptyStringOutput(clusterOut, fallback)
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
	out.providerKey = goutils.DefaultString(c.OpenBaseAccount().Name, "k8s")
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
	if data.allowedProjectsKnown || !goutils.IsStringOutputSet(data.allowedProjectsOut) {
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
	if goutils.IsStringOutputSet(data.kubeconfig) {
		provArgs.Kubeconfig = data.kubeconfig
	}
	if goutils.IsStringOutputSet(data.contextName) {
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

	state := &stackNamespaceState{Name: nsName, ServiceAccountName: "openbase-workload"}
	b := k8sBuilder{ctx: ctx, provider: provider, namespace: nsName, labels: canonicalK8sLabels(meta, extraLabels)}
	var role *rbacv1.Role
	err := applyDecls(
		// 1. Stack-root Namespace (<project>-<env>, protected on persistent tiers).
		resourceDecl{when: true, build: func() error {
			return b.namespaceObj("k8s-ns-"+nsName, meta.Environment.IsProtected(), &state.Namespace)
		}},
		// 2. Stack-root LimitRange enforcing cluster default CPU/memory requests and limits.
		resourceDecl{when: true, build: func() error {
			return b.limitRange("k8s-lr-"+nsName, "openbase-defaults", resolveContainerResources(nil, data), &state.LimitRange, state.Namespace)
		}},
		// 3. Baseline non-privileged ServiceAccount (automountServiceAccountToken disabled).
		resourceDecl{when: true, build: func() error {
			sa, err := corev1.NewServiceAccount(ctx, "k8s-sa-"+nsName, &corev1.ServiceAccountArgs{
				Metadata:                     &metav1.ObjectMetaArgs{Name: pulumi.String(state.ServiceAccountName), Namespace: pulumi.String(nsName), Labels: b.labels},
				AutomountServiceAccountToken: pulumi.Bool(false),
			}, b.opts(state.Namespace)...)
			state.ServiceAccount = sa
			return err
		}},
		// 4. Baseline Role granting read-only ConfigMap access inside this namespace.
		resourceDecl{when: true, build: func() error {
			var err error
			role, err = rbacv1.NewRole(ctx, "k8s-role-"+nsName, &rbacv1.RoleArgs{
				Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-workload-role"), Namespace: pulumi.String(nsName), Labels: b.labels},
				Rules: rbacv1.PolicyRuleArray{
					&rbacv1.PolicyRuleArgs{
						ApiGroups: pulumi.ToStringArray([]string{""}),
						Resources: pulumi.ToStringArray([]string{"configmaps"}),
						Verbs:     pulumi.ToStringArray([]string{"get", "list", "watch"}),
					},
				},
			}, b.opts(state.Namespace)...)
			return err
		}},
		// 5. RoleBinding attaching baseline Role to baseline ServiceAccount.
		resourceDecl{when: true, build: func() error {
			_, err := rbacv1.NewRoleBinding(ctx, "k8s-rb-"+nsName, &rbacv1.RoleBindingArgs{
				Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("openbase-workload-binding"), Namespace: pulumi.String(nsName), Labels: b.labels},
				RoleRef:  &rbacv1.RoleRefArgs{ApiGroup: pulumi.String("rbac.authorization.k8s.io"), Kind: pulumi.String("Role"), Name: role.Metadata.Name().Elem()},
				Subjects: rbacv1.SubjectArray{
					&rbacv1.SubjectArgs{Kind: pulumi.String("ServiceAccount"), Name: state.ServiceAccount.Metadata.Name().Elem(), Namespace: pulumi.String(nsName)},
				},
			}, b.opts(state.ServiceAccount, role)...)
			return err
		}},
	)
	if err != nil {
		return nil, err
	}
	memoMu.Lock()
	memoNamespaces[ctx][memoKey] = state
	memoMu.Unlock()
	return state, nil
}

func provisionCluster(ctx *pulumi.Context, name string, info core.AccountInfo, spec ClusterArgs, res *Cluster) error {
	var gw GatewayConfig
	if spec.Gateway != nil {
		gw = *spec.Gateway
	}
	var limits ResourceLimits
	if spec.Resources != nil {
		limits = *spec.Resources
	}
	initClusterFields(info, spec, gw, limits, res)
	if err := initClusterAuth(ctx, name, spec.InternalAuth, res); err != nil {
		return err
	}

	gwNS := goutils.DefaultString(gw.Namespace, DefaultGatewayNamespace)
	gwClass := goutils.DefaultString(gw.ClassName, DefaultGatewayClassName)
	pubGWName := core.BoundedName(name+"-public", 63)
	intGWName := core.BoundedName(name+"-internal", 63)
	res.PublicGatewayName = pulumi.String(pubGWName).ToStringOutput()
	res.data.internalGatewayName = res.PublicGatewayName
	if gw.InternalClassName != "" {
		res.data.internalGatewayName = pulumi.String(intGWName).ToStringOutput()
	}
	labels := core.GCPAccountLabels(info, spec.ExtraLabels)
	labels["app.kubernetes.io/managed-by"] = pulumi.String("openbase")

	b := k8sBuilder{ctx: ctx, parent: res, namespace: gwNS, labels: labels}
	extraDomains := normalizeExtraDomains(info.Name, gw)
	return applyDecls(
		// 1. Pulumi Kubernetes Provider targeting this cluster's kubeconfig/context.
		resourceDecl{when: true, build: func() error {
			provArgs := &kubernetes.ProviderArgs{Kubeconfig: spec.Kubeconfig}
			if spec.Context != "" {
				provArgs.Context = pulumi.String(spec.Context)
			}
			prov, err := kubernetes.NewProvider(ctx, name+"-provider", provArgs, pulumi.Parent(res))
			res.Provider, b.provider = prov, prov
			return err
		}},
		// 2. Optional pinned Apache-2.0 cluster controllers (Envoy Gateway, cert-manager, Knative, agent-sandbox).
		resourceDecl{when: spec.InstallAddons, build: func() error {
			return installClusterAddons(ctx, name, gw, b.provider, res)
		}},
		// 3. Gateway Namespace hosting PublicGateway, optional InternalGateway, and wildcard TLS Secrets.
		resourceDecl{when: true, build: func() error {
			return b.namespaceObj(name+"-gw-ns", false, &res.GatewayNamespaceResource, res.AddonResources...)
		}},
		// 4. Optional cert-manager wildcard Certificate when TLSClusterIssuer is set.
		resourceDecl{when: gw.TLSClusterIssuer != "" && spec.BaseDomain != nil && gw.TLSSecretName == nil, build: func() error {
			return b.crd(crdSpec{
				logicalName: name + "-wildcard-cert",
				apiVersion:  "cert-manager.io/v1",
				kind:        "Certificate",
				name:        res.data.tlsSecretName,
				spec: map[string]any{
					"secretName": res.data.tlsSecretName,
					"issuerRef":  map[string]any{"name": gw.TLSClusterIssuer, "kind": "ClusterIssuer"},
					"dnsNames":   pulumi.StringArray{pulumi.Sprintf("*.%s", res.BaseDomain)},
				},
				deps: []pulumi.Resource{res.GatewayNamespaceResource},
				into: &res.WildcardCertificate,
			})
		}},
		// 5. Optional cert-manager Certificates for vanity domains listed in Gateway.ExtraDomains.
		resourceDecl{when: gw.TLSClusterIssuer != "" && gw.TLSSecretName == nil && len(extraDomains) > 0, build: func() error {
			return createExtraDomainCertificates(b, name, gw.TLSClusterIssuer, extraDomains, res)
		}},
		// 6. PublicGateway (Gateway API v1) handling external HTTP/HTTPS routes and vanity SNI listeners.
		resourceDecl{when: true, build: func() error {
			return b.crd(crdSpec{
				logicalName: name + "-public-gw",
				apiVersion:  "gateway.networking.k8s.io/v1",
				kind:        "Gateway",
				name:        pulumi.String(pubGWName),
				spec:        buildGatewaySpec(gwClass, res.BaseDomain, res.data.tlsSecretName, extraDomains),
				deps:        []pulumi.Resource{res.GatewayNamespaceResource},
				into:        &res.PublicGateway,
			})
		}},
		// 7. Optional separate InternalGateway when InternalClassName is set.
		resourceDecl{when: gw.InternalClassName != "", build: func() error {
			return b.crd(crdSpec{
				logicalName: name + "-internal-gw",
				apiVersion:  "gateway.networking.k8s.io/v1",
				kind:        "Gateway",
				name:        pulumi.String(intGWName),
				spec:        buildGatewaySpec(gw.InternalClassName, res.data.internalBaseDomain, res.data.tlsSecretName, nil),
				deps:        []pulumi.Resource{res.GatewayNamespaceResource},
				into:        &res.InternalGateway,
			})
		}},
	)
}

func initClusterFields(info core.AccountInfo, spec ClusterArgs, gw GatewayConfig, limits ResourceLimits, res *Cluster) {
	baseDomain := normalizedDomainOutput(spec.BaseDomain)
	internalDomain := baseDomain
	if gw.InternalBaseDomain != nil {
		internalDomain = normalizedDomainOutput(gw.InternalBaseDomain)
	}
	tlsSecret := pulumi.String("").ToStringOutput()
	if gw.TLSSecretName != nil {
		tlsSecret = gw.TLSSecretName.ToStringOutput()
	} else if gw.TLSClusterIssuer != "" && spec.BaseDomain != nil {
		tlsSecret = pulumi.String(core.BoundedName(info.Name+"-wildcard-tls", 63)).ToStringOutput()
	}

	res.ClusterID = pulumi.String(info.CanonicalName).ToStringOutput()
	res.BaseDomain = baseDomain
	res.GatewayNamespace = pulumi.String(goutils.DefaultString(gw.Namespace, DefaultGatewayNamespace)).ToStringOutput()
	res.data.kubeconfig = goutils.OptionalSecretStringOutput(spec.Kubeconfig)
	res.data.contextName = pulumi.String(spec.Context).ToStringOutput()
	res.data.gatewayClassName = pulumi.String(goutils.DefaultString(gw.ClassName, DefaultGatewayClassName)).ToStringOutput()
	res.data.internalBaseDomain = internalDomain
	res.data.tlsSecretName = tlsSecret
	res.data.defaultCPURequest = pulumi.String(goutils.DefaultString(limits.CPURequest, DefaultCPURequest)).ToStringOutput()
	res.data.defaultMemoryRequest = pulumi.String(goutils.DefaultString(limits.MemoryRequest, DefaultMemoryRequest)).ToStringOutput()
	res.data.defaultCPULimit = pulumi.String(goutils.DefaultString(limits.CPULimit, DefaultCPULimit)).ToStringOutput()
	res.data.defaultMemoryLimit = pulumi.String(goutils.DefaultString(limits.MemoryLimit, DefaultMemoryLimit)).ToStringOutput()
	res.data.allowedProjectsKnown = true
	res.data.allowedProjects = append([]string(nil), spec.AllowedProjects...)
	res.data.allowedProjectsOut = pulumi.String(strings.Join(spec.AllowedProjects, ",")).ToStringOutput()
}

func initClusterAuth(ctx *pulumi.Context, name string, auth *AuthConfig, res *Cluster) error {
	empty := pulumi.String("").ToStringOutput()
	res.ProtectionBypassHeader = pulumi.String(DefaultBypassHeaderName).ToStringOutput()
	res.ProtectionBypassSecret = empty
	res.data.oidcIssuerURL, res.data.oidcClientID, res.data.oidcClientSecret = empty, empty, empty
	res.data.oidcRedirectURL, res.data.oidcCookieDomain = empty, empty
	res.data.jwtIssuerURL, res.data.jwtJWKSURI, res.data.jwtAudiences, res.data.publicPaths = empty, empty, empty, empty
	if auth == nil {
		return nil
	}
	res.hasInternalAuth = true
	res.data.publicPaths = pulumi.String(strings.Join(auth.PublicPaths, ",")).ToStringOutput()
	if err := initClusterBypass(ctx, name, auth.Bypass, res); err != nil {
		return err
	}
	if auth.OIDC != nil {
		res.hasOIDCAuth = auth.OIDC.IssuerURL != nil
		res.data.oidcIssuerURL = goutils.OptionalStringOutput(auth.OIDC.IssuerURL)
		res.data.oidcClientID = goutils.OptionalStringOutput(auth.OIDC.ClientID)
		res.data.oidcClientSecret = goutils.OptionalSecretStringOutput(auth.OIDC.ClientSecret)
		res.data.oidcRedirectURL = goutils.OptionalStringOutput(auth.OIDC.RedirectURL)
		res.data.oidcCookieDomain = goutils.OptionalStringOutput(auth.OIDC.CookieDomain)
	}
	if auth.JWT != nil {
		res.hasJWTAuth = auth.JWT.IssuerURL != nil
		res.data.jwtIssuerURL = goutils.OptionalStringOutput(auth.JWT.IssuerURL)
		res.data.jwtJWKSURI = resolveJWKSURI(auth.JWT.IssuerURL, auth.JWT.JWKSURI)
		res.data.jwtAudiences = pulumi.String(strings.Join(auth.JWT.Audiences, ",")).ToStringOutput()
	}
	return nil
}

func initClusterBypass(ctx *pulumi.Context, name string, bypass *BypassAuthConfig, res *Cluster) error {
	if bypass != nil && bypass.HeaderName != "" {
		res.ProtectionBypassHeader = pulumi.String(bypass.HeaderName).ToStringOutput()
	}
	if bypass != nil && bypass.Secret != nil {
		res.ProtectionBypassSecret = goutils.SecretStringOutput(bypass.Secret.ToStringOutput())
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
	res.ProtectionBypassSecret = goutils.SecretStringOutput(pw.Result)
	return nil
}

func installClusterAddons(ctx *pulumi.Context, name string, gw GatewayConfig, prov *kubernetes.Provider, res *Cluster) error {
	addons := []struct {
		suffix, url string
		enable      bool
	}{
		{"envoy-gateway", envoyGatewayInstallURL, true},
		{"cert-manager", certManagerInstallURL, gw.TLSClusterIssuer != ""},
		{"knative-crds", knativeCRDsURL, true},
		{"knative-core", knativeCoreURL, true},
		{"knative-net-gateway", knativeNetGatewayURL, true},
		{"agent-sandbox", agentSandboxInstallURL, true},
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

type extraGatewayDomain struct {
	domain     string
	slug       string
	secretName string
}

func normalizeExtraDomains(clusterName string, gw GatewayConfig) []extraGatewayDomain {
	seen := map[string]bool{}
	var out []extraGatewayDomain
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
		out = append(out, extraGatewayDomain{domain: d, slug: slug, secretName: secName})
	}
	return out
}

func createExtraDomainCertificates(b k8sBuilder, name, issuer string, domains []extraGatewayDomain, res *Cluster) error {
	for _, d := range domains {
		var cert *apiextensions.CustomResource
		err := b.crd(crdSpec{
			logicalName: fmt.Sprintf("%s-cert-%s", name, d.slug),
			apiVersion:  "cert-manager.io/v1",
			kind:        "Certificate",
			name:        pulumi.String(d.secretName),
			spec: map[string]any{
				"secretName": d.secretName,
				"issuerRef":  map[string]any{"name": issuer, "kind": "ClusterIssuer"},
				"dnsNames":   []string{d.domain},
			},
			deps: []pulumi.Resource{res.GatewayNamespaceResource},
			into: &cert,
		})
		if err != nil {
			return err
		}
		res.ExtraCertificates = append(res.ExtraCertificates, cert)
	}
	return nil
}

func buildGatewaySpec(gwClass string, baseDomain, tlsSecretName pulumi.StringOutput, extraDomains []extraGatewayDomain) map[string]any {
	listeners := pulumi.All(baseDomain, tlsSecretName).ApplyT(func(vs []any) []map[string]any {
		domain, _ := vs[0].(string)
		tlsSecret, _ := vs[1].(string)
		allowed := map[string]any{"namespaces": map[string]any{"from": "All"}}
		// Keep port 80 unrestricted by hostname so both *.<BaseDomain> and vanity HTTPRoutes attach cleanly.
		out := []map[string]any{
			{"name": "http", "protocol": "HTTP", "port": 80, "allowedRoutes": allowed},
		}
		if tlsSecret != "" {
			httpsListener := map[string]any{
				"name": "https", "protocol": "HTTPS", "port": 443, "allowedRoutes": allowed,
				"tls": map[string]any{"mode": "Terminate", "certificateRefs": []map[string]any{{"kind": "Secret", "name": tlsSecret}}},
			}
			if domain != "" {
				httpsListener["hostname"] = "*." + domain
			}
			out = append(out, httpsListener)
		}
		for _, ed := range extraDomains {
			sec := ed.secretName
			if sec == "" {
				sec = tlsSecret
			}
			if sec == "" {
				continue
			}
			out = append(out, map[string]any{
				"name": "https-" + ed.slug, "protocol": "HTTPS", "port": 443, "hostname": ed.domain, "allowedRoutes": allowed,
				"tls": map[string]any{"mode": "Terminate", "certificateRefs": []map[string]any{{"kind": "Secret", "name": sec}}},
			})
		}
		return out
	})
	return map[string]any{"gatewayClassName": gwClass, "listeners": listeners}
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

func registerClusterOutputs(ctx *pulumi.Context, res *Cluster) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"clusterId":              res.ClusterID,
		"gatewayNamespace":       res.GatewayNamespace,
		"publicGatewayName":      res.PublicGatewayName,
		"baseDomain":             res.BaseDomain,
		"protectionBypassHeader": res.ProtectionBypassHeader,
		"protectionBypassSecret": res.ProtectionBypassSecret,
	})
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
