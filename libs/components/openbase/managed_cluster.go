package openbase

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	corev1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/core/v1"
	helm "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/helm/v3"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	yamlv2 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/yaml/v2"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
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
)

var (
	// ErrTargetRequired reports a missing Target on ManagedClusterArgs.
	ErrTargetRequired = errors.New("openbase: ManagedClusterArgs.Target is required")
	// ErrUnsupportedOrchestrator reports a ClusterTarget returning an orchestrator not yet supported by openbase.NewManagedCluster.
	ErrUnsupportedOrchestrator = errors.New("openbase: unsupported cluster orchestrator")
	// ErrInvalidOIDCSecret reports malformed JSON or missing clientId/clientSecret in InternalAuthConfig.OIDCSecret.
	ErrInvalidOIDCSecret = errors.New("openbase: invalid InternalAuth OIDCSecret JSON")
)

// ManagedClusterInput is satisfied by in-memory *ManagedCluster handles and cross-stack *ManagedClusterRef lookups.
type ManagedClusterInput interface {
	openbaseClusterValues() openbaseClusterData
}

// InternalAuthConfig configures cluster-wide authentication for internal and preview-* services on openbase.ManagedCluster.
type InternalAuthConfig struct {
	// OIDCSecret optionally supplies a JSON secret payload (for example from gcp.Secret) containing issuerUrl, clientId, and clientSecret.
	// RedirectURL ("https://auth.<baseDomain>/oauth2/callback") and CookieDomain ("<baseDomain>") are derived automatically from ManagedClusterArgs.BaseDomain.
	OIDCSecret pulumi.StringInput
	// OIDC configures explicit OAuth2/OIDC settings (overrides fields parsed from OIDCSecret when both are set).
	OIDC *k8s.OIDCAuthConfig
	// JWT configures Bearer JWT validation via JWKS.
	JWT *k8s.JWTAuthConfig
	// Bypass configures the x-openbase-protection-bypass header secret (auto-generated when omitted).
	Bypass *k8s.BypassAuthConfig
	// PublicPaths lists URL path prefixes exempted from Gateway auth.
	PublicPaths []string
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
	InternalAuth *InternalAuthConfig
	// Gateway optionally overrides Gateway API GatewayClass, Namespace, InternalGateway, ExtraDomains, or TLS settings.
	Gateway *k8s.GatewayConfig
	// Resources optionally overrides default container CPU/memory requests and limits.
	Resources *k8s.ResourceLimits
	// AllowedProjects optionally restricts which OpenBase projects may deploy onto this cluster (empty allows all projects).
	AllowedProjects []string
	// ACMEEmail sets the Let's Encrypt registration email for the ClusterIssuer (defaults to "ops@<baseDomain>").
	ACMEEmail string
	// SkipAddons disables installing Envoy Gateway, cert-manager, Knative Serving, and agent-sandbox add-ons (useful for pre-bootstrapped BYO clusters).
	SkipAddons bool
	// ExtraLabels appends additional labels onto cluster-owned Kubernetes resources.
	ExtraLabels map[string]string
}

// ManagedCluster is the provisioned OpenBase cluster handle combining Helm add-ons, Gateway/TLS policies, and a K8s() escape hatch.
type ManagedCluster struct {
	pulumi.ResourceState
	core.AccountMeta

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

	k8sCluster *k8s.Cluster
	targetInfo core.ClusterTargetInfo
	isDefault  bool
	name       string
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

	k8sRef *k8s.ClusterRef
	name   string
}

// Kubeconfig returns a BYO Kubernetes core.ClusterTarget backed by an existing kubeconfig YAML and optional context name.
func Kubeconfig(kubeconfig pulumi.StringInput, context ...string) core.ClusterTarget {
	ctxName := ""
	if len(context) > 0 {
		ctxName = strings.TrimSpace(context[0])
	}
	return kubeconfigTarget{kubeconfig: kubeconfig, context: ctxName}
}

