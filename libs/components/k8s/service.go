package k8s

import (
	"cmp"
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
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils"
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
	// VisibilityPrivate keeps the service strictly cluster-local with zero HTTPRoute or external Gateway exposure.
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

// ScaleConfig groups optional replica scaling and request timeout settings for a k8s.Service.
type ScaleConfig struct {
	// Min sets the minimum replica floor (defaults to 1 on dev/stage/prod and 0 on preview-*).
	Min *int
	// Max caps autoscaling replicas (defaults to 10).
	Max int
	// IdleDownSecs sets the Knative scale-to-zero retention window when Min is 0 (defaults to 300s).
	IdleDownSecs int
	// TimeoutSecs sets the Knative request/streaming timeout in seconds (defaults to 3600).
	TimeoutSecs int
}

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
	// Hostname optionally overrides the primary external Gateway hostname (e.g., "difflab.io"; defaults to core.EnvironmentDomain).
	Hostname pulumi.StringInput
	// ExtraHostnames optionally attaches additional hostnames (such as "www.difflab.io") to the service HTTPRoute alongside Hostname.
	ExtraHostnames []string
	// Scale optionally overrides replica bounds, idle scale-to-zero window, and request timeout.
	Scale *ScaleConfig
	// Resources optionally overrides container CPU/memory requests and limits (defaults to Cluster policy).
	Resources *ResourceLimits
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
	// ServiceAccountAnnotations optionally attaches cloud-agnostic annotations (for example Workload Identity or IRSA) to a dedicated ServiceAccount.
	ServiceAccountAnnotations map[string]pulumi.StringInput
	// IdentityFederations lists optional cross-cloud workload identity federation adapters translating the Kubernetes ServiceAccount into target-cloud IAM principals.
	IdentityFederations []core.IdentityBroker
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
	// ServiceAccount is the optional dedicated Kubernetes ServiceAccount created for workload identity annotations.
	ServiceAccount *corev1.ServiceAccount
	// Secret is the Kubernetes Secret storing merged secret runtime environment variables (nil when empty).
	Secret *corev1.Secret
	// KnativeService is the serving.knative.dev/v1 Service resource (nil when DisableKnative is true).
	KnativeService *apiextensions.CustomResource
	// KnativeBackend is the Envoy Gateway Backend resource routing HTTPRoute traffic to a cluster-local Knative ksvc.
	KnativeBackend *apiextensions.CustomResource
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

	// URL is the primary service endpoint (ExternalURL when externally exposed, else InternalURL).
	URL pulumi.StringOutput
	// ExternalURL is the external Gateway URL ("https://<host>" or "http://<host>"), or "" for private services.
	ExternalURL pulumi.StringOutput
	// InternalURL is the cluster-local DNS URL ("http://<name>.<namespace>.svc.cluster.local").
	InternalURL pulumi.StringOutput
	// Hostname is the resolved Gateway hostname for public/authenticated/internal services.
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

// ServiceVisibility returns the normalized Visibility mode.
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
			"url": r.URL, "externalUrl": r.ExternalURL, "internalUrl": r.InternalURL,
			"visibility": r.Visibility, "clusterId": r.ClusterID, "namespace": r.Namespace,
		},
		Bindings: func(g core.LinkGrantContext) (core.LinkBindings, error) {
			return resolveClusterAwareServiceBindings(r.Name, r.ClusterID, r.Visibility, r.InternalURL, r.ExternalURL, r.URL, g)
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
		Name: name, URL: remote.Attr("url"), ExternalURL: remote.Attr("externalUrl"),
		InternalURL: remote.Attr("internalUrl"), Visibility: remote.Attr("visibility"),
		ClusterID: remote.Attr("clusterId"), Namespace: remote.Attr("namespace"),
		remote: remote,
	}
}

