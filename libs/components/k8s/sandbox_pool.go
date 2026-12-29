package k8s

import (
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
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatelessResource = (*SandboxPool)(nil)
	_ core.Resource          = (*SandboxPoolRef)(nil)
)

// SandboxPoolRef provides typed, linkable cross-stack access to a k8s.SandboxPool exported in openbaseManifest.
type SandboxPoolRef struct {
	pulumi.ResourceState

	Name         string
	Namespace    pulumi.StringOutput
	TemplateName pulumi.StringOutput
	IdleTTLSecs  pulumi.StringOutput
	MaxSandboxes pulumi.StringOutput
}

// LookupSandboxPool resolves a linkable k8s.SandboxPool by alias name from an openbase.LookupEnv ScopeRef.
func LookupSandboxPool(scope *core.ScopeRef, name string) *SandboxPoolRef {
	if scope == nil {
		return nil
	}
	alias := []string{name}
	return &SandboxPoolRef{
		Name:         name,
		Namespace:    scope.ManifestAttr("k8s-sandbox-pool", alias, "namespace"),
		TemplateName: scope.ManifestAttr("k8s-sandbox-pool", alias, "templateName"),
		IdleTTLSecs:  scope.ManifestAttr("k8s-sandbox-pool", alias, "idleTtlSecs"),
		MaxSandboxes: scope.ManifestAttr("k8s-sandbox-pool", alias, "maxSandboxes"),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up SandboxPool handle.
func (r *SandboxPoolRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "k8s-sandbox-pool"}
}

// Link returns the SANDBOX_* runtime bindings for the looked-up SandboxPool.
func (r *SandboxPoolRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "k8s-sandbox-pool",
		Attributes: map[string]pulumi.StringOutput{
			"namespace":    r.Namespace,
			"templateName": r.TemplateName,
			"idleTtlSecs":  r.IdleTTLSecs,
			"maxSandboxes": r.MaxSandboxes,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"SANDBOX_NAMESPACE":     r.Namespace,
					"SANDBOX_TEMPLATE_NAME": r.TemplateName,
					"SANDBOX_IDLE_TTL_SECS": r.IdleTTLSecs,
					"SANDBOX_MAX_COUNT":     r.MaxSandboxes,
				},
			}, nil
		},
	}
}