// NewManagedCluster bootstraps OpenBase cluster add-ons (Helm Envoy Gateway, cert-manager, Knative, agent-sandbox) and Gateway policies onto a provisioned ClusterTarget.
func NewManagedCluster(ctx *pulumi.Context, name string, args *ManagedClusterArgs, opts ...pulumi.ResourceOption) (*ManagedCluster, error) {
	if args == nil || args.Target == nil {
		return nil, ErrTargetRequired
	}
	name = goutils.OrDefault(strings.TrimSpace(name), "cluster")
	spec := *args
	if err := core.RecordClusterRegistration(ctx, name, spec.Default); err != nil {
		return nil, err
	}

	targetInfo := spec.Target.ClusterTargetInfo()
	orch := goutils.OrDefault(strings.TrimSpace(targetInfo.Orchestrator), "k8s")
	if orch != "k8s" {
		return nil, fmt.Errorf("%w: %q", ErrUnsupportedOrchestrator, orch)
	}

	orgScope := core.OrgScope(spec.Org, ctx.Organization())
	baseDomain := core.NormalizeDomain(spec.BaseDomain)
	res := &ManagedCluster{
		targetInfo: targetInfo,
		isDefault:  spec.Default,
		name:       name,
	}
	info, err := core.InitAccount(ctx, "openbase:openbase:ManagedCluster", "openbase-cluster", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}

	// Enforce fail-fast cross-tier collision check when a dedicated cluster is created in infra/shared.
	clusterIDOut := resolveManagedClusterID(ctx, name, info.CanonicalName)

	// 1. Resolve Gateway defaults and optional pre-Gateway Helm/controller bootstrap hook.
	gw := resolveManagedClusterGateway(spec, targetInfo)
	var preHook func(prov *kubernetes.Provider, cl *k8s.Cluster) ([]pulumi.Resource, error)
	if !spec.SkipAddons {
		preHook = func(prov *kubernetes.Provider, cl *k8s.Cluster) ([]pulumi.Resource, error) {
			return installManagedClusterAddons(ctx, name, baseDomain, gw, spec, targetInfo, prov, cl, res)
		}
	}

	// 2. Provision cloud-agnostic Kubernetes cluster layer (Provider, add-ons, Gateway namespace, wildcard TLS, PublicGateway, InternalAuth).
	k8sCluster, err := k8s.NewCluster(ctx, name+"-k8s", &k8s.ClusterArgs{
		Org:                 orgScope,
		Kubeconfig:          targetInfo.Kubeconfig,
		Context:             targetInfo.Context,
		BaseDomain:          pulumi.String(baseDomain),
		InternalAuth:        buildK8sAuthConfig(spec.InternalAuth, baseDomain),
		Gateway:             gw,
		Resources:           spec.Resources,
		AllowedProjects:     spec.AllowedProjects,
		InstallAddons:       false,
		ProviderDependsOn:   targetInfo.DependsOn,
		PreGatewayHook:      preHook,
		SkipManifestPublish: true,
		ExtraLabels:         spec.ExtraLabels,
	}, pulumi.Parent(res))
	if err != nil {
		return nil, err
	}
	res.k8sCluster = k8sCluster

	populateManagedClusterOutputs(clusterIDOut, orch, targetInfo, k8sCluster, res)
	res.PublishLink(ctx, buildManagedClusterLink(info, res))
	if err := ctx.RegisterResourceOutputs(res, buildManagedClusterResourceOutputs(res)); err != nil {
		return nil, err
	}
	return res, nil
}

// LookupManagedCluster resolves an openbase.ManagedCluster (or legacy k8s.Cluster) from a platform or shared ScopeRef.
func LookupManagedCluster(scope *core.ScopeRef, name ...string) *ManagedClusterRef {
	if scope == nil {
		return nil
	}
	kinds := []string{"openbase-cluster", "k8s-cluster"}
	attr := func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Unsecret(scope.ManifestKindsAttr(kinds, name, key, fallback...))
	}
	secAttr := func(key string, fallback ...string) pulumi.StringOutput {
		return pulumix.Secret(scope.ManifestKindsAttr(kinds, name, key, fallback...))
	}
	alias := ""
	if len(name) > 0 {
		alias = strings.TrimSpace(name[0])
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
		k8sRef:                 k8s.LookupCluster(scope, name...),
		name:                   alias,
	}
}