// NewService provisions a Kubernetes application Service satisfying core.ServiceResource.
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error) {
	if args == nil {
		args = &ServiceArgs{}
	}
	spec, err := prepareServiceArgs(*args)
	if err != nil {
		return nil, err
	}
	clusterData := spec.Cluster.k8sClusterValues()
	res := &Service{visibility: spec.Visibility, ClusterID: clusterData.clusterID}
	meta, err := core.InitStateless(ctx, "openbase:k8s:Service", "k8s-service", res, &res.StatelessMeta, core.StatelessSpec{
		Name: name, Project: spec.ProjectName, Repo: spec.Repo,
		Environment: spec.Environment, Kind: spec.Kind, Links: spec.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := checkClusterProjectAllowed(meta.Project, clusterData); err != nil {
		return nil, err
	}
	clusterData.clusterID = enforceRemoteClusterProjectAllowed(meta.Project, clusterData, clusterData.clusterID)
	authCfg, err := resolveServiceGatewayAuth(meta, spec, clusterData)
	if err != nil {
		return nil, err
	}
	prov, err := resolveClusterProvider(ctx, clusterData)
	if err != nil {
		return nil, err
	}
	nsState, err := ensureStackNamespace(ctx, prov, clusterData, meta, spec.ExtraLabels)
	if err != nil {
		return nil, err
	}
	res.Provider, res.Namespace, res.NamespaceResource, res.LimitRange = prov, nsState.Name, nsState.Namespace, nsState.LimitRange
	configureServiceURLs(name, meta, spec, clusterData, res)

	labels := canonicalK8sLabels(meta, spec.ExtraLabels)
	labels["app.kubernetes.io/name"] = pulumi.String(core.BoundedName(name, 63))
	labels["openbase-service"] = pulumi.String(core.BoundedName(name, 63))

	// 1. Resolve ServiceAccount (optional dedicated SA when workload identity annotations are set).
	saName := pulumi.String(nsState.ServiceAccountName).ToStringOutput()
	workloadDeps := []pulumi.Resource{nsState.Namespace, nsState.LimitRange}
	switch {
	case spec.ServiceAccount != nil:
		saName = spec.ServiceAccount.ToStringOutput()
	case len(spec.ServiceAccountAnnotations) > 0:
		dedicatedName := core.BoundedName(name+"-sa", 63)
		sa, err := corev1.NewServiceAccount(ctx, name+"-sa", &corev1.ServiceAccountArgs{
			Metadata: &metav1.ObjectMetaArgs{
				Name: pulumi.String(dedicatedName), Namespace: pulumi.String(nsState.Name),
				Labels: labels, Annotations: toStringMap(spec.ServiceAccountAnnotations),
			},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
		if err != nil {
			return nil, err
		}
		res.ServiceAccount = sa
		saName = pulumi.String(dedicatedName).ToStringOutput()
		workloadDeps = append(workloadDeps, sa)
	default:
		workloadDeps = append(workloadDeps, nsState.ServiceAccount)
	}

	// 2. Resolve Links and create optional Opaque Secret for merged secret runtime env vars.
	plainEnv, secretEnv, err := resolveServiceLinks(ctx, meta, clusterData, nsState.Name, saName, spec)
	if err != nil {
		return nil, err
	}
	res.ResolvedEnv, res.ResolvedSecrets = plainEnv, secretEnv
	var envSecretName string
	if len(secretEnv) > 0 {
		envSecretName = core.BoundedName(name+"-env-secrets", 63)
		sec, err := corev1.NewSecret(ctx, name+"-env-secrets", &corev1.SecretArgs{
			Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(envSecretName), Namespace: pulumi.String(nsState.Name), Labels: labels},
			Type:       pulumi.String("Opaque"),
			StringData: toStringMap(secretEnv),
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
		if err != nil {
			return nil, err
		}
		res.Secret = sec
		workloadDeps = append(workloadDeps, sec)
	}

	// 3. Provision workload: cluster-local Knative Service (default) or apps/v1 Deployment + ClusterIP Service.
	minScale := resolveMinScale(meta, spec)
	if !spec.DisableKnative {
		ksvcLabels := maps.Clone(labels)
		ksvcLabels["networking.knative.dev/visibility"] = pulumi.String("cluster-local")
		ksvc, err := apiextensions.NewCustomResource(ctx, name+"-ksvc", &apiextensions.CustomResourceArgs{
			ApiVersion:  pulumi.String("serving.knative.dev/v1"),
			Kind:        pulumi.String("Service"),
			Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(name), Namespace: pulumi.String(nsState.Name), Labels: ksvcLabels},
			OtherFields: kubernetes.UntypedArgs{"spec": buildKnativeSpec(name, spec, clusterData, labels, saName, envSecretName, plainEnv, minScale)},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(workloadDeps))
		if err != nil {
			return nil, err
		}
		res.KnativeService = ksvc
	} else {
		selector := pulumi.StringMap{
			"app.kubernetes.io/name": pulumi.String(core.BoundedName(name, 63)),
			"openbase-service":       pulumi.String(core.BoundedName(name, 63)),
		}
		dep, err := appsv1.NewDeployment(ctx, name+"-deploy", &appsv1.DeploymentArgs{
			Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(name), Namespace: pulumi.String(nsState.Name), Labels: labels},
			Spec: &appsv1.DeploymentSpecArgs{
				Replicas: pulumi.Int(minScale),
				Selector: &metav1.LabelSelectorArgs{MatchLabels: selector},
				Template: &corev1.PodTemplateSpecArgs{
					Metadata: &metav1.ObjectMetaArgs{Labels: labels},
					Spec: &corev1.PodSpecArgs{
						ServiceAccountName:            saName,
						TerminationGracePeriodSeconds: pulumi.Int(cmp.Or(spec.TerminationGracePeriodSecs, 30)),
						Containers:                    corev1.ContainerArray{buildTypedContainer(name, spec, clusterData, envSecretName, plainEnv)},
					},
				},
			},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(workloadDeps))
		if err != nil {
			return nil, err
		}
		res.Deployment = dep

		appProto := "http"
		if spec.Protocol == ProtocolH2C {
			appProto = "kubernetes.io/h2c"
		}
		k8sSvc, err := corev1.NewService(ctx, name+"-svc", &corev1.ServiceArgs{
			Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(name), Namespace: pulumi.String(nsState.Name), Labels: labels},
			Spec: &corev1.ServiceSpecArgs{
				Type:     pulumi.String("ClusterIP"),
				Selector: selector,
				Ports: corev1.ServicePortArray{
					&corev1.ServicePortArgs{Name: pulumi.String(spec.Protocol), Port: pulumi.Int(80), TargetPort: pulumi.Int(spec.Port), AppProtocol: pulumi.String(appProto)},
				},
			},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{dep}))
		if err != nil {
			return nil, err
		}
		res.K8sService = k8sSvc
	}

	// 4. Provision external Gateway API HTTPRoute and Envoy SecurityPolicies (skipped for VisibilityPrivate).
	if spec.Visibility != VisibilityPrivate {
		if err := createGatewayRouting(ctx, name, spec, clusterData, authCfg, prov, nsState, labels, res); err != nil {
			return nil, err
		}
	}

	// 5. Publish cross-stack Links and register Pulumi outputs.
	res.PublishLink(ctx, buildServiceLink(meta, res))
	if err := ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName": pulumi.String(meta.CanonicalName),
		"namespace":     pulumi.String(res.Namespace),
		"clusterId":     res.ClusterID,
		"visibility":    pulumi.String(string(res.visibility)),
		"url":           res.URL,
		"externalUrl":   res.ExternalURL,
		"internalUrl":   res.InternalURL,
		"hostname":      res.Hostname,
	}); err != nil {
		return nil, err
	}
	return res, nil
}

// Private helpers ------------------------------------------------------------

func createGatewayRouting(
	ctx *pulumi.Context,
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	res *Service,
) error {
	routeName := core.BoundedName(name+"-route", 63)
	gwName := clusterData.publicGatewayName
	if spec.Visibility == VisibilityInternal {
		gwName = clusterData.internalGatewayName
	}
	gwNS := goutils.NonEmptyStringOutput(clusterData.gatewayNamespace, DefaultGatewayNamespace)

	var routeDeps []pulumi.Resource
	if res.KnativeService != nil {
		backendSpec := map[string]any{
			"endpoints": []map[string]any{{"fqdn": map[string]any{"hostname": fmt.Sprintf("%s.%s.svc.cluster.local", name, nsState.Name), "port": 80}}},
		}
		if spec.Protocol == ProtocolH2C {
			backendSpec["appProtocols"] = []string{"gateway.envoyproxy.io/h2c"}
		}
		backend, err := apiextensions.NewCustomResource(ctx, name+"-knative-backend", &apiextensions.CustomResourceArgs{
			ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
			Kind:        pulumi.String("Backend"),
			Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(core.BoundedName(name+"-knative", 63)), Namespace: pulumi.String(nsState.Name), Labels: labels},
			OtherFields: kubernetes.UntypedArgs{"spec": backendSpec},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{res.KnativeService}))
		if err != nil {
			return err
		}
		res.KnativeBackend = backend
		routeDeps = []pulumi.Resource{res.KnativeService, backend}
	} else if res.K8sService != nil {
		routeDeps = []pulumi.Resource{res.K8sService}
	}

	route, err := apiextensions.NewCustomResource(ctx, name+"-httproute", &apiextensions.CustomResourceArgs{
		ApiVersion:  pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:        pulumi.String("HTTPRoute"),
		Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(routeName), Namespace: pulumi.String(nsState.Name), Labels: labels},
		OtherFields: kubernetes.UntypedArgs{"spec": buildHTTPRouteSpec(gwName, gwNS, res.Hostname, spec.ExtraHostnames, buildHTTPRouteRules(name, nsState.Name, spec, authCfg))},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(routeDeps))
	if err != nil {
		return err
	}
	res.HTTPRoute = route
	if !authCfg.active {
		return nil
	}

	needBypass, needBrowser := authCfg.policyFlags()
	var bypassSecName string
	browserDeps := []pulumi.Resource{route}
	if needBypass {
		bypassSecName = core.BoundedName(name+"-bypass-auth", 63)
		bypassSec, err := corev1.NewSecret(ctx, name+"-bypass-auth", &corev1.SecretArgs{
			Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(bypassSecName), Namespace: pulumi.String(nsState.Name), Labels: labels},
			Type:       pulumi.String("Opaque"),
			StringData: pulumi.StringMap{"openbase-bypass": authCfg.bypassSecret},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
		if err != nil {
			return err
		}
		res.BypassSecret = bypassSec
		browserDeps = append(browserDeps, bypassSec)

		bypassSpec := authCfg.bypassHeader.ApplyT(func(hdr string) map[string]any {
			return map[string]any{"targetRefs": routeSectionTarget(routeName, "bypass"), "apiKeyAuth": apiKeyAuthSpec(bypassSecName, hdr)}
		})
		pol, err := apiextensions.NewCustomResource(ctx, name+"-bypass-policy", &apiextensions.CustomResourceArgs{
			ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
			Kind:        pulumi.String("SecurityPolicy"),
			Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(core.BoundedName(name+"-bypass", 63)), Namespace: pulumi.String(nsState.Name), Labels: labels},
			OtherFields: kubernetes.UntypedArgs{"spec": bypassSpec},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{route, bypassSec}))
		if err != nil {
			return err
		}
		res.BypassSecurityPolicy = pol
	}

	if err := createJWTSecurityPolicy(ctx, name, routeName, authCfg, prov, nsState, labels, route, res); err != nil {
		return err
	}

	if needBrowser {
		oidcSecName := core.BoundedName(name+"-oidc-auth", 63)
		oidcSec, err := corev1.NewSecret(ctx, name+"-oidc-auth", &corev1.SecretArgs{
			Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(oidcSecName), Namespace: pulumi.String(nsState.Name), Labels: labels},
			Type:       pulumi.String("Opaque"),
			StringData: pulumi.StringMap{"client-secret": authCfg.oidcClientSecret},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{nsState.Namespace}))
		if err != nil {
			return err
		}
		res.OIDCSecret = oidcSec
		pol, err := apiextensions.NewCustomResource(ctx, name+"-browser-policy", &apiextensions.CustomResourceArgs{
			ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
			Kind:        pulumi.String("SecurityPolicy"),
			Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(core.BoundedName(name+"-browser", 63)), Namespace: pulumi.String(nsState.Name), Labels: labels},
			OtherFields: kubernetes.UntypedArgs{"spec": buildBrowserPolicySpec(routeName, bypassSecName, oidcSecName, authCfg, res.ExternalURL)},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn(append(browserDeps, oidcSec)))
		if err != nil {
			return err
		}
		res.BrowserSecurityPolicy = pol
	}
	return nil
}

