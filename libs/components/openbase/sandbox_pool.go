package openbase

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	corev1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/core/v1"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	networkingv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/networking/v1"
	rbacv1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/rbac/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/openbase/internal/crds"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatelessResource = (*SandboxPool)(nil)
	_ core.Resource          = (*SandboxPoolRef)(nil)
)

const (
	// DefaultSandboxMaxCount is the default ResourceQuota pod limit for a SandboxPool.
	DefaultSandboxMaxCount = 10
	// DefaultSandboxIdleTTLSecs is the default idle hibernation/cleanup TTL recorded on SandboxTemplate.
	DefaultSandboxIdleTTLSecs = 900
	// DefaultSandboxServiceAccount is the least-privilege ServiceAccount assigned to sandbox pods.
	DefaultSandboxServiceAccount = "sandbox-runner"
	// DefaultSandboxCPURequest is the default CPU request for agent sandbox pods (sized for mise/toolchain bootstrapping).
	DefaultSandboxCPURequest = "250m"
	// DefaultSandboxMemoryRequest is the default memory request for agent sandbox pods.
	DefaultSandboxMemoryRequest = "512Mi"
	// DefaultSandboxCPULimit is the default CPU limit for agent sandbox pods.
	DefaultSandboxCPULimit = "2"
	// DefaultSandboxMemoryLimit is the default memory limit for agent sandbox pods.
	DefaultSandboxMemoryLimit = "4Gi"
)

// Toleration models a Kubernetes Pod Toleration for scheduling sandboxes onto tainted runtime node pools (such as gVisor).
type Toleration struct {
	// Key is the node taint key matched by this toleration.
	Key string
	// Operator is the taint comparison operator ("Equal" or "Exists"; defaults to "Equal").
	Operator string
	// Value is the taint value matched when Operator is "Equal".
	Value string
	// Effect is the taint effect to tolerate ("NoSchedule", "PreferNoSchedule", or "NoExecute").
	Effect string
}

// SandboxPoolArgs configures an isolated agent sandbox pool backed by kubernetes-sigs/agent-sandbox with automatic cluster placement.
type SandboxPoolArgs struct {
	// Cluster optionally overrides the target *openbase.ManagedCluster or *openbase.ManagedClusterRef directly (highest placement precedence).
	Cluster ManagedClusterInput
	// ClusterName optionally selects a named cluster from DefaultPlatform(ctx).
	ClusterName string
	// ProjectName overrides ctx.Project() in canonical naming, namespace naming, and OpenBase labels.
	ProjectName string
	// Repo records the source repository slug in canonical OpenBase labels.
	Repo string
	// Environment overrides ctx.Stack() when resolving the deployment tier (dev, stage, prod, preview-*).
	Environment string
	// Kind overrides the default "openbase-sandbox-pool" kind stored in openbaseManifest.
	Kind string
	// RuntimeClassName selects the sandbox isolation runtime ("gvisor", "kata", or "" for default containerd in local kind).
	RuntimeClassName string
	// NodeSelector constrains sandbox pods to matching nodes (for example a dedicated gVisor node pool).
	NodeSelector map[string]string
	// Tolerations permits sandbox pods to schedule onto tainted sandbox node pools.
	Tolerations []Toleration
	// BaseImage sets the default container image used by the SandboxTemplate.
	BaseImage pulumi.StringInput
	// Command optionally sets the default sandbox container entrypoint.
	Command []string
	// ContainerArgs optionally sets the default sandbox container arguments.
	ContainerArgs []string
	// Env sets non-secret environment variables injected into the SandboxTemplate container (for example MISE_YES and MISE_TRUSTED_CONFIG_PATHS).
	Env map[string]pulumi.StringInput
	// MaxSandboxes caps concurrent pods in the isolated sandbox Namespace via ResourceQuota (defaults to 10).
	MaxSandboxes int
	// IdleTTLSecs records the idle hibernation/cleanup TTL in seconds on the SandboxTemplate (defaults to 900).
	IdleTTLSecs int
	// Resources optionally overrides per-sandbox pod CPU, memory, and ephemeral-storage requests and limits (defaults to DefaultSandbox* bounds).
	Resources *ResourceLimits
	// EgressAllowCIDRs overrides allowed external egress CIDRs (defaults to public internet excluding RFC1918 and 169.254.0.0/16).
	EgressAllowCIDRs []string
	// ExtraLabels appends additional Kubernetes labels to sandbox pool resources.
	ExtraLabels map[string]string
}

