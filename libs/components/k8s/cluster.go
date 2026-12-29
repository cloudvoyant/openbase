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
	// BaseDomain sets the wildcard base domain routed through PublicGateway (e.g. "gcp.cloudvoyant.io").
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
	clusterID := unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "clusterId"))
	baseDomain := unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "baseDomain", "k8sBaseDomain"))
	gwNS := unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "gatewayNamespace"))
	pubGW := unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "publicGatewayName"))
	bypassHdr := unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "protectionBypassHeader"))
	bypassSec := secretAttr(plat.ManifestAttr("k8s-cluster", name, "protectionBypassSecret"))
	return &ClusterRef{
		ClusterID:              clusterID,
		BaseDomain:             baseDomain,
		GatewayNamespace:       gwNS,
		PublicGatewayName:      pubGW,
		ProtectionBypassHeader: bypassHdr,
		ProtectionBypassSecret: bypassSec,
		data: k8sClusterData{
			providerKey:          defaultK8sStr(aliasName, "k8s"),
			clusterID:            clusterID,
			kubeconfig:           secretAttr(plat.ManifestAttr("k8s-cluster", name, "kubeconfig")),
			contextName:          unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "context")),
			gatewayNamespace:     gwNS,
			publicGatewayName:    pubGW,
			internalGatewayName:  unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalGatewayName")),
			baseDomain:           baseDomain,
			internalBaseDomain:   unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalBaseDomain")),
			tlsSecretName:        unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "tlsSecretName")),
			bypassHeader:         bypassHdr,
			bypassSecret:         bypassSec,
			defaultCPURequest:    unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultCpuRequest")),
			defaultMemoryRequest: unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultMemoryRequest")),
			defaultCPULimit:      unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultCpuLimit")),
			defaultMemoryLimit:   unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "defaultMemoryLimit")),
			oidcIssuerURL:        unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcIssuerUrl")),
			oidcClientID:         unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcClientId")),
			oidcClientSecret:     secretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcClientSecret")),
			oidcRedirectURL:      unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcRedirectUrl")),
			oidcCookieDomain:     unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthOidcCookieDomain")),
			jwtIssuerURL:         unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtIssuerUrl")),
			jwtJWKSURI:           unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtJwksUri")),
			jwtAudiences:         unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthJwtAudiences")),
			publicPaths:          unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "internalAuthPublicPaths")),
			hasInternalAuthKnown: false,
			hasInternalAuthOut:   boolAttr(unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "hasInternalAuth")), false),
			allowedProjectsKnown: false,
			allowedProjectsOut:   unsecretAttr(plat.ManifestAttr("k8s-cluster", name, "allowedProjects")),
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