type resolvedGatewayAuth struct {
	active, isRemoteCluster                             bool
	hasBypassStatic, hasOIDCStatic, hasJWTStatic        bool
	bypassHeader, bypassSecret                          pulumi.StringOutput
	oidcIssuerURL, oidcClientID, oidcClientSecret       pulumi.StringOutput
	oidcRedirectURL, oidcCookieDomain                   pulumi.StringOutput
	jwtIssuerURL, jwtJWKSURI, jwtAudiences, publicPaths pulumi.StringOutput
}

func prepareServiceArgs(spec ServiceArgs) (ServiceArgs, error) {
	if spec.Cluster == nil {
		return ServiceArgs{}, ErrClusterRequired
	}
	if spec.Image == nil {
		return ServiceArgs{}, ErrImageRequired
	}
	vis, err := core.ParseVisibility(spec.Visibility)
	if err != nil {
		return ServiceArgs{}, err
	}
	proto := cmp.Or(strings.ToLower(strings.TrimSpace(spec.Protocol)), ProtocolHTTP)
	if proto != ProtocolHTTP && proto != ProtocolH2C {
		return ServiceArgs{}, fmt.Errorf("%w: %q", ErrInvalidProtocol, spec.Protocol)
	}
	spec.Visibility, spec.Protocol = vis, proto
	if spec.Port <= 0 {
		spec.Port = 8080
	}
	var scale ScaleConfig
	if spec.Scale != nil {
		scale = *spec.Scale
	}
	scale.Max = cmp.Or(scale.Max, 10)
	scale.IdleDownSecs = cmp.Or(scale.IdleDownSecs, 300)
	scale.TimeoutSecs = cmp.Or(scale.TimeoutSecs, 3600)
	spec.Scale = &scale
	spec.HealthPath = cmp.Or(spec.HealthPath, "/healthz")
	spec.ReadyPath = cmp.Or(spec.ReadyPath, "/readyz")
	return spec, nil
}