// SandboxPool is the provisioned isolated agent sandbox pool handle satisfying core.StatelessResource.
type SandboxPool struct {
	pulumi.ResourceState
	core.StatelessMeta

	// Provider is the Pulumi Kubernetes provider targeting the owning cluster.
	Provider *kubernetes.Provider
	// Namespace is the isolated sandbox Kubernetes Namespace name ("<project>-<env>-<name>").
	Namespace string
	// NamespaceResource is the isolated sandbox core/v1 Namespace resource.
	NamespaceResource *corev1.Namespace
	// LimitRange enforces default CPU/memory requests and limits on sandbox containers.
	LimitRange *corev1.LimitRange
	// ResourceQuota enforces MaxSandboxes pod limits inside the sandbox namespace.
	ResourceQuota *corev1.ResourceQuota
	// ServiceAccount is the least-privilege sandbox-runner ServiceAccount with automountServiceAccountToken disabled.
	ServiceAccount *corev1.ServiceAccount
	// Role grants minimal non-secret sandbox status permissions inside the sandbox namespace.
	Role *rbacv1.Role
	// RoleBinding binds Role to ServiceAccount.
	RoleBinding *rbacv1.RoleBinding
	// NetworkPolicy denies ingress and restricts egress (blocking 169.254.169.254 and unauthorized cluster namespaces).
	NetworkPolicy *networkingv1.NetworkPolicy
	// SandboxTemplate is the extensions.agents.x-k8s.io/v1beta1 SandboxTemplate resource.
	SandboxTemplate *apiextensions.CustomResource

	// TemplateName is the Kubernetes resource name of the provisioned SandboxTemplate.
	TemplateName pulumi.StringOutput
	// RuntimeClassName is the configured Kubernetes RuntimeClassName ("gvisor", "kata", or "").
	RuntimeClassName pulumi.StringOutput
	// ServiceAccountName is the least-privilege ServiceAccount name assigned to sandbox pods.
	ServiceAccountName pulumi.StringOutput
	// MaxSandboxes is the enforced ResourceQuota pod cap.
	MaxSandboxes int
	// IdleTTLSecs is the configured idle TTL in seconds.
	IdleTTLSecs int
}

// SandboxPoolRef provides typed, linkable cross-stack access to an openbase.SandboxPool (or legacy k8s.SandboxPool) exported in openbaseManifest.
type SandboxPoolRef struct {
	pulumi.ResourceState

	// Name is the logical sandbox pool name in the referenced environment stack.
	Name string
	// Namespace is the isolated sandbox Kubernetes Namespace read from openbaseManifest.
	Namespace pulumi.StringOutput
	// TemplateName is the SandboxTemplate name read from openbaseManifest.
	TemplateName pulumi.StringOutput
	// IdleTTLSecs is the idle TTL string read from openbaseManifest.
	IdleTTLSecs pulumi.StringOutput
	// MaxSandboxes is the ResourceQuota pod cap string read from openbaseManifest.
	MaxSandboxes pulumi.StringOutput
}

