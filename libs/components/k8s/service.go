package k8s

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	appsv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apps/v1"
	corev1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/core/v1"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	networkingv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/networking/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.ServiceResource = (*Service)(nil)
	_ core.Resource        = (*ServiceRef)(nil)
)

const (
	// VisibilityPublic exposes the service externally through PublicGateway (auto-protecting preview-* unless disabled).
	VisibilityPublic = core.VisibilityPublic
	// VisibilityAuthenticated exposes the service at a public URL on PublicGateway behind required service-level Auth (fails closed if Auth is omitted).
	VisibilityAuthenticated = core.VisibilityAuthenticated
	// VisibilityInternal exposes the service strictly behind an Envoy Gateway SecurityPolicy (inherits Cluster.InternalAuth; fails closed if unconfigured).
	VisibilityInternal = core.VisibilityInternal
	// VisibilityPrivate keeps the service strictly cluster-local with zero HTTPRoute and ingress NetworkPolicy.
	VisibilityPrivate = core.VisibilityPrivate

	// ProtocolHTTP selects HTTP/1.1 (supporting web apps, REST APIs, SSE, and WebSockets).
	ProtocolHTTP = "http"
	// ProtocolH2C selects HTTP/2 cleartext (supporting gRPC and ConnectRPC).
	ProtocolH2C = "h2c"
)

var (
	// ErrImageRequired reports a missing container image on ServiceArgs or SandboxPoolArgs.
	ErrImageRequired = errors.New("k8s: container image is required")
	// ErrInvalidProtocol reports an unsupported protocol on ServiceArgs (expected "http" or "h2c").
	ErrInvalidProtocol = errors.New("k8s: invalid protocol (expected http or h2c)")
	// ErrAuthRequired reports VisibilityAuthenticated without an explicit ServiceArgs.Auth provider configured.
	ErrAuthRequired = errors.New("k8s: authenticated visibility requires ServiceArgs.Auth")
	// ErrInternalAuthRequired reports VisibilityInternal without Auth or Cluster.InternalAuth configured.
	ErrInternalAuthRequired = errors.New("k8s: internal visibility requires Auth or Cluster.InternalAuth")
	// ErrCrossClusterPrivateLink reports linking a VisibilityPrivate service from a consumer running on a different cluster.
	ErrCrossClusterPrivateLink = errors.New("k8s: cannot link private service across different clusters")
)

// ServiceArgs configures a unified Kubernetes application Service (Knative ksvc by default, or plain Deployment fallback).
type ServiceArgs struct {
	// Cluster supplies the target *k8s.Cluster or *k8s.ClusterRef from k8s.LookupCluster.
	Cluster ClusterInput
	// ProjectName overrides ctx.Project() in canonical naming, namespace naming, and OpenBase labels.
	ProjectName string
	// Repo records the source repository slug in canonical OpenBase labels.
	Repo string
	// Environment overrides ctx.Stack() when resolving the deployment tier (dev, stage, prod, preview-*).
	Environment string
	// Kind overrides the default "k8s-service" kind stored in openbaseManifest.
	Kind string
	// Image sets the OCI container image reference deployed by the service.
	Image pulumi.StringInput
	// Command optionally overrides the container entrypoint.
	Command []string
	// ContainerArgs optionally overrides the container command arguments.
	ContainerArgs []string
	// Port sets the container HTTP/h2c listening port (defaults to 8080).
	Port int
	// Protocol selects "http" (default, HTTP/1.1, SSE, WebSockets) or "h2c" (gRPC/ConnectRPC).
	Protocol string
	// Visibility selects 4-tier exposure: VisibilityPublic (default), VisibilityAuthenticated, VisibilityInternal, or VisibilityPrivate.
	Visibility core.Visibility
	// Auth configures Envoy Gateway SecurityPolicy authentication (required for VisibilityAuthenticated; optionally overrides Cluster.InternalAuth on VisibilityInternal and preview-*).
	Auth *AuthConfig
	// ProtectPreviews controls automatic Envoy Gateway protection on preview-* public services (defaults to true).
	ProtectPreviews *bool
	// Hostname optionally overrides the external Gateway hostname (defaults to core.EnvironmentDomain).
	Hostname pulumi.StringInput
	// MinScale sets the minimum replica floor (defaults to 1 on dev/stage/prod and 0 on preview-*).
	MinScale *int
	// MaxScale caps autoscaling replicas (defaults to 10).
	MaxScale int
	// IdleScaleDownSecs sets the Knative scale-to-zero retention window when MinScale is 0 (defaults to 300s).
	IdleScaleDownSecs int
	// CPURequest sets the explicit pod CPU request for GKE Cost Allocation (defaults to Cluster policy).
	CPURequest string
	// MemoryRequest sets the explicit pod memory request for GKE Cost Allocation (defaults to Cluster policy).
	MemoryRequest string
	// CPULimit sets the explicit pod CPU limit (defaults to Cluster policy).
	CPULimit string
	// MemoryLimit sets the explicit pod memory limit (defaults to Cluster policy).
	MemoryLimit string
	// TimeoutSecs sets the Knative request/streaming timeout in seconds (defaults to 3600).
	TimeoutSecs int
	// TerminationGracePeriodSecs sets the pod termination grace period for graceful drain (defaults to 30 on Deployment).
	TerminationGracePeriodSecs int
	// DisableKnative renders a standard apps/v1 Deployment + ClusterIP v1 Service instead of a Knative ksvc.
	DisableKnative bool
	// HealthPath sets the HTTP liveness probe path (defaults to "/healthz"; pass "-" to disable).
	HealthPath string
	// ReadyPath sets the HTTP readiness probe path (defaults to "/readyz"; pass "-" to disable).
	ReadyPath string
	// ServiceAccount optionally sets a pre-existing Kubernetes ServiceAccount name.
	ServiceAccount pulumi.StringInput
	// GCPServiceAccount optionally binds a GCP service account email via iam.gke.io/gcp-service-account Workload Identity annotation.
	GCPServiceAccount pulumi.StringInput
	// AllowedProjects lists peer OpenBase project names permitted cross-namespace ingress via label-based NetworkPolicy.
	AllowedProjects []string
	// Links lists upstream OpenBase resources (neon.Database, gcp.Bucket, kinde.OidcApp, k8s.SandboxPool, peer k8s.Service/ServiceRef).
	Links []core.Resource
	// Env sets plain runtime environment variables (overrides defaults from Links).
	Env map[string]pulumi.StringInput
	// Secrets sets secret runtime environment variables stored in a Kubernetes Secret (overrides defaults from Links).
	Secrets map[string]pulumi.StringInput
	// ExtraLabels appends additional Kubernetes labels to managed service resources.
	ExtraLabels map[string]string
}