func resolveMinScale(meta core.ResourceMeta, spec ServiceArgs) int {
	if spec.Scale.Min != nil {
		return *spec.Scale.Min
	}
	if meta.Environment.IsPreview() {
		return 0
	}
	return 1
}

func resolveServiceLinks(
	ctx *pulumi.Context,
	meta core.ResourceMeta,
	clusterData k8sClusterData,
	nsName string,
	saName pulumi.StringOutput,
	spec ServiceArgs,
) (map[string]pulumi.StringOutput, map[string]pulumi.StringOutput, error) {
	resolved, err := core.ResolveLinks(core.LinkGrantContext{
		Ctx: ctx, ConsumerName: meta.CanonicalName, ConsumerMeta: meta, Environment: meta.Environment,
		Subject: core.Subject{
			Provider: "k8s", NativeID: saName,
			Claims: map[string]pulumi.StringOutput{
				"clusterId": clusterData.clusterID, "namespace": pulumi.String(nsName).ToStringOutput(), "serviceAccount": saName,
			},
		},
		Brokers: spec.IdentityFederations,
	}, spec.Links)
	if err != nil {
		return nil, nil, err
	}
	plainEnv, secretEnv := core.MergeLinkBindings(resolved.Bindings, spec.Env, spec.Secrets)
	return plainEnv, secretEnv, nil
}