func (c *Cluster) k8sClusterValues() k8sClusterData {
	if c == nil {
		return k8sClusterData{}
	}
	out := c.data
	out.local = c
	out.providerKey = defaultK8sStr(c.OpenBaseAccount().Name, "k8s")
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
	if data.allowedProjectsKnown || !isK8sOutputSet(data.allowedProjectsOut) {
		return passThrough
	}
	return pulumi.All(data.allowedProjectsOut, passThrough).ApplyT(func(vs []any) (string, error) {
		csv, _ := vs[0].(string)
		val, _ := vs[1].(string)
		allowed := splitCSV(csv)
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

func gatewayOrEmpty(spec ClusterArgs) GatewayConfig {
	if spec.Gateway == nil {
		return GatewayConfig{}
	}
	return *spec.Gateway
}

func resourcesOrEmpty(res *ResourceLimits) ResourceLimits {
	if res == nil {
		return ResourceLimits{}
	}
	return *res
}

func initClusterFields(info core.AccountInfo, spec ClusterArgs, res *Cluster) {
	gw := gatewayOrEmpty(spec)
	limits := resourcesOrEmpty(spec.Resources)
	gwClass := defaultK8sStr(gw.ClassName, DefaultGatewayClassName)
	gwNS := defaultK8sStr(gw.Namespace, DefaultGatewayNamespace)
	baseDomain := normalizedDomainOutput(spec.BaseDomain)
	internalDomain := baseDomain
	if gw.InternalBaseDomain != nil {
		internalDomain = normalizedDomainOutput(gw.InternalBaseDomain)
	}

	res.ClusterID = pulumi.String(info.CanonicalName).ToStringOutput()
	res.BaseDomain = baseDomain
	res.GatewayNamespace = pulumi.String(gwNS).ToStringOutput()
	res.data.kubeconfig = optionalSecretInput(spec.Kubeconfig)
	res.data.contextName = pulumi.String(spec.Context).ToStringOutput()
	res.data.gatewayClassName = pulumi.String(gwClass).ToStringOutput()
	res.data.internalBaseDomain = internalDomain
	res.data.tlsSecretName = resolveClusterTLSSecretName(info.Name, spec.BaseDomain, gw)
	res.data.defaultCPURequest = pulumi.String(defaultK8sStr(limits.CPURequest, DefaultCPURequest)).ToStringOutput()
	res.data.defaultMemoryRequest = pulumi.String(defaultK8sStr(limits.MemoryRequest, DefaultMemoryRequest)).ToStringOutput()
	res.data.defaultCPULimit = pulumi.String(defaultK8sStr(limits.CPULimit, DefaultCPULimit)).ToStringOutput()
	res.data.defaultMemoryLimit = pulumi.String(defaultK8sStr(limits.MemoryLimit, DefaultMemoryLimit)).ToStringOutput()
	res.data.allowedProjectsKnown = true
	res.data.allowedProjects = append([]string(nil), spec.AllowedProjects...)
	res.data.allowedProjectsOut = pulumi.String(strings.Join(spec.AllowedProjects, ",")).ToStringOutput()
}

func resolveClusterTLSSecretName(name string, baseDomain pulumi.StringInput, gw GatewayConfig) pulumi.StringOutput {
	if gw.TLSSecretName != nil {
		return gw.TLSSecretName.ToStringOutput()
	}
	if gw.TLSClusterIssuer != "" && baseDomain != nil {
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
	res.data.publicPaths = pulumi.String(strings.Join(auth.PublicPaths, ",")).ToStringOutput()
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
		res.data.oidcIssuerURL = empty
		res.data.oidcClientID = empty
		res.data.oidcClientSecret = empty
		res.data.oidcRedirectURL = empty
		res.data.oidcCookieDomain = empty
		return
	}
	res.data.oidcIssuerURL = optionalStringInput(oidc.IssuerURL)
	res.data.oidcClientID = optionalStringInput(oidc.ClientID)
	res.data.oidcClientSecret = optionalSecretInput(oidc.ClientSecret)
	res.data.oidcRedirectURL = optionalStringInput(oidc.RedirectURL)
	res.data.oidcCookieDomain = optionalStringInput(oidc.CookieDomain)
}

func initClusterJWTAuth(jwt *JWTAuthConfig, res *Cluster) {
	if jwt == nil {
		empty := pulumi.String("").ToStringOutput()
		res.data.jwtIssuerURL = empty
		res.data.jwtJWKSURI = empty
		res.data.jwtAudiences = empty
		return
	}
	res.data.jwtIssuerURL = optionalStringInput(jwt.IssuerURL)
	res.data.jwtJWKSURI = resolveJWKSURI(jwt.IssuerURL, jwt.JWKSURI)
	res.data.jwtAudiences = pulumi.String(strings.Join(jwt.Audiences, ",")).ToStringOutput()
}

func setEmptyInternalAuth(res *Cluster) {
	empty := pulumi.String("").ToStringOutput()
	res.ProtectionBypassHeader = pulumi.String(DefaultBypassHeaderName).ToStringOutput()
	res.ProtectionBypassSecret = empty
	res.data.oidcIssuerURL = empty
	res.data.oidcClientID = empty
	res.data.oidcClientSecret = empty
	res.data.oidcRedirectURL = empty
	res.data.oidcCookieDomain = empty
	res.data.jwtIssuerURL = empty
	res.data.jwtJWKSURI = empty
	res.data.jwtAudiences = empty
	res.data.publicPaths = empty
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
	gw := gatewayOrEmpty(spec)
	addons := []struct {
		suffix string
		url    string
		enable bool
	}{
		{suffix: "envoy-gateway", url: envoyGatewayInstallURL, enable: true},
		{suffix: "cert-manager", url: certManagerInstallURL, enable: gw.TLSClusterIssuer != ""},
		{suffix: "knative-crds", url: knativeCRDsURL, enable: true},
		{suffix: "knative-core", url: knativeCoreURL, enable: true},
		{suffix: "knative-net-gateway", url: knativeNetGatewayURL, enable: true},
		{suffix: "agent-sandbox", url: agentSandboxInstallURL, enable: true},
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
	gw := gatewayOrEmpty(spec)
	gwNSName := defaultK8sStr(gw.Namespace, DefaultGatewayNamespace)
	gwClass := defaultK8sStr(gw.ClassName, DefaultGatewayClassName)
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

	if err := createOptionalWildcardCert(ctx, name, gwNSName, labels, spec.BaseDomain, gw, prov, ns, res); err != nil {
		return err
	}

	pubGWName := core.BoundedName(name+"-public", 63)
	pubGW, err := createGatewayCR(ctx, name+"-public-gw", pubGWName, gwNSName, gwClass, labels, res.BaseDomain, res.data.tlsSecretName, prov, ns, res)
	if err != nil {
		return err
	}
	res.PublicGateway = pubGW
	res.PublicGatewayName = pulumi.String(pubGWName).ToStringOutput()

	if gw.InternalClassName == "" {
		res.data.internalGatewayName = res.PublicGatewayName
		return nil
	}
	intGWName := core.BoundedName(name+"-internal", 63)
	intGW, err := createGatewayCR(ctx, name+"-internal-gw", intGWName, gwNSName, gw.InternalClassName, labels, res.data.internalBaseDomain, res.data.tlsSecretName, prov, ns, res)
	if err != nil {
		return err
	}
	res.InternalGateway = intGW
	res.data.internalGatewayName = pulumi.String(intGWName).ToStringOutput()
	return nil
}

func createOptionalWildcardCert(
	ctx *pulumi.Context,
	name, gwNS string,
	labels pulumi.StringMap,
	baseDomain pulumi.StringInput,
	gw GatewayConfig,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	res *Cluster,
) error {
	if gw.TLSClusterIssuer == "" || baseDomain == nil || gw.TLSSecretName != nil {
		return nil
	}
	cert, err := apiextensions.NewCustomResource(ctx, name+"-wildcard-cert", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("cert-manager.io/v1"),
		Kind:       pulumi.String("Certificate"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      res.data.tlsSecretName,
			Namespace: pulumi.String(gwNS),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"secretName": res.data.tlsSecretName,
				"issuerRef": map[string]any{
					"name": gw.TLSClusterIssuer,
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
		"hasInternalAuth":              pulumi.String(boolToStr(res.hasInternalAuth)).ToStringOutput(),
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