// NewSandboxPool provisions an isolated agent sandbox pool with automatic 3-step cluster placement.
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error) {
	spec, err := prepareSandboxPoolArgs(args)
	if err != nil {
		return nil, err
	}
	clusterData, err := resolveTargetCluster(ctx, spec.Cluster, spec.ClusterName)
	if err != nil {
		return nil, err
	}
	res := &SandboxPool{MaxSandboxes: spec.MaxSandboxes, IdleTTLSecs: spec.IdleTTLSecs}
	meta, err := core.InitStateless(ctx, "openbase:openbase:SandboxPool", "openbase-sandbox-pool", res, &res.StatelessMeta, core.StatelessSpec{
		Name: name, Project: spec.ProjectName, Repo: spec.Repo, Environment: spec.Environment, Kind: spec.Kind,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := checkClusterProjectAllowed(meta.Project, clusterData); err != nil {
		return nil, err
	}
	prov, err := resolveClusterProvider(ctx, clusterData)
	if err != nil {
		return nil, err
	}

	nsName := core.BoundedName(meta.CanonicalName, 63)
	labels := canonicalK8sLabels(meta, spec.ExtraLabels)
	labels["openbase-sandbox-pool"] = pulumi.String(core.BoundedName(name, 63))
	r := resolveSandboxResources(spec.Resources)
	lrDefaultReq, lrDefaultLim := buildSandboxLimitRangeMaps(r)

	// 1. Isolated sandbox Namespace (<project>-<env>-<name>).
	ns, err := corev1.NewNamespace(ctx, name+"-ns", &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String(nsName), Labels: labels},
	}, pulumi.Parent(res), pulumi.Provider(prov))
	if err != nil {
		return nil, err
	}
	nsDep := pulumi.DependsOn([]pulumi.Resource{ns})

	// 2. LimitRange enforcing default sandbox CPU, memory, and optional ephemeral-storage requests and limits.
	lr, err := corev1.NewLimitRange(ctx, name+"-lr", &corev1.LimitRangeArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("sandbox-defaults"), Namespace: pulumi.String(nsName), Labels: labels},
		Spec: &corev1.LimitRangeSpecArgs{
			Limits: corev1.LimitRangeItemArray{
				&corev1.LimitRangeItemArgs{
					Type:           pulumi.String("Container"),
					DefaultRequest: lrDefaultReq,
					Default:        lrDefaultLim,
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), nsDep)
	if err != nil {
		return nil, err
	}

	// 3. ResourceQuota capping concurrent pods at MaxSandboxes.
	quota, err := corev1.NewResourceQuota(ctx, name+"-quota", &corev1.ResourceQuotaArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("sandbox-quota"), Namespace: pulumi.String(nsName), Labels: labels},
		Spec:     &corev1.ResourceQuotaSpecArgs{Hard: pulumi.StringMap{"pods": pulumi.String(strconv.Itoa(spec.MaxSandboxes))}},
	}, pulumi.Parent(res), pulumi.Provider(prov), nsDep)
	if err != nil {
		return nil, err
	}

	// 4. Least-privilege ServiceAccount (automountServiceAccountToken disabled).
	sa, err := corev1.NewServiceAccount(ctx, name+"-sa", &corev1.ServiceAccountArgs{
		Metadata:                     &metav1.ObjectMetaArgs{Name: pulumi.String(DefaultSandboxServiceAccount), Namespace: pulumi.String(nsName), Labels: labels},
		AutomountServiceAccountToken: pulumi.Bool(false),
	}, pulumi.Parent(res), pulumi.Provider(prov), nsDep)
	if err != nil {
		return nil, err
	}

	// 5. Least-privilege Role (read-only events inside this namespace; zero secret access).
	role, err := rbacv1.NewRole(ctx, name+"-role", &rbacv1.RoleArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("sandbox-runner-role"), Namespace: pulumi.String(nsName), Labels: labels},
		Rules: rbacv1.PolicyRuleArray{
			&rbacv1.PolicyRuleArgs{
				ApiGroups: pulumi.ToStringArray([]string{""}),
				Resources: pulumi.ToStringArray([]string{"events"}),
				Verbs:     pulumi.ToStringArray([]string{"get", "list"}),
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), nsDep)
	if err != nil {
		return nil, err
	}

	// 6. RoleBinding attaching Role to sandbox-runner ServiceAccount.
	rb, err := rbacv1.NewRoleBinding(ctx, name+"-rb", &rbacv1.RoleBindingArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("sandbox-runner-binding"), Namespace: pulumi.String(nsName), Labels: labels},
		RoleRef:  &rbacv1.RoleRefArgs{ApiGroup: pulumi.String("rbac.authorization.k8s.io"), Kind: pulumi.String("Role"), Name: role.Metadata.Name().Elem()},
		Subjects: rbacv1.SubjectArray{&rbacv1.SubjectArgs{Kind: pulumi.String("ServiceAccount"), Name: sa.Metadata.Name().Elem(), Namespace: pulumi.String(nsName)}},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{sa, role}))
	if err != nil {
		return nil, err
	}

	// 7. NetworkPolicy denying all ingress and blocking cloud metadata + internal CIDRs on egress.
	np, err := networkingv1.NewNetworkPolicy(ctx, name+"-netpol", &networkingv1.NetworkPolicyArgs{
		Metadata: &metav1.ObjectMetaArgs{Name: pulumi.String("sandbox-isolation"), Namespace: pulumi.String(nsName), Labels: labels},
		Spec: &networkingv1.NetworkPolicySpecArgs{
			PodSelector: &metav1.LabelSelectorArgs{},
			PolicyTypes: pulumi.ToStringArray([]string{"Ingress", "Egress"}),
			Ingress:     networkingv1.NetworkPolicyIngressRuleArray{},
			Egress:      buildSandboxEgressRules(spec.EgressAllowCIDRs, clusterData.gatewayNamespace, clusterData.publicGatewayName),
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), nsDep)
	if err != nil {
		return nil, err
	}

	// 8. agent-sandbox SandboxTemplate (extensions.agents.x-k8s.io/v1beta1).
	tmpl, err := crds.NewSandboxTemplate(ctx, name+"-template", crds.SandboxTemplateArgs{
		Name: meta.CanonicalName, Namespace: nsName, Labels: labels,
		IdleTTLSecs: spec.IdleTTLSecs, MaxSandboxes: spec.MaxSandboxes,
		BaseImage: spec.BaseImage, Command: spec.Command, ContainerArgs: spec.ContainerArgs,
		Env:                resolveSandboxEnv(spec.Env),
		ServiceAccountName: DefaultSandboxServiceAccount, RuntimeClassName: spec.RuntimeClassName,
		NodeSelector: spec.NodeSelector, Tolerations: convertSandboxTolerations(spec.Tolerations),
		CPURequest: r.cpuReq, MemoryRequest: r.memReq, CPULimit: r.cpuLim, MemoryLimit: r.memLim,
		EphemeralStorageRequest: r.ephemeralReq, EphemeralStorageLimit: r.ephemeralLim,
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns, sa, np}))
	if err != nil {
		return nil, err
	}

	// 9. Assign outputs, publish cross-stack Links, and register Pulumi outputs.
	res.Provider, res.Namespace = prov, nsName
	res.NamespaceResource, res.LimitRange, res.ResourceQuota = ns, lr, quota
	res.ServiceAccount, res.Role, res.RoleBinding = sa, role, rb
	res.NetworkPolicy, res.SandboxTemplate = np, tmpl
	res.TemplateName = enforceRemoteClusterProjectAllowed(meta.Project, clusterData, pulumi.String(meta.CanonicalName).ToStringOutput())
	res.RuntimeClassName = pulumi.String(spec.RuntimeClassName).ToStringOutput()
	res.ServiceAccountName = pulumi.String(DefaultSandboxServiceAccount).ToStringOutput()

	return res, finalizeSandboxPoolOutputs(ctx, meta, res)
}