func resolveServiceGatewayAuth(meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData) (resolvedGatewayAuth, error) {
	hasExplicit := spec.Auth != nil && ((spec.Auth.OIDC != nil && spec.Auth.OIDC.IssuerURL != nil) ||
		(spec.Auth.JWT != nil && spec.Auth.JWT.IssuerURL != nil) ||
		(spec.Auth.Bypass != nil && spec.Auth.Bypass.Secret != nil))
	if spec.Visibility == VisibilityAuthenticated {
		if !hasExplicit {
			return resolvedGatewayAuth{}, ErrAuthRequired
		}
		empty := pulumi.String("").ToStringOutput()
		out := resolvedGatewayAuth{
			active: true, bypassHeader: pulumi.String(DefaultBypassHeaderName).ToStringOutput(),
			bypassSecret: empty, oidcIssuerURL: empty, oidcClientID: empty, oidcClientSecret: empty,
			oidcRedirectURL: empty, oidcCookieDomain: empty, jwtIssuerURL: empty, jwtJWKSURI: empty, jwtAudiences: empty, publicPaths: empty,
		}
		applyAuthConfig(&out, spec.Auth)
		return out, nil
	}
	needsInternal := spec.Visibility == VisibilityInternal ||
		(spec.Visibility == VisibilityPublic && meta.Environment.IsPreview() && (spec.ProtectPreviews == nil || *spec.ProtectPreviews))
	if !needsInternal {
		return resolvedGatewayAuth{}, nil
	}
	if !hasExplicit && clusterData.hasInternalAuthKnown && !clusterData.hasInternalAuth {
		if spec.Visibility == VisibilityInternal {
			return resolvedGatewayAuth{}, ErrInternalAuthRequired
		}
		return resolvedGatewayAuth{}, nil
	}
	out := resolvedGatewayAuth{
		active: true, isRemoteCluster: !clusterData.hasInternalAuthKnown,
		bypassHeader: goutils.NonEmptyStringOutput(clusterData.bypassHeader, DefaultBypassHeaderName),
		bypassSecret: clusterData.bypassSecret, oidcIssuerURL: clusterData.oidcIssuerURL, oidcClientID: clusterData.oidcClientID,
		oidcClientSecret: clusterData.oidcClientSecret, oidcRedirectURL: clusterData.oidcRedirectURL, oidcCookieDomain: clusterData.oidcCookieDomain,
		jwtIssuerURL: clusterData.jwtIssuerURL, jwtJWKSURI: clusterData.jwtJWKSURI, jwtAudiences: clusterData.jwtAudiences,
		publicPaths:     clusterData.publicPaths,
		hasBypassStatic: clusterData.local != nil && clusterData.hasInternalAuth,
		hasOIDCStatic:   clusterData.local != nil && clusterData.local.hasOIDCAuth,
		hasJWTStatic:    clusterData.local != nil && clusterData.local.hasJWTAuth,
	}
	applyAuthConfig(&out, spec.Auth)
	if spec.Visibility == VisibilityInternal && !hasExplicit && !clusterData.hasInternalAuthKnown {
		out.bypassSecret = pulumi.All(clusterData.hasInternalAuthOut, out.bypassSecret).ApplyT(func(vs []any) (string, error) {
			ok, _ := vs[0].(bool)
			val, _ := vs[1].(string)
			if !ok && val == "" {
				return "", ErrInternalAuthRequired
			}
			return val, nil
		}).(pulumi.StringOutput)
	}
	return out, nil
}

func applyAuthConfig(out *resolvedGatewayAuth, cfg *AuthConfig) {
	if cfg == nil {
		return
	}
	if cfg.Bypass != nil {
		if cfg.Bypass.HeaderName != "" {
			out.bypassHeader = pulumi.String(cfg.Bypass.HeaderName).ToStringOutput()
		}
		if cfg.Bypass.Secret != nil {
			out.bypassSecret = goutils.SecretStringOutput(cfg.Bypass.Secret.ToStringOutput())
			out.hasBypassStatic = true
		}
	}
	if oidc := cfg.OIDC; oidc != nil {
		if oidc.IssuerURL != nil {
			out.oidcIssuerURL = oidc.IssuerURL.ToStringOutput()
			out.hasOIDCStatic = true
		}
		if oidc.ClientID != nil {
			out.oidcClientID = oidc.ClientID.ToStringOutput()
		}
		if oidc.ClientSecret != nil {
			out.oidcClientSecret = goutils.SecretStringOutput(oidc.ClientSecret.ToStringOutput())
		}
		if oidc.RedirectURL != nil {
			out.oidcRedirectURL = oidc.RedirectURL.ToStringOutput()
		}
		if oidc.CookieDomain != nil {
			out.oidcCookieDomain = oidc.CookieDomain.ToStringOutput()
		}
	}
	if jwt := cfg.JWT; jwt != nil {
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
	if len(cfg.PublicPaths) > 0 {
		out.publicPaths = mergeCSVOutputs(out.publicPaths, cfg.PublicPaths)
	}
}

func mergeCSVOutputs(base pulumi.StringOutput, extra []string) pulumi.StringOutput {
	if !goutils.IsStringOutputSet(base) {
		return pulumi.String(strings.Join(extra, ",")).ToStringOutput()
	}
	return base.ApplyT(func(s string) string {
		seen := map[string]bool{}
		var parts []string
		for _, item := range append(goutils.SplitCSV(s), extra...) {
			if !seen[item] {
				seen[item] = true
				parts = append(parts, item)
			}
		}
		return strings.Join(parts, ",")
	}).(pulumi.StringOutput)
}

func buildKnativeSpec(
	name string,
	spec ServiceArgs,
	clusterData k8sClusterData,
	labels pulumi.StringMap,
	saName pulumi.StringOutput,
	secretName string,
	plainEnv map[string]pulumi.StringOutput,
	minScale int,
) map[string]any {
	podAnnotations := map[string]string{
		"autoscaling.knative.dev/min-scale": strconv.Itoa(minScale),
		"autoscaling.knative.dev/max-scale": strconv.Itoa(spec.Scale.Max),
	}
	if minScale == 0 {
		podAnnotations["autoscaling.knative.dev/scale-to-zero-pod-retention-period"] = fmt.Sprintf("%ds", spec.Scale.IdleDownSecs)
	}
	podSpec := map[string]any{
		"serviceAccountName": saName,
		"timeoutSeconds":     spec.Scale.TimeoutSecs,
		"containers":         []any{buildKnativeContainer(name, spec, clusterData, secretName, plainEnv)},
	}
	if spec.TerminationGracePeriodSecs > 0 {
		podSpec["terminationGracePeriodSeconds"] = spec.TerminationGracePeriodSecs
	}
	return map[string]any{
		"template": map[string]any{
			"metadata": map[string]any{"labels": labels, "annotations": podAnnotations},
			"spec":     podSpec,
		},
	}
}

func buildKnativeContainer(name string, spec ServiceArgs, clusterData k8sClusterData, secretName string, plainEnv map[string]pulumi.StringOutput) map[string]any {
	portName := "http1"
	if spec.Protocol == ProtocolH2C {
		portName = ProtocolH2C
	}
	r := resolveContainerResources(spec.Resources, clusterData)
	container := map[string]any{
		"name":  core.BoundedName(name, 63),
		"image": spec.Image,
		"ports": []map[string]any{{"name": portName, "containerPort": spec.Port}},
		"resources": map[string]any{
			"requests": map[string]any{"cpu": r.cpuReq, "memory": r.memReq},
			"limits":   map[string]any{"cpu": r.cpuLim, "memory": r.memLim},
		},
	}
	if len(spec.Command) > 0 {
		container["command"] = spec.Command
	}
	if len(spec.ContainerArgs) > 0 {
		container["args"] = spec.ContainerArgs
	}
	if keys := sortedKeys(plainEnv); len(keys) > 0 {
		envList := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			envList = append(envList, map[string]any{"name": k, "value": plainEnv[k]})
		}
		container["env"] = envList
	}
	if secretName != "" {
		container["envFrom"] = []map[string]any{{"secretRef": map[string]any{"name": secretName}}}
	}
	if spec.ReadyPath != "-" {
		container["readinessProbe"] = map[string]any{"httpGet": map[string]any{"path": spec.ReadyPath, "port": spec.Port}}
	}
	if spec.HealthPath != "-" {
		container["livenessProbe"] = map[string]any{"httpGet": map[string]any{"path": spec.HealthPath, "port": spec.Port}}
	}
	return container
}

