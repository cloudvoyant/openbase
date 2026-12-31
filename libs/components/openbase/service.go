package openbase

import (
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var (
	_ core.ServiceResource = (*Service)(nil)
	_ core.Resource        = (*ServiceRef)(nil)
)

const (
	// VisibilityPublic exposes the service externally through the cluster's PublicGateway (auto-protecting preview-* unless disabled).
	VisibilityPublic = core.VisibilityPublic
	// VisibilityAuthenticated exposes the service at a public URL behind required service-level Auth.
	VisibilityAuthenticated = core.VisibilityAuthenticated
	// VisibilityInternal exposes the service strictly behind cluster or service Envoy Gateway auth.
	VisibilityInternal = core.VisibilityInternal
	// VisibilityPrivate keeps the service strictly cluster-local with zero external Gateway exposure.
	VisibilityPrivate = core.VisibilityPrivate

	// ProtocolHTTP selects HTTP/1.1 (web apps, REST APIs, SSE, WebSockets).
	ProtocolHTTP = k8s.ProtocolHTTP
	// ProtocolH2C selects HTTP/2 cleartext (gRPC, ConnectRPC).
	ProtocolH2C = k8s.ProtocolH2C
)

// ServiceArgs configures a portable OpenBase application service with automatic cluster placement and cross-provider Links brokering.
type ServiceArgs struct {
	// Cluster optionally overrides the target *openbase.ManagedCluster or *openbase.ManagedClusterRef directly (highest placement precedence).
	Cluster ManagedClusterInput
	// ClusterName optionally selects a named cluster from DefaultPlatform(ctx) without calling LookupManagedCluster manually.
	ClusterName string
	// ProjectName overrides ctx.Project() in canonical naming and OpenBase labels.
	ProjectName string
	// Repo records the source repository slug in canonical OpenBase labels.
	Repo string
	// Environment overrides ctx.Stack() when resolving the deployment tier (dev, stage, prod, preview-*).
	Environment string
	// Kind overrides the default "openbase-service" kind stored in openbaseManifest.
	Kind string
	// Image sets the OCI container image reference deployed by the service.
	Image pulumi.StringInput
	// Command optionally overrides the container entrypoint.
	Command []string
	// ContainerArgs optionally overrides the container command arguments.
	ContainerArgs []string
	// Port sets the container HTTP/h2c listening port (defaults to 8080).
	Port int
	// Protocol selects "http" (default) or "h2c" (gRPC/ConnectRPC).
	Protocol string
	// Visibility selects 4-tier exposure: VisibilityPublic (default), VisibilityAuthenticated, VisibilityInternal, or VisibilityPrivate.
	Visibility core.Visibility
	// Auth configures service-level Gateway authentication (required for VisibilityAuthenticated; overrides Cluster.InternalAuth on VisibilityInternal and preview-*).
	Auth *k8s.AuthConfig
	// ProtectPreviews controls automatic Gateway protection on preview-* public services (defaults to true).
	ProtectPreviews *bool
	// Hostname optionally overrides the primary external Gateway hostname.
	Hostname pulumi.StringInput
	// ExtraHostnames optionally attaches additional hostnames alongside Hostname.
	ExtraHostnames []string
	// Scale optionally overrides replica bounds, idle scale-to-zero window, and request timeout.
	Scale *k8s.ScaleConfig
	// Resources optionally overrides container CPU/memory requests and limits.
	Resources *k8s.ResourceLimits
	// TerminationGracePeriodSecs sets the graceful drain timeout in seconds.
	TerminationGracePeriodSecs int
	// DisableKnative renders a standard Deployment + Service instead of a Knative ksvc on Kubernetes clusters.
	DisableKnative bool
	// HealthPath optionally sets an HTTP liveness probe path.
	HealthPath string
	// ReadyPath optionally sets an HTTP readiness probe path.
	ReadyPath string
	// ServiceAccount optionally sets a pre-existing workload service account name.
	ServiceAccount pulumi.StringInput
	// ServiceAccountAnnotations optionally attaches workload identity annotations onto a dedicated ServiceAccount.
	ServiceAccountAnnotations map[string]pulumi.StringInput
	// IdentityFederations optionally overrides automatic keyless workload identity brokers resolved from the target cluster.
	IdentityFederations []core.IdentityBroker
	// Links lists upstream OpenBase resources (neon.Database, gcp.Bucket, kinde.OidcApp, openbase.SandboxPool, peer Services).
	Links []core.Resource
	// Env sets plain runtime environment variables (overrides defaults from Links).
	Env map[string]pulumi.StringInput
	// Secrets sets secret runtime environment variables (overrides defaults from Links).
	Secrets map[string]pulumi.StringInput
	// ExtraLabels appends additional labels onto managed service resources.
	ExtraLabels map[string]string
}

// Service is the provisioned portable OpenBase service handle with a K8s() escape hatch on Kubernetes clusters.
type Service struct {
	pulumi.ResourceState
	core.StatelessMeta

	// URL is the primary service endpoint (ExternalURL when externally exposed, else InternalURL).
	URL pulumi.StringOutput
	// ExternalURL is the external Gateway URL, or "" for VisibilityPrivate services.
	ExternalURL pulumi.StringOutput
	// InternalURL is the cluster-local DNS URL.
	InternalURL pulumi.StringOutput
	// Hostname is the resolved external Gateway hostname.
	Hostname pulumi.StringOutput
	// ClusterID is the owning cluster identifier recorded in openbaseManifest.
	ClusterID pulumi.StringOutput
	// Namespace is the target workload namespace.
	Namespace string
	// ResolvedEnv holds merged non-secret runtime environment variables from Links and ServiceArgs.Env.
	ResolvedEnv map[string]pulumi.StringOutput
	// ResolvedSecrets holds merged secret runtime environment variables from Links and ServiceArgs.Secrets.
	ResolvedSecrets map[string]pulumi.StringOutput

	k8sSvc     *k8s.Service
	visibility core.Visibility
}

// ServiceRef represents a linkable openbase.Service (or legacy k8s.Service) resolved from another stack via openbase.LookupEnv.
type ServiceRef struct {
	pulumi.ResourceState

	// Name is the logical service name in the referenced environment stack.
	Name string
	// URL is the primary endpoint URL read from openbaseManifest.
	URL pulumi.StringOutput
	// ExternalURL is the external Gateway URL read from openbaseManifest.
	ExternalURL pulumi.StringOutput
	// InternalURL is the cluster-local DNS URL read from openbaseManifest.
	InternalURL pulumi.StringOutput
	// Visibility is the service visibility read from openbaseManifest.
	Visibility pulumi.StringOutput
	// ClusterID is the owning cluster identifier read from openbaseManifest.
	ClusterID pulumi.StringOutput
	// Namespace is the workload namespace read from openbaseManifest.
	Namespace pulumi.StringOutput

	k8sRef *k8s.ServiceRef
}

// NewService provisions a portable OpenBase application service with automatic cluster placement and auto-brokered Links.
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error) {
	if args == nil {
		args = &ServiceArgs{}
	}
	spec := *args
	target, err := resolveTargetCluster(ctx, spec.Cluster, spec.ClusterName)
	if err != nil {
		return nil, err
	}

	brokers := spec.IdentityFederations
	if len(brokers) == 0 && len(spec.Links) > 0 {
		brokers = collectClusterBrokers(ctx, target.broker)
	}

	res := &Service{}
	meta, err := core.InitStateless(ctx, "openbase:openbase:Service", "openbase-service", res, &res.StatelessMeta, core.StatelessSpec{
		Name: name, Project: spec.ProjectName, Repo: spec.Repo,
		Environment: spec.Environment, Kind: spec.Kind, Links: spec.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}

	k8sSvc, err := k8s.NewService(ctx, name, &k8s.ServiceArgs{
		Cluster:                    target.k8sInput,
		ProjectName:                spec.ProjectName,
		Repo:                       spec.Repo,
		Environment:                spec.Environment,
		Kind:                       meta.Kind,
		Image:                      spec.Image,
		Command:                    spec.Command,
		ContainerArgs:              spec.ContainerArgs,
		Port:                       spec.Port,
		Protocol:                   spec.Protocol,
		Visibility:                 spec.Visibility,
		Auth:                       spec.Auth,
		ProtectPreviews:            spec.ProtectPreviews,
		Hostname:                   spec.Hostname,
		ExtraHostnames:             spec.ExtraHostnames,
		Scale:                      spec.Scale,
		Resources:                  spec.Resources,
		TerminationGracePeriodSecs: spec.TerminationGracePeriodSecs,
		DisableKnative:             spec.DisableKnative,
		HealthPath:                 spec.HealthPath,
		ReadyPath:                  spec.ReadyPath,
		ServiceAccount:             spec.ServiceAccount,
		ServiceAccountAnnotations:  spec.ServiceAccountAnnotations,
		IdentityFederations:        brokers,
		Links:                      spec.Links,
		Env:                        spec.Env,
		Secrets:                    spec.Secrets,
		ExtraLabels:                spec.ExtraLabels,
		SkipManifestPublish:        true,
	}, pulumi.Parent(res))
	if err != nil {
		return nil, err
	}

	res.k8sSvc = k8sSvc
	res.visibility = k8sSvc.ServiceVisibility()
	res.URL = k8sSvc.URL
	res.ExternalURL = k8sSvc.ExternalURL
	res.InternalURL = k8sSvc.InternalURL
	res.Hostname = k8sSvc.Hostname
	res.ClusterID = k8sSvc.ClusterID
	res.Namespace = k8sSvc.Namespace
	res.ResolvedEnv = k8sSvc.ResolvedEnv
	res.ResolvedSecrets = k8sSvc.ResolvedSecrets

	k8sDesc := k8sSvc.Link()
	k8sDesc.Name = meta.Name
	k8sDesc.Kind = meta.Kind
	res.PublishLink(ctx, k8sDesc)
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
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

// LookupService resolves a linkable openbase.Service (or legacy k8s.Service) by alias name from an openbase.LookupEnv ScopeRef.
func LookupService(envScope *core.ScopeRef, name string) *ServiceRef {
	if envScope == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	kRef := k8s.LookupService(envScope, name)
	return &ServiceRef{
		Name:        name,
		URL:         kRef.URL,
		ExternalURL: kRef.ExternalURL,
		InternalURL: kRef.InternalURL,
		Visibility:  kRef.Visibility,
		ClusterID:   kRef.ClusterID,
		Namespace:   kRef.Namespace,
		k8sRef:      kRef,
	}
}

// K8s returns the underlying *k8s.Service escape hatch on Kubernetes-backed clusters.
func (s *Service) K8s() *k8s.Service {
	if s == nil {
		return nil
	}
	return s.k8sSvc
}

// ServiceURL returns the primary service endpoint URL.
func (s *Service) ServiceURL() pulumi.StringOutput { return s.URL }

// ServiceVisibility returns the normalized Visibility mode.
func (s *Service) ServiceVisibility() core.Visibility { return s.visibility }

// OpenBaseMeta returns minimal metadata for the looked-up peer service.
func (r *ServiceRef) OpenBaseMeta() core.ResourceMeta {
	if r == nil {
		return core.ResourceMeta{}
	}
	return core.ResourceMeta{Name: r.Name, Kind: "openbase-service"}
}

// Link delegates cluster-aware URL binding (InternalURL on matching ClusterID, ExternalURL across clusters, fail-closed on cross-cluster private links) to k8s.ServiceRef.
func (r *ServiceRef) Link() core.LinkDescriptor {
	if r == nil || r.k8sRef == nil {
		return core.LinkDescriptor{}
	}
	desc := r.k8sRef.Link()
	desc.Kind = "openbase-service"
	return desc
}

// Private helpers ------------------------------------------------------------

func resolveTargetCluster(ctx *pulumi.Context, explicit ManagedClusterInput, clusterName string) (openbaseClusterData, error) {
	// 1. Explicit Cluster handle on ServiceArgs/SandboxPoolArgs.
	if explicit != nil {
		return explicit.openbaseClusterValues(), nil
	}

	plat, err := core.DefaultPlatform(ctx)
	if err != nil {
		return openbaseClusterData{}, err
	}

	// 2. Explicit ClusterName override on ServiceArgs/SandboxPoolArgs.
	if trimmed := strings.TrimSpace(clusterName); trimmed != "" {
		return LookupManagedCluster(plat, trimmed).openbaseClusterValues(), nil
	}

	// 3. Check infra/shared for openbase.Project DefaultCluster pin (skip on shared/platform stacks).
	if !strings.EqualFold(ctx.Stack(), string(core.EnvShared)) && !strings.EqualFold(ctx.Stack(), "platform") {
		if shared, sErr := core.DefaultShared(ctx); sErr == nil && shared != nil {
			pinned := LookupProject(shared).DefaultCluster
			if pulumix.IsSet(pinned) {
				return lookupDynamicCluster(plat, pinned).openbaseClusterValues(), nil
			}
		}
	}

	// 4. Platform default (sole cluster or unique Default: true; fails fast on ambiguity or multiple defaults).
	return LookupManagedCluster(plat).openbaseClusterValues(), nil
}

func lookupDynamicCluster(plat *core.ScopeRef, dynamicName pulumi.StringOutput) *ManagedClusterRef {
	kinds := []string{"openbase-cluster", "k8s-cluster"}
	attr := func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Unsecret(plat.ManifestKindsAttrByName(kinds, dynamicName, key, fallback...))
	}
	secAttr := func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Secret(plat.ManifestKindsAttrByName(kinds, dynamicName, key, fallback...))
	}
	return &ManagedClusterRef{
		ClusterID:              attr("clusterId"),
		ClusterName:            attr("clusterName", "gkeClusterName"),
		Cloud:                  attr("cloud"),
		Orchestrator:           attr("orchestrator"),
		BaseDomain:             attr("baseDomain", "k8sBaseDomain"),
		GatewayNamespace:       attr("gatewayNamespace"),
		PublicGatewayName:      attr("publicGatewayName"),
		PublicGatewayIP:        attr("publicGatewayIp", "publicGatewayIp"),
		ProtectionBypassHeader: attr("protectionBypassHeader"),
		ProtectionBypassSecret: secAttr("protectionBypassSecret"),
		WorkloadIdentityPool:   attr("workloadIdentityPool", "gkeWorkloadIdentityPool"),
		GCPProjectNumber:       attr("gcpProjectNumber"),
		k8sRef:                 k8s.LookupClusterByName(plat, dynamicName),
	}
}

func collectClusterBrokers(ctx *pulumi.Context, clusterBroker core.IdentityBroker) []core.IdentityBroker {
	var out []core.IdentityBroker
	if clusterBroker != nil {
		out = append(out, clusterBroker)
	}
	if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
		out = append(out, core.AutoPlatformBrokers(ctx, plat, "k8s")...)
	}
	return out
}