// LookupSandboxPool resolves a linkable openbase.SandboxPool (or legacy k8s.SandboxPool) by alias name from an openbase.LookupEnv ScopeRef.
func LookupSandboxPool(scope *core.ScopeRef, name string) *SandboxPoolRef {
	if scope == nil {
		return nil
	}
	alias := []string{name}
	return &SandboxPoolRef{
		Name:         name,
		Namespace:    scope.ManifestKindsAttr([]string{"openbase-sandbox-pool", "k8s-sandbox-pool"}, alias, "namespace"),
		TemplateName: scope.ManifestKindsAttr([]string{"openbase-sandbox-pool", "k8s-sandbox-pool"}, alias, "templateName"),
		IdleTTLSecs:  scope.ManifestKindsAttr([]string{"openbase-sandbox-pool", "k8s-sandbox-pool"}, alias, "idleTtlSecs"),
		MaxSandboxes: scope.ManifestKindsAttr([]string{"openbase-sandbox-pool", "k8s-sandbox-pool"}, alias, "maxSandboxes"),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up SandboxPool handle.
func (r *SandboxPoolRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "openbase-sandbox-pool"}
}

// Link returns the SANDBOX_* runtime bindings for the looked-up SandboxPool.
func (r *SandboxPoolRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "openbase-sandbox-pool",
		Attributes: map[string]pulumi.StringOutput{
			"namespace": r.Namespace, "templateName": r.TemplateName,
			"idleTtlSecs": r.IdleTTLSecs, "maxSandboxes": r.MaxSandboxes,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"SANDBOX_NAMESPACE": r.Namespace, "SANDBOX_TEMPLATE_NAME": r.TemplateName,
					"SANDBOX_IDLE_TTL_SECS": r.IdleTTLSecs, "SANDBOX_MAX_COUNT": r.MaxSandboxes,
				},
			}, nil
		},
	}
}

// Private helpers ------------------------------------------------------------

type sandboxResourceSpec struct {
	cpuReq       pulumi.StringOutput
	memReq       pulumi.StringOutput
	cpuLim       pulumi.StringOutput
	memLim       pulumi.StringOutput
	ephemeralReq string
	ephemeralLim string
}