func buildTypedContainer(name string, spec ServiceArgs, clusterData k8sClusterData, secretName string, plainEnv map[string]pulumi.StringOutput) *corev1.ContainerArgs {
	r := resolveContainerResources(spec.Resources, clusterData)
	envVars := make(corev1.EnvVarArray, 0, len(plainEnv))
	for _, k := range sortedKeys(plainEnv) {
		envVars = append(envVars, &corev1.EnvVarArgs{Name: pulumi.String(k), Value: plainEnv[k]})
	}
	c := &corev1.ContainerArgs{
		Name:  pulumi.String(core.BoundedName(name, 63)),
		Image: spec.Image,
		Ports: corev1.ContainerPortArray{&corev1.ContainerPortArgs{ContainerPort: pulumi.Int(spec.Port)}},
		Resources: &corev1.ResourceRequirementsArgs{
			Requests: pulumi.StringMap{"cpu": r.cpuReq, "memory": r.memReq},
			Limits:   pulumi.StringMap{"cpu": r.cpuLim, "memory": r.memLim},
		},
		Env: envVars,
	}
	if len(spec.Command) > 0 {
		c.Command = pulumi.ToStringArray(spec.Command)
	}
	if len(spec.ContainerArgs) > 0 {
		c.Args = pulumi.ToStringArray(spec.ContainerArgs)
	}
	if secretName != "" {
		c.EnvFrom = corev1.EnvFromSourceArray{&corev1.EnvFromSourceArgs{SecretRef: &corev1.SecretEnvSourceArgs{Name: pulumi.String(secretName)}}}
	}
	if spec.ReadyPath != "-" {
		c.ReadinessProbe = &corev1.ProbeArgs{HttpGet: &corev1.HTTPGetActionArgs{Path: pulumi.String(spec.ReadyPath), Port: pulumi.Int(spec.Port)}}
	}
	if spec.HealthPath != "-" {
		c.LivenessProbe = &corev1.ProbeArgs{HttpGet: &corev1.HTTPGetActionArgs{Path: pulumi.String(spec.HealthPath), Port: pulumi.Int(spec.Port)}}
	}
	return c
}

func configureServiceURLs(name string, meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData, res *Service) {
	res.InternalURL = pulumi.Sprintf("http://%s.%s.svc.cluster.local", name, res.Namespace)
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
		if tlsSecret != "" {
			return "https://" + h
		}
		return "http://" + h
	}).(pulumi.StringOutput)
	res.URL = pulumi.All(res.ExternalURL, res.InternalURL).ApplyT(func(vs []any) string {
		ext, _ := vs[0].(string)
		internal, _ := vs[1].(string)
		return cmp.Or(ext, internal)
	}).(pulumi.StringOutput)
}

func resolveServiceHostname(name string, meta core.ResourceMeta, spec ServiceArgs, clusterData k8sClusterData) pulumi.StringOutput {
	if spec.Hostname != nil {
		return normalizedDomainOutput(spec.Hostname)
	}
	domainOut := clusterData.baseDomain
	if spec.Visibility == VisibilityInternal {
		domainOut = clusterData.internalBaseDomain
	}
	if !goutils.IsStringOutputSet(domainOut) {
		return pulumi.String("").ToStringOutput()
	}
	return domainOut.ApplyT(func(base string) (string, error) {
		if base == "" {
			return "", nil
		}
		return core.EnvironmentDomain(meta.Project, meta.Environment, name, base)
	}).(pulumi.StringOutput)
}