const (
	// DefaultSandboxMaxCount is the default ResourceQuota pod limit for a SandboxPool.
	DefaultSandboxMaxCount = 10
	// DefaultSandboxIdleTTLSecs is the default idle hibernation/cleanup TTL recorded on SandboxTemplate.
	DefaultSandboxIdleTTLSecs = 900
	// DefaultSandboxServiceAccount is the least-privilege ServiceAccount assigned to sandbox pods.
	DefaultSandboxServiceAccount = "sandbox-runner"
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

// SandboxPoolArgs configures an isolated agent sandbox pool backed by kubernetes-sigs/agent-sandbox.
type SandboxPoolArgs struct {
	// Cluster supplies the target *k8s.Cluster or *k8s.ClusterRef from k8s.LookupCluster.
	Cluster ClusterInput
	// ProjectName overrides ctx.Project() in canonical naming, namespace naming, and OpenBase labels.
	ProjectName string
	// Repo records the source repository slug in canonical OpenBase labels.
	Repo string
	// Environment overrides ctx.Stack() when resolving the deployment tier (dev, stage, prod, preview-*).
	Environment string
	// Kind overrides the default "k8s-sandbox-pool" kind stored in openbaseManifest.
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
	// MaxSandboxes caps concurrent pods in the isolated sandbox Namespace via ResourceQuota (defaults to 10).
	MaxSandboxes int
	// IdleTTLSecs records the idle hibernation/cleanup TTL in seconds on the SandboxTemplate (defaults to 900).
	IdleTTLSecs int
	// Resources optionally overrides per-sandbox pod CPU/memory requests and limits (defaults to Cluster policy).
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

	// Provider is the Pulumi Kubernetes provider escape hatch targeting the owning cluster.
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

// NewSandboxPool provisions an isolated Kubernetes sandbox pool satisfying core.StatelessResource.
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error) {
	if args == nil {
		args = &SandboxPoolArgs{}
	}
	if args.Cluster == nil {
		return nil, ErrClusterRequired
	}
	if args.BaseImage == nil {
		return nil, ErrImageRequired
	}
	spec := normalizeSandboxPoolArgs(*args)
	clusterData := spec.Cluster.k8sClusterValues()
	res := &SandboxPool{
		MaxSandboxes: spec.MaxSandboxes,
		IdleTTLSecs:  spec.IdleTTLSecs,
	}
	meta, err := core.InitStateless(ctx, "openbase:k8s:SandboxPool", "k8s-sandbox-pool", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     spec.ProjectName,
		Repo:        spec.Repo,
		Environment: spec.Environment,
		Kind:        spec.Kind,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionSandboxPool(ctx, name, meta, spec, clusterData, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildSandboxPoolLink(meta, res))
	return res, registerSandboxPoolOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

var defaultBlockedEgressCIDRs = []string{
	"169.254.0.0/16", // Cloud metadata (169.254.169.254) and link-local
	"10.0.0.0/8",     // Cluster pod/service and internal VPC CIDR range
	"172.16.0.0/12",  // Cluster pod/service and internal Docker/VPC CIDR range
	"192.168.0.0/16", // Private LAN / internal cluster CIDR range
	"100.64.0.0/10",  // CGNAT / overlay CIDR range
}

func normalizeSandboxPoolArgs(spec SandboxPoolArgs) SandboxPoolArgs {
	if spec.MaxSandboxes <= 0 {
		spec.MaxSandboxes = DefaultSandboxMaxCount
	}
	if spec.IdleTTLSecs <= 0 {
		spec.IdleTTLSecs = DefaultSandboxIdleTTLSecs
	}
	return spec
}

func provisionSandboxPool(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec SandboxPoolArgs,
	clusterData k8sClusterData,
	res *SandboxPool,
) error {
	if err := checkClusterProjectAllowed(meta.Project, clusterData); err != nil {
		return err
	}
	prov, err := resolveClusterProvider(ctx, clusterData)
	if err != nil {
		return err
	}
	res.Provider = prov
	nsName := core.BoundedName(meta.CanonicalName, 63)
	res.Namespace = nsName
	res.TemplateName = enforceRemoteClusterProjectAllowed(meta.Project, clusterData, pulumi.String(meta.CanonicalName).ToStringOutput())
	res.RuntimeClassName = pulumi.String(spec.RuntimeClassName).ToStringOutput()
	res.ServiceAccountName = pulumi.String(DefaultSandboxServiceAccount).ToStringOutput()

	labels := canonicalK8sLabels(meta, spec.ExtraLabels)
	labels["openbase-sandbox-pool"] = pulumi.String(core.BoundedName(name, 63))

	ns, err := corev1.NewNamespace(ctx, name+"-ns", &corev1.NamespaceArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:   pulumi.String(nsName),
			Labels: labels,
		},
	}, pulumi.Parent(res), pulumi.Provider(prov))
	if err != nil {
		return err
	}
	res.NamespaceResource = ns

	if err := createSandboxNamespacePolicies(ctx, name, nsName, spec, clusterData, labels, prov, ns, res); err != nil {
		return err
	}
	return createSandboxTemplate(ctx, name, meta, nsName, spec, clusterData, labels, prov, ns, res)
}

func createSandboxNamespacePolicies(
	ctx *pulumi.Context,
	name, nsName string,
	spec SandboxPoolArgs,
	clusterData k8sClusterData,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	res *SandboxPool,
) error {
	lr, err := createSandboxLimitRange(ctx, name, nsName, spec, clusterData, labels, prov, ns, res)
	if err != nil {
		return err
	}
	res.LimitRange = lr

	quota, err := corev1.NewResourceQuota(ctx, name+"-quota", &corev1.ResourceQuotaArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("sandbox-quota"),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		Spec: &corev1.ResourceQuotaSpecArgs{
			Hard: pulumi.StringMap{
				"pods": pulumi.String(strconv.Itoa(spec.MaxSandboxes)),
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return err
	}
	res.ResourceQuota = quota

	if err := createSandboxRBAC(ctx, name, nsName, labels, prov, ns, res); err != nil {
		return err
	}
	np, err := createSandboxNetworkPolicy(ctx, name, nsName, spec, labels, prov, ns, res)
	if err != nil {
		return err
	}
	res.NetworkPolicy = np
	return nil
}

func createSandboxLimitRange(
	ctx *pulumi.Context,
	name, nsName string,
	spec SandboxPoolArgs,
	clusterData k8sClusterData,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	parent pulumi.Resource,
) (*corev1.LimitRange, error) {
	return corev1.NewLimitRange(ctx, name+"-lr", &corev1.LimitRangeArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("sandbox-defaults"),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		Spec: &corev1.LimitRangeSpecArgs{
			Limits: corev1.LimitRangeItemArray{
				&corev1.LimitRangeItemArgs{
					Type: pulumi.String("Container"),
					DefaultRequest: pulumi.StringMap{
						"cpu":    resolveResourceValue(resourcesOrEmpty(spec.Resources).CPURequest, clusterData.defaultCPURequest, DefaultCPURequest),
						"memory": resolveResourceValue(resourcesOrEmpty(spec.Resources).MemoryRequest, clusterData.defaultMemoryRequest, DefaultMemoryRequest),
					},
					Default: pulumi.StringMap{
						"cpu":    resolveResourceValue(resourcesOrEmpty(spec.Resources).CPULimit, clusterData.defaultCPULimit, DefaultCPULimit),
						"memory": resolveResourceValue(resourcesOrEmpty(spec.Resources).MemoryLimit, clusterData.defaultMemoryLimit, DefaultMemoryLimit),
					},
				},
			},
		},
	}, pulumi.Parent(parent), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
}

func createSandboxRBAC(
	ctx *pulumi.Context,
	name, nsName string,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	res *SandboxPool,
) error {
	sa, err := corev1.NewServiceAccount(ctx, name+"-sa", &corev1.ServiceAccountArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(DefaultSandboxServiceAccount),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		AutomountServiceAccountToken: pulumi.Bool(false),
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return err
	}
	res.ServiceAccount = sa

	// Least-privilege Role: read-only events inside this sandbox namespace only; zero access to secrets or other namespaces.
	role, err := rbacv1.NewRole(ctx, name+"-role", &rbacv1.RoleArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("sandbox-runner-role"),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		Rules: rbacv1.PolicyRuleArray{
			&rbacv1.PolicyRuleArgs{
				ApiGroups: pulumi.ToStringArray([]string{""}),
				Resources: pulumi.ToStringArray([]string{"events"}),
				Verbs:     pulumi.ToStringArray([]string{"get", "list"}),
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
	if err != nil {
		return err
	}
	res.Role = role

	rb, err := rbacv1.NewRoleBinding(ctx, name+"-rb", &rbacv1.RoleBindingArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("sandbox-runner-binding"),
			Namespace: pulumi.String(nsName),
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
				Namespace: pulumi.String(nsName),
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{sa, role}))
	if err != nil {
		return err
	}
	res.RoleBinding = rb
	return nil
}

func createSandboxNetworkPolicy(
	ctx *pulumi.Context,
	name, nsName string,
	spec SandboxPoolArgs,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	parent pulumi.Resource,
) (*networkingv1.NetworkPolicy, error) {
	egressRules := networkingv1.NetworkPolicyEgressRuleArray{
		// Permit DNS lookups strictly to kube-dns in kube-system.
		&networkingv1.NetworkPolicyEgressRuleArgs{
			To: networkingv1.NetworkPolicyPeerArray{
				&networkingv1.NetworkPolicyPeerArgs{
					NamespaceSelector: &metav1.LabelSelectorArgs{
						MatchLabels: pulumi.StringMap{"kubernetes.io/metadata.name": pulumi.String("kube-system")},
					},
					PodSelector: &metav1.LabelSelectorArgs{
						MatchLabels: pulumi.StringMap{"k8s-app": pulumi.String("kube-dns")},
					},
				},
			},
			Ports: networkingv1.NetworkPolicyPortArray{
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("UDP"), Port: pulumi.Int(53)},
				&networkingv1.NetworkPolicyPortArgs{Protocol: pulumi.String("TCP"), Port: pulumi.Int(53)},
			},
		},
	}
	egressRules = append(egressRules, buildSandboxCIDREgressRules(spec.EgressAllowCIDRs)...)

	return networkingv1.NewNetworkPolicy(ctx, name+"-netpol", &networkingv1.NetworkPolicyArgs{
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String("sandbox-isolation"),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
		},
		Spec: &networkingv1.NetworkPolicySpecArgs{
			PodSelector: &metav1.LabelSelectorArgs{},
			PolicyTypes: pulumi.ToStringArray([]string{"Ingress", "Egress"}),
			// Empty Ingress denies all external and cross-namespace inbound connections to sandbox pods.
			Ingress: networkingv1.NetworkPolicyIngressRuleArray{},
			Egress:  egressRules,
		},
	}, pulumi.Parent(parent), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns}))
}

func buildSandboxCIDREgressRules(allowCIDRs []string) networkingv1.NetworkPolicyEgressRuleArray {
	if len(allowCIDRs) == 0 {
		return networkingv1.NetworkPolicyEgressRuleArray{
			&networkingv1.NetworkPolicyEgressRuleArgs{
				To: networkingv1.NetworkPolicyPeerArray{
					&networkingv1.NetworkPolicyPeerArgs{
						IpBlock: &networkingv1.IPBlockArgs{
							Cidr:   pulumi.String("0.0.0.0/0"),
							Except: pulumi.ToStringArray(defaultBlockedEgressCIDRs),
						},
					},
				},
			},
		}
	}
	peers := make(networkingv1.NetworkPolicyPeerArray, 0, len(allowCIDRs))
	for _, raw := range allowCIDRs {
		cidr := strings.TrimSpace(raw)
		if cidr == "" {
			continue
		}
		peers = append(peers, &networkingv1.NetworkPolicyPeerArgs{
			IpBlock: &networkingv1.IPBlockArgs{
				Cidr:   pulumi.String(cidr),
				Except: pulumi.ToStringArray([]string{"169.254.169.254/32"}),
			},
		})
	}
	return networkingv1.NetworkPolicyEgressRuleArray{
		&networkingv1.NetworkPolicyEgressRuleArgs{To: peers},
	}
}

func createSandboxTemplate(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	nsName string,
	spec SandboxPoolArgs,
	clusterData k8sClusterData,
	labels pulumi.StringMap,
	prov *kubernetes.Provider,
	ns *corev1.Namespace,
	res *SandboxPool,
) error {
	container := map[string]any{
		"name":  "sandbox",
		"image": spec.BaseImage,
		"resources": map[string]any{
			"requests": map[string]any{
				"cpu":    resolveResourceValue(resourcesOrEmpty(spec.Resources).CPURequest, clusterData.defaultCPURequest, DefaultCPURequest),
				"memory": resolveResourceValue(resourcesOrEmpty(spec.Resources).MemoryRequest, clusterData.defaultMemoryRequest, DefaultMemoryRequest),
			},
			"limits": map[string]any{
				"cpu":    resolveResourceValue(resourcesOrEmpty(spec.Resources).CPULimit, clusterData.defaultCPULimit, DefaultCPULimit),
				"memory": resolveResourceValue(resourcesOrEmpty(spec.Resources).MemoryLimit, clusterData.defaultMemoryLimit, DefaultMemoryLimit),
			},
		},
		"securityContext": map[string]any{
			"allowPrivilegeEscalation": false,
			"capabilities":             map[string]any{"drop": []string{"ALL"}},
		},
	}
	if len(spec.Command) > 0 {
		container["command"] = spec.Command
	}
	if len(spec.ContainerArgs) > 0 {
		container["args"] = spec.ContainerArgs
	}

	podSpec := map[string]any{
		"serviceAccountName":           DefaultSandboxServiceAccount,
		"automountServiceAccountToken": false,
		"containers":                   []any{container},
	}
	if strings.TrimSpace(spec.RuntimeClassName) != "" {
		podSpec["runtimeClassName"] = strings.TrimSpace(spec.RuntimeClassName)
	}
	if len(spec.NodeSelector) > 0 {
		podSpec["nodeSelector"] = spec.NodeSelector
	}
	if len(spec.Tolerations) > 0 {
		podSpec["tolerations"] = buildSandboxTolerations(spec.Tolerations)
	}

	tmpl, err := apiextensions.NewCustomResource(ctx, name+"-template", &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("extensions.agents.x-k8s.io/v1beta1"),
		Kind:       pulumi.String("SandboxTemplate"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(meta.CanonicalName),
			Namespace: pulumi.String(nsName),
			Labels:    labels,
			Annotations: pulumi.StringMap{
				"openbase.io/idle-ttl-secs": pulumi.String(strconv.Itoa(spec.IdleTTLSecs)),
				"openbase.io/max-sandboxes": pulumi.String(strconv.Itoa(spec.MaxSandboxes)),
			},
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"networkPolicyManagement": "Unmanaged",
				"podTemplate": map[string]any{
					"metadata": map[string]any{"labels": labels},
					"spec":     podSpec,
				},
			},
		},
	}, pulumi.Parent(res), pulumi.Provider(prov), pulumi.DependsOn([]pulumi.Resource{ns, res.ServiceAccount, res.NetworkPolicy}))
	if err != nil {
		return err
	}
	res.SandboxTemplate = tmpl
	return nil
}