func resolveSandboxResources(in *ResourceLimits) sandboxResourceSpec {
	var cfg ResourceLimits
	if in != nil {
		cfg = *in
	}
	return sandboxResourceSpec{
		cpuReq:       pulumi.String(cmp.Or(strings.TrimSpace(cfg.CPURequest), DefaultSandboxCPURequest)).ToStringOutput(),
		memReq:       pulumi.String(cmp.Or(strings.TrimSpace(cfg.MemoryRequest), DefaultSandboxMemoryRequest)).ToStringOutput(),
		cpuLim:       pulumi.String(cmp.Or(strings.TrimSpace(cfg.CPULimit), DefaultSandboxCPULimit)).ToStringOutput(),
		memLim:       pulumi.String(cmp.Or(strings.TrimSpace(cfg.MemoryLimit), DefaultSandboxMemoryLimit)).ToStringOutput(),
		ephemeralReq: strings.TrimSpace(cfg.EphemeralStorageRequest),
		ephemeralLim: strings.TrimSpace(cfg.EphemeralStorageLimit),
	}
}

func buildSandboxLimitRangeMaps(r sandboxResourceSpec) (pulumi.StringMap, pulumi.StringMap) {
	req := pulumi.StringMap{"cpu": r.cpuReq, "memory": r.memReq}
	lim := pulumi.StringMap{"cpu": r.cpuLim, "memory": r.memLim}
	if r.ephemeralReq != "" {
		req["ephemeral-storage"] = pulumi.String(r.ephemeralReq)
	}
	if r.ephemeralLim != "" {
		lim["ephemeral-storage"] = pulumi.String(r.ephemeralLim)
	}
	return req, lim
}

func resolveSandboxEnv(in map[string]pulumi.StringInput) map[string]pulumi.StringOutput {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]pulumi.StringOutput, len(in))
	for k, v := range in {
		if trimmed := strings.TrimSpace(k); trimmed != "" && v != nil {
			out[trimmed] = v.ToStringOutput()
		}
	}
	return out
}

func convertSandboxTolerations(in []Toleration) []crds.Toleration {
	out := make([]crds.Toleration, len(in))
	for i, t := range in {
		out[i] = crds.Toleration(t)
	}
	return out
}

func finalizeSandboxPoolOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *SandboxPool) error {
	res.PublishLink(ctx, buildSandboxPoolLink(meta, res))
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName":      pulumi.String(meta.CanonicalName),
		"namespace":          pulumi.String(res.Namespace),
		"templateName":       res.TemplateName,
		"runtimeClassName":   res.RuntimeClassName,
		"serviceAccountName": res.ServiceAccountName,
		"maxSandboxes":       pulumi.Int(res.MaxSandboxes),
		"idleTtlSecs":        pulumi.Int(res.IdleTTLSecs),
	})
}

func prepareSandboxPoolArgs(args *SandboxPoolArgs) (SandboxPoolArgs, error) {
	if args == nil {
		args = &SandboxPoolArgs{}
	}
	if args.BaseImage == nil {
		return SandboxPoolArgs{}, ErrImageRequired
	}
	spec := *args
	spec.MaxSandboxes = cmp.Or(spec.MaxSandboxes, DefaultSandboxMaxCount)
	spec.IdleTTLSecs = cmp.Or(spec.IdleTTLSecs, DefaultSandboxIdleTTLSecs)
	return spec, nil
}

var defaultBlockedEgressCIDRs = []string{
	"169.254.0.0/16", // Cloud metadata (169.254.169.254) and link-local
	"10.0.0.0/8",     // Cluster pod/service and internal VPC CIDR range
	"172.16.0.0/12",  // Cluster pod/service and internal Docker/VPC CIDR range
	"192.168.0.0/16", // Private LAN / internal cluster CIDR range
	"100.64.0.0/10",  // CGNAT / overlay CIDR range
}