func buildHTTPRouteSpec(gwName, gwNS, host pulumi.StringOutput, extraHostnames []string, rules pulumi.Output) pulumi.Output {
	return pulumi.All(gwName, gwNS, host, rules).ApplyT(func(vs []any) map[string]any {
		gw, _ := vs[0].(string)
		ns, _ := vs[1].(string)
		h, _ := vs[2].(string)
		out := map[string]any{
			"parentRefs": []map[string]any{{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gw, "namespace": ns}},
			"rules":      vs[3],
		}
		var hosts []string
		seen := map[string]bool{}
		addHost := func(raw string) {
			if norm := core.NormalizeDomain(raw); norm != "" && !seen[norm] {
				seen[norm] = true
				hosts = append(hosts, norm)
			}
		}
		addHost(h)
		for _, extra := range extraHostnames {
			addHost(extra)
		}
		if len(hosts) > 0 {
			out["hostnames"] = hosts
		}
		return out
	})
}

type routeBackend struct {
	refs, filters []map[string]any
}

func buildHTTPRouteRules(name, nsName string, spec ServiceArgs, authCfg resolvedGatewayAuth) pulumi.Output {
	backend := routeBackend{refs: []map[string]any{{"name": name, "port": 80}}}
	if !spec.DisableKnative {
		backend = routeBackend{
			refs:    []map[string]any{{"group": "gateway.envoyproxy.io", "kind": "Backend", "name": core.BoundedName(name+"-knative", 63)}},
			filters: []map[string]any{{"type": "URLRewrite", "urlRewrite": map[string]any{"hostname": fmt.Sprintf("%s.%s.svc.cluster.local", name, nsName)}}},
		}
	}
	if !authCfg.active {
		return pulumi.ToOutput([]map[string]any{
			newHTTPRouteRule("default", []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}, backend),
		})
	}
	hasBypassOut := goutils.UnsecretStringOutput(authCfg.bypassSecret).ApplyT(func(s string) bool {
		return strings.TrimSpace(s) != ""
	}).(pulumi.BoolOutput)
	needsBrowser := authCfg.hasOIDCStatic || authCfg.isRemoteCluster
	return pulumi.All(authCfg.bypassHeader, hasBypassOut, authCfg.jwtIssuerURL, authCfg.publicPaths).ApplyT(func(vs []any) []map[string]any {
		header, _ := vs[0].(string)
		hasBypass, _ := vs[1].(bool)
		jwtIssuer, _ := vs[2].(string)
		pubPathsCSV, _ := vs[3].(string)
		return assembleAuthHTTPRouteRules(backend, header, hasBypass, jwtIssuer != "", needsBrowser, goutils.SplitCSV(pubPathsCSV))
	})
}

func assembleAuthHTTPRouteRules(backend routeBackend, header string, hasBypass, hasJWT, needsBrowser bool, pubPaths []string) []map[string]any {
	var rules []map[string]any
	for i, p := range pubPaths {
		rules = append(rules, newHTTPRouteRule(fmt.Sprintf("public-%d", i), []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": p}}}, backend))
	}
	catchAll := []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}
	if !needsBrowser && hasBypass && !hasJWT {
		return append(rules, newHTTPRouteRule("bypass", catchAll, backend))
	}
	if hasBypass {
		rules = append(rules, newHTTPRouteRule("bypass", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": goutils.DefaultString(header, DefaultBypassHeaderName), "value": ".+"}},
		}}, backend))
	}
	if !needsBrowser {
		return append(rules, newHTTPRouteRule("jwt", catchAll, backend))
	}
	if hasJWT {
		rules = append(rules, newHTTPRouteRule("jwt", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": "Authorization", "value": "^Bearer .+$"}},
		}}, backend))
	}
	return append(rules, newHTTPRouteRule("browser", catchAll, backend))
}

func newHTTPRouteRule(ruleName string, matches []map[string]any, backend routeBackend) map[string]any {
	rule := map[string]any{"name": ruleName, "matches": matches, "backendRefs": backend.refs}
	if len(backend.filters) > 0 {
		rule["filters"] = backend.filters
	}
	return rule
}

func createJWTSecurityPolicy(
	ctx *pulumi.Context,
	name, routeName string,
	authCfg resolvedGatewayAuth,
	prov *kubernetes.Provider,
	nsState *stackNamespaceState,
	labels pulumi.StringMap,
	route *apiextensions.CustomResource,
	res *Service,
) error {
	apply := func() error {
		specOut := pulumi.All(authCfg.jwtIssuerURL, authCfg.jwtJWKSURI, authCfg.jwtAudiences).ApplyT(func(vs []any) map[string]any {
			issuer, _ := vs[0].(string)
			jwksURI, _ := vs[1].(string)
			audCSV, _ := vs[2].(string)
			return map[string]any{"targetRefs": routeSectionTarget(routeName, "jwt"), "jwt": jwtProviderSpec(issuer, jwksURI, audCSV)}
		})
		pol, err := apiextensions.NewCustomResource(ctx, name+"-jwt-policy", &apiextensions.CustomResourceArgs{
			ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
			Kind:        pulumi.String("SecurityPolicy"),
			Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(core.BoundedName(name+"-jwt", 63)), Namespace: pulumi.String(nsState.Name), Labels: labels},
			OtherFields: kubernetes.UntypedArgs{"spec": specOut},
		}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{route}))
		if err != nil {
			return err
		}
		res.JWTSecurityPolicy = pol
		return nil
	}
	if authCfg.hasJWTStatic {
		return apply()
	}
	if authCfg.isRemoteCluster && goutils.IsStringOutputSet(authCfg.jwtIssuerURL) {
		authCfg.jwtIssuerURL.ApplyT(func(issuer string) (string, error) {
			if strings.TrimSpace(issuer) == "" {
				return "", nil
			}
			return issuer, apply()
		})
	}
	return nil
}