// Service is the provisioned Kubernetes Service handle satisfying core.ServiceResource.
type Service struct {
	pulumi.ResourceState
	core.StatelessMeta

	// Provider is the Pulumi Kubernetes provider escape hatch targeting the owning cluster.
	Provider *kubernetes.Provider
	// Namespace is the auto-provisioned stack-root Kubernetes Namespace name ("<project>-<env>").
	Namespace string
	// NamespaceResource is the memoized stack-root Kubernetes Namespace object.
	NamespaceResource *corev1.Namespace
	// LimitRange is the memoized stack-root LimitRange object enforcing default requests/limits.
	LimitRange *corev1.LimitRange
	// ServiceAccount is the optional dedicated Kubernetes ServiceAccount created for Workload Identity.
	ServiceAccount *corev1.ServiceAccount
	// Secret is the Kubernetes Secret storing merged secret runtime environment variables (nil when empty).
	Secret *corev1.Secret
	// KnativeService is the serving.knative.dev/v1 Service resource (nil when DisableKnative is true).
	KnativeService *apiextensions.CustomResource
	// KnativeBackend is the Envoy Gateway Backend resource routing HTTPRoute traffic to a cluster-local Knative ksvc.
	KnativeBackend *apiextensions.CustomResource
	// DirectService is the companion ClusterIP core/v1 Service created for Knative services with AllowedProjects or VisibilityPrivate so NetworkPolicy enforces true source pod IPs.
	DirectService *corev1.Service
	// Deployment is the apps/v1 Deployment resource (populated only when DisableKnative is true).
	Deployment *appsv1.Deployment
	// K8sService is the core/v1 Service resource (populated only when DisableKnative is true).
	K8sService *corev1.Service
	// HTTPRoute is the Gateway API HTTPRoute attaching this service to PublicGateway or InternalGateway (nil when private).
	HTTPRoute *apiextensions.CustomResource
	// BypassSecret is the Kubernetes Secret backing Envoy Gateway apiKeyAuth when Gateway auth is active.
	BypassSecret *corev1.Secret
	// OIDCSecret is the Kubernetes Secret backing Envoy Gateway oidc when staff OIDC is configured.
	OIDCSecret *corev1.Secret
	// BypassSecurityPolicy is the Envoy Gateway SecurityPolicy enforcing x-openbase-protection-bypass apiKeyAuth.
	BypassSecurityPolicy *apiextensions.CustomResource
	// JWTSecurityPolicy is the Envoy Gateway SecurityPolicy enforcing Bearer JWT validation.
	JWTSecurityPolicy *apiextensions.CustomResource
	// BrowserSecurityPolicy is the Envoy Gateway SecurityPolicy enforcing staff OIDC (or fail-closed apiKeyAuth/JWT) on browser traffic.
	BrowserSecurityPolicy *apiextensions.CustomResource
	// NetworkPolicy is the networking.k8s.io/v1 NetworkPolicy enforcing namespace and AllowedProjects ingress isolation.
	NetworkPolicy *networkingv1.NetworkPolicy

	// URL is the primary service endpoint (ExternalURL when externally exposed, else InternalURL).
	URL pulumi.StringOutput
	// ExternalURL is the external Gateway URL ("https://<host>" or "http://<host>"), or "" for private services.
	ExternalURL pulumi.StringOutput
	// InternalURL is the cluster-local DNS URL ("http://<name>.<namespace>.svc.cluster.local").
	InternalURL pulumi.StringOutput
	// Hostname is the resolved Gateway hostname for public/internal services.
	Hostname pulumi.StringOutput
	// ClusterID is the owning cluster identifier recorded in openbaseManifest for cross-cluster Links routing.
	ClusterID pulumi.StringOutput
	// ResolvedEnv holds merged non-secret runtime environment variables from Links and ServiceArgs.Env.
	ResolvedEnv map[string]pulumi.StringOutput
	// ResolvedSecrets holds merged secret runtime environment variables from Links and ServiceArgs.Secrets.
	ResolvedSecrets map[string]pulumi.StringOutput

	visibility core.Visibility
}

// ServiceURL returns the primary service endpoint URL.
func (s *Service) ServiceURL() pulumi.StringOutput { return s.URL }

// ServiceVisibility returns the normalized 3-tier Visibility mode (public, internal, or private).
func (s *Service) ServiceVisibility() core.Visibility { return s.visibility }

// ServiceRef represents a k8s.Service resolved from another stack via openbase.LookupEnv and k8s.LookupService.
type ServiceRef struct {
	pulumi.ResourceState

	// Name is the logical service name in the referenced environment stack.
	Name string
	// URL is the primary endpoint URL read from the referenced stack's openbaseManifest.
	URL pulumi.StringOutput
	// ExternalURL is the external Gateway URL read from openbaseManifest.
	ExternalURL pulumi.StringOutput
	// InternalURL is the cluster-local DNS URL read from openbaseManifest.
	InternalURL pulumi.StringOutput
	// Visibility is the service visibility string read from openbaseManifest.
	Visibility pulumi.StringOutput
	// ClusterID is the owning cluster identifier read from openbaseManifest.
	ClusterID pulumi.StringOutput
	// Namespace is the Kubernetes namespace read from openbaseManifest.
	Namespace pulumi.StringOutput

	remote *core.RemoteResource
}

// OpenBaseMeta returns synthetic metadata for the looked-up peer Kubernetes service.
func (r *ServiceRef) OpenBaseMeta() core.ResourceMeta {
	if r == nil {
		return core.ResourceMeta{}
	}
	if r.remote != nil {
		return r.remote.OpenBaseMeta()
	}
	return core.ResourceMeta{Name: r.Name, Kind: "k8s-service"}
}

// Link returns a cluster-aware LinkDescriptor that injects InternalURL on matching clusterId, ExternalURL across clusters, and rejects cross-cluster private links.
func (r *ServiceRef) Link() core.LinkDescriptor {
	if r == nil {
		return core.LinkDescriptor{}
	}
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "k8s-service",
		Attributes: map[string]pulumi.StringOutput{
			"url":         r.URL,
			"externalUrl": r.ExternalURL,
			"internalUrl": r.InternalURL,
			"visibility":  r.Visibility,
			"clusterId":   r.ClusterID,
			"namespace":   r.Namespace,
		},
		Bindings: func(g core.LinkGrantContext) (core.LinkBindings, error) {
			return resolveClusterAwareServiceBindings(
				r.Name,
				r.ClusterID,
				r.Visibility,
				r.InternalURL,
				r.ExternalURL,
				r.URL,
				g,
			)
		},
	}
}

// LookupService resolves a k8s.Service exported in another project's environment stack (via openbase.LookupEnv).
func LookupService(envScope *core.ScopeRef, name string) *ServiceRef {
	if envScope == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	remote := envScope.Resource(name, core.WithRemoteKind("k8s-service"))
	return &ServiceRef{
		Name:        name,
		URL:         remote.Attr("url"),
		ExternalURL: remote.Attr("externalUrl"),
		InternalURL: remote.Attr("internalUrl"),
		Visibility:  remote.Attr("visibility"),
		ClusterID:   remote.Attr("clusterId"),
		Namespace:   remote.Attr("namespace"),
		remote:      remote,
	}
}