func buildSandboxEgressRules(allowCIDRs []string, gwNamespace, publicGatewayName pulumi.StringOutput) networkingv1.NetworkPolicyEgressRuleArray {
	rules := networkingv1.NetworkPolicyEgressRuleArray{
		// Permit DNS lookups strictly on port 53 (UDP/TCP) to kube-dns, node-local-dns, and GKE NodeLocal DNSCache (169.254.20.10/32)
		// while keeping cloud metadata (169.254.169.254/32) and all other link-local/RFC1918 addresses blocked.
		&networkingv1.NetworkPolicyEgressRuleArgs{
			To: networkingv1.NetworkPolicyPeerArray{
				&networkingv1.NetworkPolicyPeerArgs{
					NamespaceSelector: &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"kubernetes.io/metadata.name": pulumi.String("kube-system")}},
					PodSelector:       &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"k8s-app": pulumi.String("kube-dns")}},
				},
				&networkingv1.NetworkPolicyPeerArgs{
					NamespaceSelector: &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"kubernetes.io/metadata.name": pulumi.String("kube-system")}},
					PodSelector:       &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"k8s-app": pulumi.String("node-local-dns")}},
				},
				&networkingv1.NetworkPolicyPeerArgs{
					IpBlock: &networkingv1.IPBlockArgs{Cidr: pulumi.String("169.254.20.10/32")},
				},
			},
			Ports: networkingv1.NetworkPolicyPortArray{
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("UDP"), Port: pulumi.Int(53)},
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("TCP"), Port: pulumi.Int(53)},
			},
		},
		// Permit hairpin HTTPS traffic to the cluster's public Envoy Gateway proxy pods (GKE Dataplane V2 / Cilium DNATs
		// LoadBalancer VIP traffic to the Envoy proxy pod IP on port 10443 before egress NetworkPolicy evaluation),
		// while keeping all other RFC1918 cluster pods, private services, knative-local-gateway, and IMDS blocked.
		&networkingv1.NetworkPolicyEgressRuleArgs{
			To: networkingv1.NetworkPolicyPeerArray{
				&networkingv1.NetworkPolicyPeerArgs{
					NamespaceSelector: &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{"kubernetes.io/metadata.name": pulumi.String("envoy-gateway-system")}},
					PodSelector: &metav1.LabelSelectorArgs{MatchLabels: pulumi.StringMap{
						"gateway.envoyproxy.io/owning-gateway-namespace": pulumix.OrDefaultString(gwNamespace, DefaultGatewayNamespace),
						"gateway.envoyproxy.io/owning-gateway-name":      publicGatewayName,
					}},
				},
			},
			Ports: networkingv1.NetworkPolicyPortArray{
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("TCP"), Port: pulumi.Int(10443)},
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("TCP"), Port: pulumi.Int(443)},
			},
		},
	}
	if len(allowCIDRs) == 0 {
		return append(rules, &networkingv1.NetworkPolicyEgressRuleArgs{
			To: networkingv1.NetworkPolicyPeerArray{
				&networkingv1.NetworkPolicyPeerArgs{IpBlock: &networkingv1.IPBlockArgs{Cidr: pulumi.String("0.0.0.0/0"), Except: pulumi.ToStringArray(defaultBlockedEgressCIDRs)}},
			},
		})
	}
	peers := make(networkingv1.NetworkPolicyPeerArray, 0, len(allowCIDRs))
	for _, raw := range allowCIDRs {
		if cidr := strings.TrimSpace(raw); cidr != "" {
			peers = append(peers, &networkingv1.NetworkPolicyPeerArgs{
				IpBlock: &networkingv1.IPBlockArgs{Cidr: pulumi.String(cidr), Except: pulumi.ToStringArray([]string{"169.254.169.254/32"})},
			})
		}
	}
	return append(rules, &networkingv1.NetworkPolicyEgressRuleArgs{To: peers})
}

func buildSandboxPoolLink(meta core.ResourceMeta, res *SandboxPool) core.LinkDescriptor {
	nsOut := pulumi.String(res.Namespace).ToStringOutput()
	maxOut := pulumi.String(strconv.Itoa(res.MaxSandboxes)).ToStringOutput()
	ttlOut := pulumi.String(strconv.Itoa(res.IdleTTLSecs)).ToStringOutput()
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"namespace": nsOut, "templateName": res.TemplateName, "runtimeClassName": res.RuntimeClassName,
			"serviceAccountName": res.ServiceAccountName, "maxSandboxes": maxOut, "idleTtlSecs": ttlOut,
		},
		StackExports: map[string]pulumi.Input{"sandboxNamespace": nsOut, "sandboxTemplateName": res.TemplateName},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"SANDBOX_NAMESPACE": nsOut, "SANDBOX_TEMPLATE_NAME": res.TemplateName,
					"SANDBOX_IDLE_TTL_SECS": ttlOut, "SANDBOX_MAX_COUNT": maxOut,
				},
			}, nil
		},
	}
}