func buildBrowserPolicySpec(routeName, bypassSecName, oidcSecName string, authCfg resolvedGatewayAuth, externalURL pulumi.StringOutput) pulumi.Output {
	return pulumi.All(
		authCfg.oidcIssuerURL, authCfg.oidcClientID, authCfg.oidcRedirectURL, authCfg.oidcCookieDomain,
		authCfg.bypassHeader, externalURL, authCfg.jwtIssuerURL, authCfg.jwtJWKSURI, authCfg.jwtAudiences,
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
		spec := map[string]any{"targetRefs": routeSectionTarget(routeName, "browser")}
		if issuer != "" {
			oidcSpec := map[string]any{
				"provider":     map[string]any{"issuer": issuer},
				"clientID":     clientID,
				"clientSecret": map[string]any{"name": oidcSecName},
				"logoutPath":   "/oauth2/logout",
			}
			if custom := strings.TrimSpace(redirectURL); custom != "" {
				oidcSpec["redirectURL"] = custom
			} else if extURL != "" {
				oidcSpec["redirectURL"] = strings.TrimRight(extURL, "/") + "/oauth2/callback"
			}
			if domain := strings.TrimSpace(cookieDomain); domain != "" {
				oidcSpec["cookieDomain"] = domain
			}
			spec["oidc"] = oidcSpec
			return spec
		}
		if bypassSecName != "" {
			spec["apiKeyAuth"] = apiKeyAuthSpec(bypassSecName, bypassHdr)
			return spec
		}
		spec["jwt"] = jwtProviderSpec(jwtIssuer, jwtJWKS, jwtAuds)
		return spec
	})
}

func routeSectionTarget(routeName, section string) []map[string]any {
	return []map[string]any{{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": routeName, "sectionName": section}}
}

func apiKeyAuthSpec(secretName, header string) map[string]any {
	return map[string]any{
		"credentialRefs": []map[string]any{{"group": "", "kind": "Secret", "name": secretName}},
		"extractFrom":    []map[string]any{{"headers": []string{goutils.DefaultString(header, DefaultBypassHeaderName)}}},
	}
}

func jwtProviderSpec(issuer, jwksURI, audCSV string) map[string]any {
	provider := map[string]any{"name": "openbase-jwt", "issuer": issuer, "remoteJWKS": map[string]any{"uri": jwksURI}}
	if auds := goutils.SplitCSV(audCSV); len(auds) > 0 {
		provider["audiences"] = auds
	}
	return map[string]any{"providers": []map[string]any{provider}}
}

func buildServiceLink(meta core.ResourceMeta, res *Service) core.LinkDescriptor {
	visOut := pulumi.String(string(res.visibility)).ToStringOutput()
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"url": res.URL, "externalUrl": res.ExternalURL, "internalUrl": res.InternalURL,
			"hostname": res.Hostname, "visibility": visOut, "clusterId": res.ClusterID,
			"namespace": pulumi.String(res.Namespace).ToStringOutput(), "serviceName": pulumi.String(meta.Name).ToStringOutput(),
		},
		StackExports: map[string]pulumi.Input{"serviceUrl": res.URL},
		Bindings: func(g core.LinkGrantContext) (core.LinkBindings, error) {
			return resolveClusterAwareServiceBindings(meta.Name, res.ClusterID, visOut, res.InternalURL, res.ExternalURL, res.URL, g)
		},
	}
}

func resolveClusterAwareServiceBindings(
	svcName string,
	targetClusterID, targetVis, internalURL, externalURL, primaryURL pulumi.StringOutput,
	g core.LinkGrantContext,
) (core.LinkBindings, error) {
	consumerClusterID, hasConsumerCluster := g.Subject.Claims["clusterId"]
	if !hasConsumerCluster || !goutils.IsStringOutputSet(consumerClusterID) {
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
			return cmp.Or(extURL, primURL), nil
		}
		return cmp.Or(inURL, primURL), nil
	}).(pulumi.StringOutput)
	return core.PeerServiceBindings(svcName, resolved), nil
}

func (a resolvedGatewayAuth) policyFlags() (needBypass, needBrowser bool) {
	if !a.active {
		return false, false
	}
	return a.hasBypassStatic || (a.isRemoteCluster && goutils.IsStringOutputSet(a.bypassSecret)),
		a.hasOIDCStatic || a.isRemoteCluster
}

func toStringMap[V pulumi.StringInput](in map[string]V) pulumi.StringMap {
	out := make(pulumi.StringMap, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