// NewService provisions a Kubernetes application Service satisfying core.ServiceResource.
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error) {
	if args == nil {
		args = &ServiceArgs{}
	}
	vis, proto, err := validateServiceArgs(*args)
	if err != nil {
		return nil, err
	}
	spec := normalizeServiceArgs(*args, vis, proto)
	clusterData := spec.Cluster.k8sClusterValues()
	res := &Service{visibility: vis, ClusterID: clusterData.clusterID}
	meta, err := core.InitStateless(ctx, "openbase:k8s:Service", "k8s-service", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     spec.ProjectName,
		Repo:        spec.Repo,
		Environment: spec.Environment,
		Kind:        spec.Kind,
		Links:       spec.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionService(ctx, name, meta, spec, clusterData, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildServiceLink(meta, res))
	return res, registerServiceOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

type resolvedGatewayAuth struct {
	active           bool
	isRemoteCluster  bool
	bypassHeader     pulumi.StringOutput
	bypassSecret     pulumi.StringOutput
	oidcIssuerURL    pulumi.StringOutput
	oidcClientID     pulumi.StringOutput
	oidcClientSecret pulumi.StringOutput
	oidcRedirectURL  pulumi.StringOutput
	oidcCookieDomain pulumi.StringOutput
	jwtIssuerURL     pulumi.StringOutput
	jwtJWKSURI       pulumi.StringOutput
	jwtAudiences     pulumi.StringOutput
	publicPaths      pulumi.StringOutput
	hasBypassStatic  bool
	hasOIDCStatic    bool
	hasJWTStatic     bool
}

func validateServiceArgs(spec ServiceArgs) (core.Visibility, string, error) {
	if spec.Cluster == nil {
		return "", "", ErrClusterRequired
	}
	if spec.Image == nil {
		return "", "", ErrImageRequired
	}
	vis, err := core.ParseVisibility(spec.Visibility)
	if err != nil {
		return "", "", err
	}
	proto := strings.ToLower(strings.TrimSpace(spec.Protocol))
	if proto == "" {
		proto = ProtocolHTTP
	}
	if proto != ProtocolHTTP && proto != ProtocolH2C {
		return "", "", fmt.Errorf("%w: %q", ErrInvalidProtocol, spec.Protocol)
	}
	return vis, proto, nil
}

func normalizeServiceArgs(spec ServiceArgs, vis core.Visibility, proto string) ServiceArgs {
	spec.Visibility = vis
	spec.Protocol = proto
	if spec.Port <= 0 {
		spec.Port = 8080
	}
	if spec.MaxScale <= 0 {
		spec.MaxScale = 10
	}
	if spec.IdleScaleDownSecs <= 0 {
		spec.IdleScaleDownSecs = 300
	}
	if spec.TimeoutSecs <= 0 {
		spec.TimeoutSecs = 3600
	}
	if spec.HealthPath == "" {
		spec.HealthPath = "/healthz"
	}
	if spec.ReadyPath == "" {
		spec.ReadyPath = "/readyz"
	}
	return spec
}

func provisionService(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec ServiceArgs,
	clusterData k8sClusterData,
	res *Service,
) error {
	authCfg, err := resolveServiceGatewayAuth(meta, spec, clusterData)
	if err != nil {
		return err
	}
	prov, err := resolveClusterProvider(ctx, clusterData)
	if err != nil {
		return err
	}
	nsState, err := ensureStackNamespace(ctx, prov, clusterData, meta, spec.ExtraLabels)
	if err != nil {
		return err
	}
	res.Provider = prov
	res.Namespace = nsState.Name
	res.NamespaceResource = nsState.Namespace
	res.LimitRange = nsState.LimitRange

	labels := serviceLabels(meta, name, spec.ExtraLabels)
	saName, saDeps, err := resolveServiceAccount(ctx, name, prov, nsState, labels, spec, res)
	if err != nil {
		return err
	}
	plainEnv, secretEnv, err := resolveServiceLinksAndEnv(ctx, meta, clusterData, nsState.Name, saName, spec)
	if err != nil {
		return err
	}
	res.ResolvedEnv = plainEnv
	res.ResolvedSecrets = secretEnv

	secretName, secretDeps, err := createServiceEnvSecret(ctx, name, prov, nsState, labels, secretEnv, res)
	if err != nil {
		return err
	}
	deps := append(append([]pulumi.Resource{nsState.Namespace, nsState.LimitRange}, saDeps...), secretDeps...)
	if err := createServiceWorkload(ctx, name, meta, spec, clusterData, prov, nsState, labels, saName, secretName, plainEnv, deps, res); err != nil {
		return err
	}
	configureServiceURLs(name, meta, spec, clusterData, res)
	if err := createServiceRoutingAndAuth(ctx, name, meta, spec, clusterData, authCfg, prov, nsState, labels, res); err != nil {
		return err
	}
	return createServiceNetworkPolicy(ctx, name, meta, spec, clusterData, prov, nsState, labels, res)
}

func resolveServiceGatewayAuth(meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData) (resolvedGatewayAuth, error) {
	if spec.Visibility == VisibilityAuthenticated {
		return resolveAuthenticatedServiceAuth(spec.Auth)
	}
	if !serviceRequiresGatewayAuth(meta, spec) {
		return resolvedGatewayAuth{}, nil
	}
	svcHasAuth := authConfigHasProvider(spec.Auth)
	if !svcHasAuth && clusterData.hasInternalAuthKnown && !clusterData.hasInternalAuth {
		if spec.Visibility == VisibilityInternal {
			return resolvedGatewayAuth{}, ErrInternalAuthRequired
		}
		return resolvedGatewayAuth{}, nil
	}
	out := mergeGatewayAuth(spec.Auth, clusterData)
	out.active = true
	if spec.Visibility == VisibilityInternal && !svcHasAuth && !clusterData.hasInternalAuthKnown {
		out.bypassSecret = enforceRemoteInternalAuth(clusterData.hasInternalAuthOut, out.bypassSecret)
	}
	return out, nil
}

func resolveAuthenticatedServiceAuth(cfg *AuthConfig) (resolvedGatewayAuth, error) {
	if !authConfigHasProvider(cfg) {
		return resolvedGatewayAuth{}, ErrAuthRequired
	}
	out := buildExplicitAuth(cfg)
	out.active = true
	return out, nil
}

func serviceRequiresGatewayAuth(meta core.ResourceMeta, spec ServiceArgs) bool {
	if spec.Visibility == VisibilityInternal {
		return true
	}
	return spec.Visibility == VisibilityPublic && meta.Environment.IsPreview() && boolPtrOrDefault(spec.ProtectPreviews, true)
}

func authConfigHasProvider(cfg *AuthConfig) bool {
	if cfg == nil {
		return false
	}
	hasOIDC := cfg.OIDC != nil && cfg.OIDC.IssuerURL != nil
	hasJWT := cfg.JWT != nil && cfg.JWT.IssuerURL != nil
	hasBypass := cfg.Bypass != nil && cfg.Bypass.Secret != nil
	return hasOIDC || hasJWT || hasBypass
}

func buildExplicitAuth(cfg *AuthConfig) resolvedGatewayAuth {
	empty := pulumi.String("").ToStringOutput()
	out := resolvedGatewayAuth{
		bypassHeader:     pulumi.String(DefaultBypassHeaderName).ToStringOutput(),
		bypassSecret:     empty,
		oidcIssuerURL:    empty,
		oidcClientID:     empty,
		oidcClientSecret: empty,
		oidcRedirectURL:  empty,
		oidcCookieDomain: empty,
		jwtIssuerURL:     empty,
		jwtJWKSURI:       empty,
		jwtAudiences:     empty,
		publicPaths:      empty,
	}
	applyGatewayAuthOverrides(&out, cfg)
	return out
}

func mergeGatewayAuth(override *AuthConfig, clusterData k8sClusterData) resolvedGatewayAuth {
	out := resolvedGatewayAuth{
		bypassHeader:     nonEmptyOutputOr(clusterData.bypassHeader, DefaultBypassHeaderName),
		bypassSecret:     clusterData.bypassSecret,
		oidcIssuerURL:    clusterData.oidcIssuerURL,
		oidcClientID:     clusterData.oidcClientID,
		oidcClientSecret: clusterData.oidcClientSecret,
		oidcRedirectURL:  clusterData.oidcRedirectURL,
		oidcCookieDomain: clusterData.oidcCookieDomain,
		jwtIssuerURL:     clusterData.jwtIssuerURL,
		jwtJWKSURI:       clusterData.jwtJWKSURI,
		jwtAudiences:     clusterData.jwtAudiences,
		publicPaths:      clusterData.publicPaths,
		hasBypassStatic:  clusterData.local != nil && clusterData.hasInternalAuth,
		hasOIDCStatic:    clusterData.local != nil && clusterData.local.hasOIDCAuth,
		hasJWTStatic:     clusterData.local != nil && clusterData.local.hasJWTAuth,
		isRemoteCluster:  !clusterData.hasInternalAuthKnown,
	}
	if override == nil {
		return out
	}
	applyGatewayAuthOverrides(&out, override)
	return out
}

func applyGatewayAuthOverrides(out *resolvedGatewayAuth, override *AuthConfig) {
	if override == nil {
		return
	}
	applyBypassAuthOverrides(out, override.Bypass)
	applyOIDCGatewayAuthOverrides(out, override.OIDC)
	applyJWTAuthOverrides(out, override.JWT)
	if len(override.PublicPaths) > 0 {
		out.publicPaths = mergeCSVOutputs(out.publicPaths, override.PublicPaths)
	}
}

func applyBypassAuthOverrides(out *resolvedGatewayAuth, bypass *BypassAuthConfig) {
	if bypass == nil {
		return
	}
	if bypass.HeaderName != "" {
		out.bypassHeader = pulumi.String(bypass.HeaderName).ToStringOutput()
	}
	if bypass.Secret != nil {
		out.bypassSecret = pulumi.ToSecret(bypass.Secret.ToStringOutput()).(pulumi.StringOutput)
		out.hasBypassStatic = true
	}
}

func applyJWTAuthOverrides(out *resolvedGatewayAuth, jwt *JWTAuthConfig) {
	if jwt == nil {
		return
	}
	if jwt.IssuerURL != nil {
		out.jwtIssuerURL = jwt.IssuerURL.ToStringOutput()
		out.jwtJWKSURI = resolveJWKSURI(jwt.IssuerURL, jwt.JWKSURI)
		out.hasJWTStatic = true
	} else if jwt.JWKSURI != nil {
		out.jwtJWKSURI = jwt.JWKSURI.ToStringOutput()
	}
	if len(jwt.Audiences) > 0 {
		out.jwtAudiences = pulumi.String(strings.Join(jwt.Audiences, ",")).ToStringOutput()
	}
}

func applyOIDCGatewayAuthOverrides(out *resolvedGatewayAuth, oidc *OIDCAuthConfig) {
	if oidc == nil {
		return
	}
	if oidc.IssuerURL != nil {
		out.oidcIssuerURL = oidc.IssuerURL.ToStringOutput()
		out.hasOIDCStatic = true
	}
	if oidc.ClientID != nil {
		out.oidcClientID = oidc.ClientID.ToStringOutput()
	}
	if oidc.ClientSecret != nil {
		out.oidcClientSecret = pulumi.ToSecret(oidc.ClientSecret.ToStringOutput()).(pulumi.StringOutput)
	}
	if oidc.RedirectURL != nil {
		out.oidcRedirectURL = oidc.RedirectURL.ToStringOutput()
	}
	if oidc.CookieDomain != nil {
		out.oidcCookieDomain = oidc.CookieDomain.ToStringOutput()
	}
}

func mergeCSVOutputs(base pulumi.StringOutput, extra []string) pulumi.StringOutput {
	if !isK8sOutputSet(base) {
		return pulumi.String(strings.Join(extra, ",")).ToStringOutput()
	}
	return base.ApplyT(func(s string) string {
		seen := map[string]bool{}
		var parts []string
		for _, item := range append(splitCSV(s), extra...) {
			if !seen[item] {
				seen[item] = true
				parts = append(parts, item)
			}
		}
		return strings.Join(parts, ",")
	}).(pulumi.StringOutput)
}

func enforceRemoteInternalAuth(hasAuth pulumi.BoolOutput, passThrough pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.All(hasAuth, passThrough).ApplyT(func(vs []any) (string, error) {
		ok, _ := vs[0].(bool)
		val, _ := vs[1].(string)
		if !ok && val == "" {
			return "", ErrInternalAuthRequired
		}
		return val, nil
	}).(pulumi.StringOutput)
}

func serviceLabels(meta core.ResourceMeta, name string, extra map[string]string) pulumi.StringMap {
	labels := canonicalK8sLabels(meta, extra)
	labels["app.kubernetes.io/name"] = pulumi.String(core.BoundedName(name, 63))
	labels["openbase-service"] = pulumi.String(core.BoundedName(name, 63))
	return labels
}

func resolveServiceAccount(
	ctx *pulumi.Context,
	name string,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	spec ServiceArgs,
	parent pulumi.Resource,
) (pulumi.StringOutput, []pulumi.Resource, error) {
	if spec.ServiceAccount != nil {
		return spec.ServiceAccount.ToStringOutput(), nil, nil
	}
	if spec.GCPServiceAccount == nil {
		return pulumi.String(nsState.ServiceAccountName).ToStringOutput(), []pulumi.Resource{nsState.ServiceAccount}, nil
	}
	saName := core.BoundedName(name+"-sa", 63)
	sa, err := corev1.NewServiceAccount(ctx, name+"-sa", &corev1.ServiceAccountArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(saName),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
			Annotations: pulumi.StringMap{
				"iam.gke.io/gcp-service-account": spec.GCPServiceAccount,
			},
		},
	}, pulumi.Parent(parent), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
	if err != nil {
		return pulumi.StringOutput{}, nil, err
	}
	parent.(*Service).ServiceAccount = sa
	return pulumi.String(saName).ToStringOutput(), []pulumi.Resource{sa}, nil
}

func resolveServiceLinksAndEnv(
	ctx *pulumi.Context,
	meta core.ResourceMeta,
	clusterData k8sClusterData,
	nsName string,
	saName pulumi.StringOutput,
	spec ServiceArgs,
) (map[string]pulumi.StringOutput, map[string]pulumi.StringOutput, error) {
	principals := map[string]pulumi.StringOutput{}
	if spec.GCPServiceAccount != nil {
		principals["gcp"] = pulumi.Sprintf("serviceAccount:%s", spec.GCPServiceAccount)
	} else if isK8sOutputSet(clusterData.workloadIdentityPool) && isK8sOutputSet(clusterData.gcpProjectNumber) {
		principals["gcp"] = buildDirectWorkloadIdentityPrincipal(clusterData.gcpProjectNumber, clusterData.workloadIdentityPool, nsName, saName)
	}
	resolved, err := core.ResolveLinks(core.LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: meta.CanonicalName,
		ConsumerMeta: meta,
		Environment:  meta.Environment,
		Subject: core.Subject{
			Provider: "k8s",
			NativeID: saName,
			Claims: map[string]pulumi.StringOutput{
				"clusterId": clusterData.clusterID,
				"namespace": pulumi.String(nsName).ToStringOutput(),
			},
		},
		Principals: principals,
	}, spec.Links)
	if err != nil {
		return nil, nil, err
	}
	plain, secrets := core.MergeLinkBindings(resolved.Bindings, spec.Env, spec.Secrets)
	return plain, secrets, nil
}