// K8s returns the underlying *k8s.Cluster escape hatch (Provider, PublicGateway, WildcardCertificate) on Kubernetes-backed clusters.
func (c *ManagedCluster) K8s() *k8s.Cluster {
	if c == nil {
		return nil
	}
	return c.k8sCluster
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

// K8sRef returns the underlying *k8s.ClusterRef escape hatch for cross-stack Kubernetes composition.
func (r *ManagedClusterRef) K8sRef() *k8s.ClusterRef {
	if r == nil {
		return nil
	}
	return r.k8sRef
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

const (
	defaultGoogleOIDCIssuer = "https://accounts.google.com"
	knativeLocalServiceName = "knative-local-gateway"
)

type openbaseClusterData struct {
	k8sInput k8s.ClusterInput
	broker   core.IdentityBroker
	name     string
}

func (c *ManagedCluster) openbaseClusterValues() openbaseClusterData {
	if c == nil {
		return openbaseClusterData{}
	}
	return openbaseClusterData{
		k8sInput: c.k8sCluster,
		broker:   c.IdentityBroker(),
		name:     c.name,
	}
}

func (r *ManagedClusterRef) openbaseClusterValues() openbaseClusterData {
	if r == nil {
		return openbaseClusterData{}
	}
	return openbaseClusterData{
		k8sInput: r.k8sRef,
		broker:   r.IdentityBroker(),
		name:     r.name,
	}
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

func resolveManagedClusterID(ctx *pulumi.Context, name, canonicalName string) pulumi.StringOutput {
	clusterIDOut := pulumi.String(canonicalName).ToStringOutput()
	if strings.EqualFold(ctx.Stack(), string(core.EnvShared)) {
		if plat, pErr := core.DefaultPlatform(ctx); pErr == nil && plat != nil {
			clusterIDOut = core.CheckCrossTierClusterConflict(plat, name, clusterIDOut)
		}
	}
	return clusterIDOut
}

func resolveManagedClusterGateway(spec ManagedClusterArgs, targetInfo core.ClusterTargetInfo) *k8s.GatewayConfig {
	gw := &k8s.GatewayConfig{}
	if spec.Gateway != nil {
		*gw = *spec.Gateway
	}
	hasACMEDNS := pulumix.IsSet(targetInfo.ACMEDNSZoneID)
	if gw.TLSClusterIssuer == "" && gw.TLSSecretName == nil && (hasACMEDNS || strings.TrimSpace(spec.ACMEEmail) != "") {
		gw.TLSClusterIssuer = DefaultACMEClusterIssuerName
	}
	return gw
}

type internalOIDCPayload struct {
	IssuerURL    string `json:"issuerUrl"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

func parseOIDCSecretPayload(raw string) (internalOIDCPayload, error) {
	var p internalOIDCPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return p, fmt.Errorf("%w: %w", ErrInvalidOIDCSecret, err)
	}
	p.IssuerURL = goutils.OrDefault(strings.TrimSpace(p.IssuerURL), defaultGoogleOIDCIssuer)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.ClientSecret = strings.TrimSpace(p.ClientSecret)
	if p.ClientID == "" || p.ClientSecret == "" {
		return p, fmt.Errorf("%w: clientId and clientSecret are required", ErrInvalidOIDCSecret)
	}
	return p, nil
}

func buildK8sAuthConfig(auth *InternalAuthConfig, baseDomain string) *k8s.AuthConfig {
	if auth == nil {
		return nil
	}
	out := &k8s.AuthConfig{
		JWT:         auth.JWT,
		Bypass:      auth.Bypass,
		PublicPaths: auth.PublicPaths,
	}
	var oidc *k8s.OIDCAuthConfig
	if auth.OIDCSecret != nil {
		parsed := auth.OIDCSecret.ToStringOutput().ApplyT(func(raw string) (internalOIDCPayload, error) {
			return parseOIDCSecretPayload(raw)
		})
		oidc = &k8s.OIDCAuthConfig{
			IssuerURL:    parsed.ApplyT(func(v any) string { return v.(internalOIDCPayload).IssuerURL }).(pulumi.StringOutput),
			ClientID:     parsed.ApplyT(func(v any) string { return v.(internalOIDCPayload).ClientID }).(pulumi.StringOutput),
			ClientSecret: pulumix.Secret(parsed.ApplyT(func(v any) string { return v.(internalOIDCPayload).ClientSecret }).(pulumi.StringOutput)),
		}
	}
	if auth.OIDC != nil {
		if oidc == nil {
			cp := *auth.OIDC
			oidc = &cp
		} else {
			overlayOIDCConfig(oidc, auth.OIDC)
		}
	}
	if oidc != nil && baseDomain != "" {
		if oidc.RedirectURL == nil {
			oidc.RedirectURL = pulumi.String("https://auth." + baseDomain + "/oauth2/callback")
		}
		if oidc.CookieDomain == nil {
			oidc.CookieDomain = pulumi.String(baseDomain)
		}
	}
	out.OIDC = oidc
	return out
}

func overlayOIDCConfig(dst, src *k8s.OIDCAuthConfig) {
	if src.IssuerURL != nil {
		dst.IssuerURL = src.IssuerURL
	}
	if src.ClientID != nil {
		dst.ClientID = src.ClientID
	}
	if src.ClientSecret != nil {
		dst.ClientSecret = src.ClientSecret
	}
	if src.RedirectURL != nil {
		dst.RedirectURL = src.RedirectURL
	}
	if src.CookieDomain != nil {
		dst.CookieDomain = src.CookieDomain
	}
}

func installManagedClusterAddons(
	ctx *pulumi.Context,
	prefix, baseDomain string,
	gw *k8s.GatewayConfig,
	spec ManagedClusterArgs,
	targetInfo core.ClusterTargetInfo,
	prov *kubernetes.Provider,
	k8sCluster *k8s.Cluster,
	res *ManagedCluster,
) ([]pulumi.Resource, error) {
	gwClassName := goutils.OrDefault(gw.ClassName, k8s.DefaultGatewayClassName)
	k8sParent := pulumi.Parent(k8sCluster)
	k8sProv := pulumi.Provider(prov)

	// 1. Envoy Gateway via Helm release (with Backend extension API enabled natively via chart values, avoiding SSA ConfigMapPatch conflicts).
	egRelease, err := helm.NewRelease(ctx, prefix+"-helm-envoy-gateway", &helm.ReleaseArgs{
		Name:            pulumi.String("envoy-gateway"),
		Chart:           pulumi.String("oci://docker.io/envoyproxy/gateway-helm"),
		Version:         pulumi.String(DefaultEnvoyGatewayVersion),
		Namespace:       pulumi.String("envoy-gateway-system"),
		CreateNamespace: pulumi.Bool(true),
		Values: pulumi.Map{
			"config": pulumi.Map{
				"envoyGateway": pulumi.Map{
					"extensionApis": pulumi.Map{"enableBackend": pulumi.Bool(true)},
					"gateway":       pulumi.Map{"controllerName": pulumi.String("gateway.envoyproxy.io/gatewayclass-controller")},
					"provider":      pulumi.Map{"type": pulumi.String("Kubernetes")},
				},
			},
		},
	}, k8sParent, k8sProv)
	if err != nil {
		return nil, err
	}
	allDeps := []pulumi.Resource{egRelease}

	// 2. Envoy GatewayClass ("eg").
	gwClass, err := apiextensions.NewCustomResource(ctx, prefix+"-eg-gatewayclass", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("GatewayClass"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(gwClassName)},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{"controllerName": "gateway.envoyproxy.io/gatewayclass-controller"},
		},
	}, k8sParent, k8sProv, pulumi.DependsOn([]pulumi.Resource{egRelease}))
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
		}, k8sParent, k8sProv)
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
							"solvers": buildACMESolvers(baseDomain, targetInfo, k8sCluster),
						},
					},
				},
			}, k8sParent, k8sProv, pulumi.DependsOn([]pulumi.Resource{cmRelease}))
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
		}, k8sParent, k8sProv, pulumi.DependsOn(prevDeps))
		if err != nil {
			return nil, err
		}
		knDeps = append(knDeps, cf)
		prevDeps = []pulumi.Resource{cf}
	}
	allDeps = append(allDeps, knDeps...)

	// 5. Knative local ClusterIP EnvoyProxy + Gateway + ConfigMap patches.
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
					},
				},
			},
		},
	}, k8sParent, k8sProv, pulumi.DependsOn(knDeps))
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
	}, k8sParent, k8sProv, pulumi.DependsOn(localGWDeps))
	if err != nil {
		return nil, err
	}
	allDeps = append(allDeps, localProxy, localGW)

	patchDeps := append(append([]pulumi.Resource(nil), knDeps...), localGW)
	for _, p := range knativeConfigPatches(gwClassName) {
		cm, err := corev1.NewConfigMapPatch(ctx, prefix+"-"+p.resSuffix, &corev1.ConfigMapPatchArgs{
			Metadata: &metav1.ObjectMetaPatchArgs{Name: pulumi.String(p.cmName), Namespace: pulumi.String("knative-serving")},
			Data:     p.data,
		}, k8sParent, k8sProv, pulumi.DependsOn(patchDeps))
		if err != nil {
			return nil, err
		}
		allDeps = append(allDeps, cm)
	}

	res.AddonResources = allDeps
	return allDeps, nil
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

func buildACMESolvers(baseDomain string, targetInfo core.ClusterTargetInfo, k8sCluster *k8s.Cluster) []map[string]any {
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
						"name":      k8sCluster.PublicGatewayName,
						"namespace": k8sCluster.GatewayNamespace,
						"kind":      "Gateway",
					},
				},
			},
		},
	})
	return solvers
}

func populateManagedClusterOutputs(
	clusterID pulumi.StringOutput,
	orch string,
	targetInfo core.ClusterTargetInfo,
	k8sCluster *k8s.Cluster,
	res *ManagedCluster,
) {
	res.ClusterID = clusterID
	res.ClusterName = pulumix.OrDefaultString(targetInfo.ClusterName, res.name)
	res.Cloud = pulumi.String(goutils.OrDefault(targetInfo.Cloud, "byo")).ToStringOutput()
	res.Orchestrator = pulumi.String(orch).ToStringOutput()
	res.Endpoint = pulumix.OrDefaultString(targetInfo.Endpoint, "")
	res.BaseDomain = k8sCluster.BaseDomain
	res.GatewayNamespace = k8sCluster.GatewayNamespace
	res.PublicGatewayName = k8sCluster.PublicGatewayName
	res.PublicGatewayIP = extractGatewayIP(k8sCluster.PublicGateway)
	res.ProtectionBypassHeader = k8sCluster.ProtectionBypassHeader
	res.ProtectionBypassSecret = k8sCluster.ProtectionBypassSecret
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
}

func buildManagedClusterLink(info core.AccountInfo, res *ManagedCluster) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{}
	for k, v := range res.k8sCluster.ManifestAttributes() {
		attrs[k] = v
	}
	attrs["clusterId"] = res.ClusterID
	attrs["clusterName"] = res.ClusterName
	attrs["cloud"] = res.Cloud
	attrs["orchestrator"] = res.Orchestrator
	attrs["default"] = pulumi.String(strconv.FormatBool(res.isDefault)).ToStringOutput()
	attrs["endpoint"] = res.Endpoint
	attrs["kubeconfig"] = pulumix.OptionalSecretString(res.targetInfo.Kubeconfig)
	attrs["context"] = pulumi.String(res.targetInfo.Context).ToStringOutput()
	attrs["gatewayNamespace"] = res.GatewayNamespace
	attrs["publicGatewayName"] = res.PublicGatewayName
	attrs["publicGatewayIp"] = res.PublicGatewayIP
	attrs["baseDomain"] = res.BaseDomain
	attrs["protectionBypassHeader"] = res.ProtectionBypassHeader
	attrs["protectionBypassSecret"] = res.ProtectionBypassSecret
	attrs["workloadIdentityPool"] = res.WorkloadIdentityPool
	attrs["gcpProject"] = res.GCPProject
	attrs["gcpProjectNumber"] = res.GCPProjectNumber
	attrs["acmeClusterIssuer"] = res.ACMEClusterIssuer
	attrs["acmeDnsZoneName"] = res.ACMEDNSZoneName
	attrs["acmeServiceAccountEmail"] = res.ACMEServiceAccountEmail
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