func buildSandboxTolerations(in []Toleration) []map[string]any {
	out := make([]map[string]any, 0, len(in))
	for _, t := range in {
		op := defaultK8sStr(t.Operator, "Equal")
		entry := map[string]any{
			"key":      t.Key,
			"operator": op,
		}
		if op == "Equal" && t.Value != "" {
			entry["value"] = t.Value
		}
		if t.Effect != "" {
			entry["effect"] = t.Effect
		}
		out = append(out, entry)
	}
	return out
}

func buildSandboxPoolLink(meta core.ResourceMeta, res *SandboxPool) core.LinkDescriptor {
	nsOut := pulumi.String(res.Namespace).ToStringOutput()
	maxOut := pulumi.String(strconv.Itoa(res.MaxSandboxes)).ToStringOutput()
	ttlOut := pulumi.String(strconv.Itoa(res.IdleTTLSecs)).ToStringOutput()
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"namespace":          nsOut,
			"templateName":       res.TemplateName,
			"runtimeClassName":   res.RuntimeClassName,
			"serviceAccountName": res.ServiceAccountName,
			"maxSandboxes":       maxOut,
			"idleTtlSecs":        ttlOut,
		},
		StackExports: map[string]pulumi.Input{
			"sandboxNamespace":    nsOut,
			"sandboxTemplateName": res.TemplateName,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"SANDBOX_NAMESPACE":     nsOut,
					"SANDBOX_TEMPLATE_NAME": res.TemplateName,
					"SANDBOX_IDLE_TTL_SECS": ttlOut,
					"SANDBOX_MAX_COUNT":     maxOut,
				},
			}, nil
		},
	}
}

func registerSandboxPoolOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *SandboxPool) error {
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