func buildDirectWorkloadIdentityPrincipal(projectNum, pool pulumi.StringOutput, nsName string, saName pulumi.StringOutput) pulumi.StringOutput {
	return pulumi.All(projectNum, pool, saName).ApplyT(func(vs []any) string {
		num, _ := vs[0].(string)
		p, _ := vs[1].(string)
		sa, _ := vs[2].(string)
		if num == "" || p == "" || sa == "" {
			return ""
		}
		return fmt.Sprintf("principal://iam.googleapis.com/projects/%s/locations/global/workloadIdentityPools/%s/subject/ns/%s/sa/%s", num, p, nsName, sa)
	}).(pulumi.StringOutput)
}

func createServiceEnvSecret(
	ctx *pulumi.Context,
	name string,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	secrets map[string]pulumi.StringOutput,
	res *Service,
) (string, []pulumi.Resource, error) {
	if len(secrets) == 0 {
		return "", nil, nil
	}
	secName := core.BoundedName(name+"-env-secrets", 63)
	strData := pulumi.StringMap{}
	for k, v := range secrets {
		strData[k] = v
	}
	sec, err := corev1.NewSecret(ctx, name+"-env-secrets", &corev1.SecretArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(secName),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Type:       pulumi.String("Opaque"),
		StringData: strData,
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
	if err != nil {
		return "", nil, err
	}
	res.Secret = sec
	return secName, []pulumi.Resource{sec}, nil
}

func createServiceWorkload(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec ServiceArgs,
	clusterData k8sClusterData,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	saName pulumi.StringOutput,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
	deps []pulumi.Resource,
	res *Service,
) error {
	minScale := resolveMinScale(meta, spec)
	if spec.DisableKnative {
		return createDeploymentWorkload(ctx, name, spec, clusterData, prov, nsState, labels, saName, secretName, plainEnv, minScale, deps, res)
	}
	return createKnativeWorkload(ctx, name, spec, clusterData, prov, nsState, labels, saName, secretName, plainEnv, minScale, deps, res)
}

func resolveMinScale(meta core.ResourceMeta, spec ServiceArgs) int {
	if spec.MinScale != nil {
		return *spec.MinScale
	}
	if meta.Environment.IsPreview() {
		return 0
	}
	return 1
}

func createKnativeWorkload(
	ctx *pulumi.Context,
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	saName pulumi.StringOutput,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
	minScale int,
	deps []pulumi.Resource,
	res *Service,
) error {
	ksvcLabels := cloneStringMap(labels)
	// Always mark ksvc cluster-local so OpenBase's HTTPRoute + Envoy SecurityPolicy owns external Gateway routing cleanly without collisions.
	ksvcLabels["networking.knative.dev/visibility"] = pulumi.String("cluster-local")

	podAnnotations := map[string]string{
		"autoscaling.knative.dev/min-scale": strconv.Itoa(minScale),
		"autoscaling.knative.dev/max-scale": strconv.Itoa(spec.MaxScale),
	}
	if minScale == 0 {
		podAnnotations["autoscaling.knative.dev/scale-to-zero-pod-retention-period"] = fmt.Sprintf("%ds", spec.IdleScaleDownSecs)
	}

	container := buildKnativeContainer(name, spec, clusterData, secretName, plainEnv)
	podSpec := map[string]any{
		"serviceAccountName": saName,
		"timeoutSeconds":     spec.TimeoutSecs,
		"containers":         []any{container},
	}
	if spec.TerminationGracePeriodSecs > 0 {
		podSpec["terminationGracePeriodSeconds"] = spec.TerminationGracePeriodSecs
	}

	ksvc, err := apiextensions.NewCustomResource(ctx, name+"-ksvc", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("serving.knative.dev/v1"),
		Kind:       pulumi.String("Service"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(name),
			Namespace: pulumi.String(nsState.Name),
			Labels:    ksvcLabels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"template": map[string]any{
					"metadata": map[string]any{
						"labels":      labels,
						"annotations": podAnnotations,
					},
					"spec": podSpec,
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	res.KnativeService = ksvc
	if spec.Visibility == VisibilityPrivate || len(spec.AllowedProjects) > 0 {
		directSvc, err := createDirectKnativeService(ctx, name, spec, prov, nsState, labels, ksvc, res)
		if err != nil {
			return err
		}
		res.DirectService = directSvc
	}
	return nil
}

func createDirectKnativeService(
	ctx *pulumi.Context,
	name string,
	spec ServiceArgs,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	ksvc *apiextensions.CustomResource,
	res *Service,
) (*corev1.Service, error) {
	appProto := "http"
	if spec.Protocol == ProtocolH2C {
		appProto = "kubernetes.io/h2c"
	}
	return corev1.NewService(ctx, name+"-direct-svc", &corev1.ServiceArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-direct", 63)),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Spec: &corev1.ServiceSpecArgs{
			Type: pulumi.String("ClusterIP"),
			Selector: pulumi.StringMap{
				"openbase-service": pulumi.String(core.BoundedName(name, 63)),
			},
			Ports: corev1.ServicePortArray{
				&corev1.ServicePortArgs{
					Name:        pulumi.String(spec.Protocol),
					Port:        pulumi.Int(80),
					TargetPort:  pulumi.Int(spec.Port),
					AppProtocol: pulumi.String(appProto),
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ksvc}))
}

func buildKnativeContainer(
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
) map[string]any {
	portName := "http1"
	if spec.Protocol == ProtocolH2C {
		portName = ProtocolH2C
	}
	container := map[string]any{
		"name":  core.BoundedName(name, 63),
		"image": spec.Image,
		"ports": []map[string]any{
			{"name": portName, "containerPort": spec.Port},
		},
		"resources": buildUntypedResources(spec, clusterData),
	}
	if len(spec.Command) > 0 {
		container["command"] = spec.Command
	}
	if len(spec.ContainerArgs) > 0 {
		container["args"] = spec.ContainerArgs
	}
	if envList := buildUntypedEnvList(plainEnv); len(envList) > 0 {
		container["env"] = envList
	}
	if secretName != "" {
		container["envFrom"] = []map[string]any{
			{"secretRef": map[string]any{"name": secretName}},
		}
	}
	if spec.ReadyPath != "-" {
		container["readinessProbe"] = map[string]any{
			"httpGet": map[string]any{"path": spec.ReadyPath, "port": spec.Port},
		}
	}
	if spec.HealthPath != "-" {
		container["livenessProbe"] = map[string]any{
			"httpGet": map[string]any{"path": spec.HealthPath, "port": spec.Port},
		}
	}
	return container
}

func buildUntypedResources(spec ServiceArgs, clusterData k8sClusterData) map[string]any {
	cpuReq := resolveResourceValue(spec.CPURequest, clusterData.defaultCPURequest, DefaultCPURequest)
	memReq := resolveResourceValue(spec.MemoryRequest, clusterData.defaultMemoryRequest, DefaultMemoryRequest)
	cpuLim := resolveResourceValue(spec.CPULimit, clusterData.defaultCPULimit, DefaultCPULimit)
	memLim := resolveResourceValue(spec.MemoryLimit, clusterData.defaultMemoryLimit, DefaultMemoryLimit)
	return map[string]any{
		"requests": map[string]any{"cpu": cpuReq, "memory": memReq},
		"limits":   map[string]any{"cpu": cpuLim, "memory": memLim},
	}
}

func resolveResourceValue(explicit string, clusterOut pulumi.StringOutput, fallback string) pulumi.StringOutput {
	if strings.TrimSpace(explicit) != "" {
		return pulumi.String(strings.TrimSpace(explicit)).ToStringOutput()
	}
	return nonEmptyOutputOr(clusterOut, fallback)
}

func buildUntypedEnvList(plainEnv map[string]pulumi.StringOutput) []map[string]any {
	keys := make([]string, 0, len(plainEnv))
	for k := range plainEnv {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"name": k, "value": plainEnv[k]})
	}
	return out
}

func createDeploymentWorkload(
	ctx *pulumi.Context,
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	saName pulumi.StringOutput,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
	minScale int,
	deps []pulumi.Resource,
	res *Service,
) error {
	selector := pulumi.StringMap{
		"app.kubernetes.io/name": pulumi.String(core.BoundedName(name, 63)),
		"openbase-service":       pulumi.String(core.BoundedName(name, 63)),
	}
	grace := spec.TerminationGracePeriodSecs
	if grace <= 0 {
		grace = 30
	}
	dep, err := appsv1.NewDeployment(ctx, name+"-deploy", &appsv1.DeploymentArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(name),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Spec: &appsv1.DeploymentSpecArgs{
			Replicas: pulumi.Int(minScale),
			Selector: &metav1.LabelSelectorArgs{MatchLabels: selector},
			Template: &corev1.PodTemplateSpecArgs{
				Metadata: &metav1.ObjectMetaArgs{Labels: labels},
				Spec: &corev1.PodSpecArgs{
					ServiceAccountName:            saName,
					TerminationGracePeriodSeconds: pulumi.Int(grace),
					Containers: corev1.ContainerArray{
						buildTypedContainer(name, spec, clusterData, secretName, plainEnv),
					},
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	res.Deployment = dep

	appProto := "http"
	if spec.Protocol == ProtocolH2C {
		appProto = "kubernetes.io/h2c"
	}
	k8sSvc, err := corev1.NewService(ctx, name+"-svc", &corev1.ServiceArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(name),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Spec: &corev1.ServiceSpecArgs{
			Type:     pulumi.String("ClusterIP"),
			Selector: selector,
			Ports: corev1.ServicePortArray{
				&corev1.ServicePortArgs{
					Name:        pulumi.String(spec.Protocol),
					Port:        pulumi.Int(80),
					TargetPort:  pulumi.Int(spec.Port),
					AppProtocol: pulumi.String(appProto),
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{dep}))
	if err != nil {
		return err
	}
	res.K8sService = k8sSvc
	return nil
}

func buildTypedContainer(
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
) *corev1.ContainerArgs {
	c := &corev1.ContainerArgs{
		Name:  pulumi.String(core.BoundedName(name, 63)),
		Image: spec.Image,
		Ports: corev1.ContainerPortArray{
			&corev1.ContainerPortArgs{ContainerPort: pulumi.Int(spec.Port)},
		},
		Resources: &corev1.ResourceRequirementsArgs{
			Requests: pulumi.StringMap{
				"cpu":    resolveResourceValue(spec.CPURequest, clusterData.defaultCPURequest, DefaultCPURequest),
				"memory": resolveResourceValue(spec.MemoryRequest, clusterData.defaultMemoryRequest, DefaultMemoryRequest),
			},
			Limits: pulumi.StringMap{
				"cpu":    resolveResourceValue(spec.CPULimit, clusterData.defaultCPULimit, DefaultCPULimit),
				"memory": resolveResourceValue(spec.MemoryLimit, clusterData.defaultMemoryLimit, DefaultMemoryLimit),
			},
		},
		Env: buildTypedEnvList(plainEnv),
	}
	if len(spec.Command) > 0 {
		c.Command = pulumi.ToStringArray(spec.Command)
	}
	if len(spec.ContainerArgs) > 0 {
		c.Args = pulumi.ToStringArray(spec.ContainerArgs)
	}
	if secretName != "" {
		c.EnvFrom = corev1.EnvFromSourceArray{
			&corev1.EnvFromSourceArgs{
				SecretRef: &corev1.SecretEnvSourceArgs{Name: pulumi.String(secretName)},
			},
		}
	}
	if spec.ReadyPath != "-" {
		c.ReadinessProbe = &corev1.ProbeArgs{
			HttpGet: &corev1.HTTPGetActionArgs{Path: pulumi.String(spec.ReadyPath), Port: pulumi.Int(spec.Port)},
		}
	}
	if spec.HealthPath != "-" {
		c.LivenessProbe = &corev1.ProbeArgs{
			HttpGet: &corev1.HTTPGetActionArgs{Path: pulumi.String(spec.HealthPath), Port: pulumi.Int(spec.Port)},
		}
	}
	return c
}

func buildTypedEnvList(plainEnv map[string]pulumi.StringOutput) corev1.EnvVarArray {
	keys := make([]string, 0, len(plainEnv))
	for k := range plainEnv {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make(corev1.EnvVarArray, 0, len(keys))
	for _, k := range keys {
		out = append(out, &corev1.EnvVarArgs{Name: pulumi.String(k), Value: plainEnv[k]})
	}
	return out
}

func configureServiceURLs(
	name string,
	meta core.ResourceMeta,
	spec ServiceArgs,
	clusterData k8sClusterData,
	res *Service,
) {
	internalHost := name
	if res.DirectService != nil {
		internalHost = core.BoundedName(name+"-direct", 63)
	}
	res.InternalURL = pulumi.Sprintf("http://%s.%s.svc.cluster.local", internalHost, res.Namespace)
	if spec.Visibility == VisibilityPrivate {
		res.Hostname = pulumi.String("").ToStringOutput()
		res.ExternalURL = pulumi.String("").ToStringOutput()
		res.URL = res.InternalURL
		return
	}
	host := resolveServiceHostname(name, meta, spec, clusterData)
	res.Hostname = host
	res.ExternalURL = pulumi.All(host, clusterData.tlsSecretName).ApplyT(func(vs []any) string {
		h, _ := vs[0].(string)
		tlsSecret, _ := vs[1].(string)
		if h == "" {
			return ""
		}
		scheme := "http"
		if tlsSecret != "" {
			scheme = "https"
		}
		return fmt.Sprintf("%s://%s", scheme, h)
	}).(pulumi.StringOutput)
	res.URL = pulumi.All(res.ExternalURL, res.InternalURL).ApplyT(func(vs []any) string {
		ext, _ := vs[0].(string)
		if ext != "" {
			return ext
		}
		internal, _ := vs[1].(string)
		return internal
	}).(pulumi.StringOutput)
}

func resolveServiceHostname(name string, meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData) pulumi.StringOutput {
	if spec.Hostname != nil {
		return spec.Hostname.ToStringOutput().ApplyT(core.NormalizeDomain).(pulumi.StringOutput)
	}
	domainOut := clusterData.baseDomain
	if spec.Visibility == VisibilityInternal {
		domainOut = clusterData.internalBaseDomain
	}
	if !isK8sOutputSet(domainOut) {
		return pulumi.String("").ToStringOutput()
	}
	return domainOut.ApplyT(func(base string) (string, error) {
		if base == "" {
			return "", nil
		}
		return core.EnvironmentDomain(meta.Project, meta.Environment, name, base)
	}).(pulumi.StringOutput)
}

func createServiceRoutingAndAuth(
	ctx *pulumi.Context,
	name string,
	_ core.ResourceMeta,
	spec ServiceArgs,
	clusterData k8sClusterData,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	res *Service,
) error {
	if spec.Visibility == VisibilityPrivate {
		return nil
	}
	gwName := clusterData.publicGatewayName
	if spec.Visibility == VisibilityInternal {
		gwName = clusterData.internalGatewayName
	}
	gwNS := nonEmptyOutputOr(clusterData.gatewayNamespace, DefaultGatewayNamespace)
	routeName := core.BoundedName(name+"-route", 63)

	var workloadDep []pulumi.Resource
	if res.KnativeService != nil {
		workloadDep = []pulumi.Resource{res.KnativeService}
		backend, err := createKnativeGatewayBackend(ctx, name, nsState.Name, spec, prov, labels, res.KnativeService, res)
		if err != nil {
			return err
		}
		res.KnativeBackend = backend
		workloadDep = append(workloadDep, backend)
	} else if res.K8sService != nil {
		workloadDep = []pulumi.Resource{res.K8sService}
	}

	rules := buildHTTPRouteRules(name, nsState.Name, spec, authCfg)
	routeSpec := buildHTTPRouteSpec(gwName, gwNS, res.Hostname, rules)
	route, err := apiextensions.NewCustomResource(ctx, name+"-httproute", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("HTTPRoute"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(routeName),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{"spec": routeSpec},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(workloadDep))
	if err != nil {
		return err
	}
	res.HTTPRoute = route
	if !authCfg.active {
		return nil
	}
	return createGatewaySecurityPolicies(ctx, name, routeName, authCfg, prov, nsState, labels, route, res)
}

func buildHTTPRouteSpec(gwName, gwNS, host pulumi.StringOutput, rules pulumi.Output) pulumi.Output {
	return pulumi.All(gwName, gwNS, host, rules).ApplyT(func(vs []any) map[string]any {
		gw, _ := vs[0].(string)
		ns, _ := vs[1].(string)
		h, _ := vs[2].(string)
		out := map[string]any{
			"parentRefs": []map[string]any{
				{
					"group":     "gateway.networking.k8s.io",
					"kind":      "Gateway",
					"name":      gw,
					"namespace": ns,
				},
			},
			"rules": vs[3],
		}
		if h != "" {
			out["hostnames"] = []string{h}
		}
		return out
	})
}

func buildHTTPRouteRules(name, nsName string, spec ServiceArgs, authCfg resolvedGatewayAuth) pulumi.Output {
	backend := buildHTTPRouteBackend(name, nsName, spec)
	if !authCfg.active {
		return pulumi.ToOutput([]map[string]any{
			{
				"name":        "default",
				"matches":     []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}},
				"backendRefs": backend.refs,
				"filters":     backend.filters,
			},
		})
	}
	hasBypassOut := pulumi.Unsecret(authCfg.bypassSecret).ApplyT(func(v any) bool {
		s, _ := v.(string)
		return strings.TrimSpace(s) != ""
	}).(pulumi.BoolOutput)
	needsBrowserRule := authCfg.hasOIDCStatic || authCfg.isRemoteCluster
	return pulumi.All(authCfg.bypassHeader, hasBypassOut, authCfg.jwtIssuerURL, authCfg.publicPaths).ApplyT(func(vs []any) []map[string]any {
		header, _ := vs[0].(string)
		hasBypass, _ := vs[1].(bool)
		jwtIssuer, _ := vs[2].(string)
		pubPathsCSV, _ := vs[3].(string)
		return assembleAuthHTTPRouteRules(backend, header, hasBypass, jwtIssuer != "", needsBrowserRule, splitCSV(pubPathsCSV))
	})
}

func assembleAuthHTTPRouteRules(
	backend routeBackend,
	header string,
	hasBypass, hasJWT, needsBrowserRule bool,
	pubPaths []string,
) []map[string]any {
	var rules []map[string]any
	for i, p := range pubPaths {
		rules = append(rules, newHTTPRouteRule(fmt.Sprintf("public-%d", i), []map[string]any{
			{"path": map[string]any{"type": "PathPrefix", "value": p}},
		}, backend))
	}
	catchAllRoot := []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}
	if !needsBrowserRule {
		if hasBypass && !hasJWT {
			return append(rules, newHTTPRouteRule("bypass", catchAllRoot, backend))
		}
		if hasBypass {
			rules = append(rules, newHTTPRouteRule("bypass", []map[string]any{{
				"path":    map[string]any{"type": "PathPrefix", "value": "/"},
				"headers": []map[string]any{{"type": "RegularExpression", "name": defaultK8sStr(header, DefaultBypassHeaderName), "value": ".+"}},
			}}, backend))
		}
		return append(rules, newHTTPRouteRule("jwt", catchAllRoot, backend))
	}
	if hasBypass {
		rules = append(rules, newHTTPRouteRule("bypass", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": defaultK8sStr(header, DefaultBypassHeaderName), "value": ".+"}},
		}}, backend))
	}
	if hasJWT {
		rules = append(rules, newHTTPRouteRule("jwt", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": "Authorization", "value": "^Bearer .+$"}},
		}}, backend))
	}
	return append(rules, newHTTPRouteRule("browser", catchAllRoot, backend))
}

type routeBackend struct {
	refs    []map[string]any
	filters []map[string]any
}

func createKnativeGatewayBackend(
	ctx *pulumi.Context,
	name, nsName string,
	spec ServiceArgs,
	prov *kubernetes.Provider,
	labels pulumi.StringMap,
	ksvc *apiextensions.CustomResource,
	res *Service,
) (*apiextensions.CustomResource, error) {
	backendSpec := map[string]any{
		"endpoints": []map[string]any{
			{
				"fqdn": map[string]any{
					"hostname": fmt.Sprintf("%s.%s.svc.cluster.local", name, nsName),
					"port":     80,
				},
			},
		},
	}
	if spec.Protocol == ProtocolH2C {
		backendSpec["appProtocols"] = []string{"gateway.envoyproxy.io/h2c"}
	}
	return apiextensions.NewCustomResource(ctx, name+"-knative-backend", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("Backend"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-knative", 63)),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{"spec": backendSpec},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ksvc}))
}

func buildHTTPRouteBackend(name, nsName string, spec ServiceArgs) routeBackend {
	if !spec.DisableKnative {
		return routeBackend{
			refs: []map[string]any{
				{
					"group": "gateway.envoyproxy.io",
					"kind":  "Backend",
					"name":  core.BoundedName(name+"-knative", 63),
				},
			},
			filters: []map[string]any{
				{
					"type": "URLRewrite",
					"urlRewrite": map[string]any{
						"hostname": fmt.Sprintf("%s.%s.svc.cluster.local", name, nsName),
					},
				},
			},
		}
	}
	return routeBackend{
		refs: []map[string]any{
			{"name": name, "port": 80},
		},
	}
}

func newHTTPRouteRule(ruleName string, matches []map[string]any, backend routeBackend) map[string]any {
	rule := map[string]any{
		"name":        ruleName,
		"matches":     matches,
		"backendRefs": backend.refs,
	}
	if len(backend.filters) > 0 {
		rule["filters"] = backend.filters
	}
	return rule
}

func createGatewaySecurityPolicies(
	ctx *pulumi.Context,
	name, routeName string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	route *apiextensions.CustomResource,
	res *Service,
) error {
	bypassSecName, bypassDeps, err := createBypassAuthSecret(ctx, name, authCfg, prov, nsState, labels, res)
	if err != nil {
		return err
	}
	if bypassSecName != "" {
		pol, err := createBypassSecurityPolicy(ctx, name, routeName, bypassSecName, authCfg.bypassHeader, prov, nsState, labels, append(bypassDeps, route), res)
		if err != nil {
			return err
		}
		res.BypassSecurityPolicy = pol
	}
	if authCfg.hasJWTStatic || (authCfg.isRemoteCluster && isK8sOutputSet(authCfg.jwtIssuerURL)) {
		pol, err := createOptionalJWTSecurityPolicy(ctx, name, routeName, authCfg, prov, nsState, labels, route, res)
		if err != nil {
			return err
		}
		res.JWTSecurityPolicy = pol
	}
	if !authCfg.hasOIDCStatic && !authCfg.isRemoteCluster {
		return nil
	}
	return createBrowserSecurityPolicy(ctx, name, routeName, bypassSecName, authCfg, prov, nsState, labels, append(bypassDeps, route), res)
}

func createBypassAuthSecret(
	ctx *pulumi.Context,
	name string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	res *Service,
) (string, []pulumi.Resource, error) {
	if !authCfg.hasBypassStatic && (!authCfg.isRemoteCluster || !isK8sOutputSet(authCfg.bypassSecret)) {
		return "", nil, nil
	}
	secName := core.BoundedName(name+"-bypass-auth", 63)
	sec, err := corev1.NewSecret(ctx, name+"-bypass-auth", &corev1.SecretArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(secName),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Type: pulumi.String("Opaque"),
		StringData: pulumi.StringMap{
			"openbase-bypass": authCfg.bypassSecret,
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
	if err != nil {
		return "", nil, err
	}
	res.BypassSecret = sec
	return secName, []pulumi.Resource{sec}, nil
}

func createBypassSecurityPolicy(
	ctx *pulumi.Context,
	name, routeName, bypassSecName string,
	bypassHeader pulumi.StringOutput,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	deps []pulumi.Resource,
	res *Service,
) (*apiextensions.CustomResource, error) {
	specOut := bypassHeader.ApplyT(func(hdr string) map[string]any {
		return map[string]any{
			"targetRefs": []map[string]any{
				{
					"group":       "gateway.networking.k8s.io",
					"kind":        "HTTPRoute",
					"name":        routeName,
					"sectionName": "bypass",
				},
			},
			"apiKeyAuth": map[string]any{
				"credentialRefs": []map[string]any{
					{"group": "", "kind": "Secret", "name": bypassSecName},
				},
				"extractFrom": []map[string]any{
					{"headers": []string{defaultK8sStr(hdr, DefaultBypassHeaderName)}},
				},
			},
		}
	})
	return apiextensions.NewCustomResource(ctx, name+"-bypass-policy", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("SecurityPolicy"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-bypass", 63)),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{"spec": specOut},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(deps))
}

func createOptionalJWTSecurityPolicy(
	ctx *pulumi.Context,
	name, routeName string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	route *apiextensions.CustomResource,
	res *Service,
) (*apiextensions.CustomResource, error) {
	if !authCfg.hasJWTStatic {
		if authCfg.isRemoteCluster && isK8sOutputSet(authCfg.jwtIssuerURL) {
			authCfg.jwtIssuerURL.ApplyT(func(issuer string) (string, error) {
				if strings.TrimSpace(issuer) == "" {
					return "", nil
				}
				_, err := newJWTSecurityPolicy(ctx, name, routeName, authCfg, prov, nsState, labels, route, res)
				return issuer, err
			})
		}
		return nil, nil
	}
	return newJWTSecurityPolicy(ctx, name, routeName, authCfg, prov, nsState, labels, route, res)
}

func newJWTSecurityPolicy(
	ctx *pulumi.Context,
	name, routeName string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	route *apiextensions.CustomResource,
	res *Service,
) (*apiextensions.CustomResource, error) {
	specOut := pulumi.All(authCfg.jwtIssuerURL, authCfg.jwtJWKSURI, authCfg.jwtAudiences).ApplyT(func(vs []any) map[string]any {
		issuer, _ := vs[0].(string)
		jwksURI, _ := vs[1].(string)
		audCSV, _ := vs[2].(string)
		provider := map[string]any{
			"name":   "openbase-jwt",
			"issuer": issuer,
			"remoteJWKS": map[string]any{
				"uri": jwksURI,
			},
		}
		if auds := splitCSV(audCSV); len(auds) > 0 {
			provider["audiences"] = auds
		}
		return map[string]any{
			"targetRefs": []map[string]any{
				{
					"group":       "gateway.networking.k8s.io",
					"kind":        "HTTPRoute",
					"name":        routeName,
					"sectionName": "jwt",
				},
			},
			"jwt": map[string]any{
				"providers": []map[string]any{provider},
			},
		}
	})
	return apiextensions.NewCustomResource(ctx, name+"-jwt-policy", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("SecurityPolicy"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-jwt", 63)),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{"spec": specOut},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{route}))
}

func createBrowserSecurityPolicy(
	ctx *pulumi.Context,
	name, routeName, bypassSecName string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	deps []pulumi.Resource,
	res *Service,
) error {
	var oidcSecName string
	if authCfg.hasOIDCStatic || authCfg.isRemoteCluster {
		oidcSecName = core.BoundedName(name+"-oidc-auth", 63)
		sec, err := corev1.NewSecret(ctx, name+"-oidc-auth", &corev1.SecretArgs{
			Metadata: &metav1.ObjectMetaArgs{
				Name:      pulumi.String(oidcSecName),
				Namespace: pulumi.String(nsState.Name),
				Labels:    labels,
			},
			Type: pulumi.String("Opaque"),
			StringData: pulumi.StringMap{
				"client-secret": authCfg.oidcClientSecret,
			},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
		if err != nil {
			return err
		}
		res.OIDCSecret = sec
		deps = append(deps, sec)
	}
	specOut := buildBrowserSecurityPolicySpec(routeName, bypassSecName, oidcSecName, authCfg, res.ExternalURL)
	pol, err := apiextensions.NewCustomResource(ctx, name+"-browser-policy", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:       pulumi.String("SecurityPolicy"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-browser", 63)),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		OtherFields: kubernetes.UntypedArgs{"spec": specOut},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	res.BrowserSecurityPolicy = pol
	return nil
}

func buildBrowserSecurityPolicySpec(
	routeName, bypassSecName, oidcSecName string,
	authCfg resolvedGatewayAuth,
	externalURL pulumi.StringOutput,
) pulumi.Output {
	return pulumi.All(
		authCfg.oidcIssuerURL,
		authCfg.oidcClientID,
		authCfg.oidcRedirectURL,
		authCfg.oidcCookieDomain,
		authCfg.bypassHeader,
		externalURL,
		authCfg.jwtIssuerURL,
		authCfg.jwtJWKSURI,
		authCfg.jwtAudiences,
	).ApplyT(func(vs []any) map[string]any {
		issuer, _ := vs[0].(string)
		clientID, _ := vs[1].(string)
		redirectURL, _ := vs[2].(string)
		cookieDomain, _ := vs[3].(string)
		bypassHdr, _ := vs[4].(string)
		extURL, _ := vs[5].(string)
		jwtIssuer, _ := vs[6].(string)
		jwtJWKS, _ := vs[7].(string)
		jwtAuds, _ := vs[8].(string)
		spec := map[string]any{
			"targetRefs": []map[string]any{
				{
					"group":       "gateway.networking.k8s.io",
					"kind":        "HTTPRoute",
					"name":        routeName,
					"sectionName": "browser",
				},
			},
		}
		if issuer != "" && oidcSecName != "" {
			spec["oidc"] = buildOIDCPolicySpec(issuer, clientID, oidcSecName, redirectURL, cookieDomain, extURL)
			return spec
		}
		if bypassSecName != "" {
			spec["apiKeyAuth"] = map[string]any{
				"credentialRefs": []map[string]any{
					{"group": "", "kind": "Secret", "name": bypassSecName},
				},
				"extractFrom": []map[string]any{
					{"headers": []string{defaultK8sStr(bypassHdr, DefaultBypassHeaderName)}},
				},
			}
			return spec
		}
		provider := map[string]any{
			"name":       "openbase-jwt",
			"issuer":     jwtIssuer,
			"remoteJWKS": map[string]any{"uri": jwtJWKS},
		}
		if auds := splitCSV(jwtAuds); len(auds) > 0 {
			provider["audiences"] = auds
		}
		spec["jwt"] = map[string]any{"providers": []map[string]any{provider}}
		return spec
	})
}

func buildOIDCPolicySpec(issuer, clientID, oidcSecName, redirectURL, cookieDomain, extURL string) map[string]any {
	oidcSpec := map[string]any{
		"provider":     map[string]any{"issuer": issuer},
		"clientID":     clientID,
		"clientSecret": map[string]any{"name": oidcSecName},
		"logoutPath":   "/oauth2/logout",
	}
	if customRedirect := strings.TrimSpace(redirectURL); customRedirect != "" {
		oidcSpec["redirectURL"] = customRedirect
	} else if extURL != "" {
		oidcSpec["redirectURL"] = strings.TrimRight(extURL, "/") + "/oauth2/callback"
	}
	if domain := strings.TrimSpace(cookieDomain); domain != "" {
		oidcSpec["cookieDomain"] = domain
	}
	return oidcSpec
}

func createServiceNetworkPolicy(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec ServiceArgs,
	clusterData k8sClusterData,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	res *Service,
) error {
	if spec.Visibility != VisibilityPrivate && len(spec.AllowedProjects) == 0 {
		return nil
	}
	peers := buildIngressPeers(meta, spec, clusterData)
	np, err := networkingv1.NewNetworkPolicy(ctx, name+"-netpol", &networkingv1.NetworkPolicyArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(core.BoundedName(name+"-ingress", 63)),
			Namespace: pulumi.String(nsState.Name),
			Labels:    labels,
		},
		Spec: &networkingv1.NetworkPolicySpecArgs{
			PodSelector: &metav1.LabelSelectorArgs{
				MatchLabels: pulumi.StringMap{
					"openbase-service": pulumi.String(core.BoundedName(name, 63)),
				},
			},
			PolicyTypes: pulumi.ToStringArray([]string{"Ingress"}),
			Ingress: networkingv1.NetworkPolicyIngressRuleArray{
				&networkingv1.NetworkPolicyIngressRuleArgs{From: peers},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
	if err != nil {
		return err
	}
	res.NetworkPolicy = np
	return nil
}

func buildIngressPeers(meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData) networkingv1.NetworkPolicyPeerArray {
	// Always permit same-namespace pods and Knative/Gateway system namespaces so Gateway & Activator traffic flows cleanly.
	peers := networkingv1.NetworkPolicyPeerArray{
		&networkingv1.NetworkPolicyPeerArgs{
			PodSelector: &metav1.LabelSelectorArgs{},
		},
		namespaceNamePeer("knative-serving"),
	}
	if spec.Visibility != VisibilityPrivate {
		peers = append(peers,
			namespaceNamePeer("envoy-gateway-system"),
			&networkingv1.NetworkPolicyPeerArgs{
				NamespaceSelector: &metav1.LabelSelectorArgs{
					MatchLabels: pulumi.StringMap{
						"kubernetes.io/metadata.name": nonEmptyOutputOr(clusterData.gatewayNamespace, DefaultGatewayNamespace),
					},
				},
			},
		)
	}
	for _, project := range spec.AllowedProjects {
		trimmed := strings.TrimSpace(project)
		if trimmed == "" {
			continue
		}
		peers = append(peers, allowedProjectPeers(trimmed, meta.Environment)...)
	}
	return peers
}

func namespaceNamePeer(ns string) *networkingv1.NetworkPolicyPeerArgs {
	return &networkingv1.NetworkPolicyPeerArgs{
		NamespaceSelector: &metav1.LabelSelectorArgs{
			MatchLabels: pulumi.StringMap{"kubernetes.io/metadata.name": pulumi.String(ns)},
		},
	}
}

func allowedProjectPeers(project string, env core.Environment) networkingv1.NetworkPolicyPeerArray {
	switch env {
	case core.EnvProd, core.EnvStage:
		return networkingv1.NetworkPolicyPeerArray{
			projectEnvPeer(project, map[string]string{"openbase-environment": env.String()}),
		}
	case core.EnvDev:
		return networkingv1.NetworkPolicyPeerArray{
			projectEnvPeer(project, map[string]string{"openbase-environment": core.EnvDev.String()}),
			projectEnvPeer(project, map[string]string{"openbase-ephemeral": "true"}),
		}
	default:
		// Preview stacks allow peer ephemeral preview stacks (for coordinated cross-repo PR testing via WithEnv).
		return networkingv1.NetworkPolicyPeerArray{
			projectEnvPeer(project, map[string]string{"openbase-ephemeral": "true"}),
		}
	}
}

func projectEnvPeer(project string, extra map[string]string) *networkingv1.NetworkPolicyPeerArgs {
	match := pulumi.StringMap{"openbase-project": pulumi.String(project)}
	for k, v := range extra {
		match[k] = pulumi.String(v)
	}
	return &networkingv1.NetworkPolicyPeerArgs{
		NamespaceSelector: &metav1.LabelSelectorArgs{MatchLabels: match},
	}
}

func buildServiceLink(meta core.ResourceMeta, res *Service) core.LinkDescriptor {
	visOut := pulumi.String(string(res.visibility)).ToStringOutput()
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"url":         res.URL,
			"externalUrl": res.ExternalURL,
			"internalUrl": res.InternalURL,
			"hostname":    res.Hostname,
			"visibility":  visOut,
			"clusterId":   res.ClusterID,
			"namespace":   pulumi.String(res.Namespace).ToStringOutput(),
			"serviceName": pulumi.String(meta.Name).ToStringOutput(),
		},
		StackExports: map[string]pulumi.Input{
			"serviceUrl": res.URL,
		},
		Bindings: func(g core.LinkGrantContext) (core.LinkBindings, error) {
			return resolveClusterAwareServiceBindings(
				meta.Name,
				res.ClusterID,
				visOut,
				res.InternalURL,
				res.ExternalURL,
				res.URL,
				g,
			)
		},
	}
}

func resolveClusterAwareServiceBindings(
	svcName string,
	targetClusterID, targetVis, internalURL, externalURL, primaryURL pulumi.StringOutput,
	g core.LinkGrantContext,
) (core.LinkBindings, error) {
	consumerClusterID, hasConsumerCluster := g.Subject.Claims["clusterId"]
	if !hasConsumerCluster || !isK8sOutputSet(consumerClusterID) {
		resolved := pulumi.All(targetVis, primaryURL).ApplyT(func(vs []any) (string, error) {
			vis, _ := vs[0].(string)
			u, _ := vs[1].(string)
			if vis == string(VisibilityPrivate) {
				return "", fmt.Errorf("%w: %s is private and cannot be linked from outside its cluster", ErrCrossClusterPrivateLink, svcName)
			}
			return u, nil
		}).(pulumi.StringOutput)
		return core.PeerServiceBindings(svcName, resolved), nil
	}
	resolved := pulumi.All(consumerClusterID, targetClusterID, targetVis, internalURL, externalURL, primaryURL).ApplyT(func(vs []any) (string, error) {
		cID, _ := vs[0].(string)
		tID, _ := vs[1].(string)
		vis, _ := vs[2].(string)
		inURL, _ := vs[3].(string)
		extURL, _ := vs[4].(string)
		primURL, _ := vs[5].(string)
		if cID != "" && tID != "" && cID != tID {
			if vis == string(VisibilityPrivate) {
				return "", fmt.Errorf("%w: %s (cluster %q) cannot be linked from cluster %q", ErrCrossClusterPrivateLink, svcName, tID, cID)
			}
			if extURL != "" {
				return extURL, nil
			}
			return primURL, nil
		}
		if inURL != "" {
			return inURL, nil
		}
		return primURL, nil
	}).(pulumi.StringOutput)
	return core.PeerServiceBindings(svcName, resolved), nil
}

func registerServiceOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *Service) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName": pulumi.String(meta.CanonicalName),
		"namespace":     pulumi.String(res.Namespace),
		"clusterId":     res.ClusterID,
		"visibility":    pulumi.String(string(res.visibility)),
		"url":           res.URL,
		"externalUrl":   res.ExternalURL,
		"internalUrl":   res.InternalURL,
		"hostname":      res.Hostname,
	})
}

func cloneStringMap(in pulumi.StringMap) pulumi.StringMap {
	out := make(pulumi.StringMap, len(in))
	maps.Copy(out, in)
	return out
}

func splitCSV(raw string) []string {
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
