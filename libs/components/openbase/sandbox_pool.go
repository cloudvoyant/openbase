package openbase

import (
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatelessResource = (*SandboxPool)(nil)
	_ core.Resource          = (*SandboxPoolRef)(nil)
)

// SandboxPoolArgs configures a portable isolated agent sandbox pool with automatic cluster placement.
type SandboxPoolArgs struct {
	// Cluster optionally overrides the target *openbase.ManagedCluster or *openbase.ManagedClusterRef directly (highest placement precedence).
	Cluster ManagedClusterInput
	// ClusterName optionally selects a named cluster from DefaultPlatform(ctx).
	ClusterName string
	// ProjectName overrides ctx.Project() in canonical naming and OpenBase labels.
	ProjectName string
	// Repo records the source repository slug in canonical OpenBase labels.
	Repo string
	// Environment overrides ctx.Stack() when resolving the deployment tier (dev, stage, prod, preview-*).
	Environment string
	// Kind overrides the default "openbase-sandbox-pool" kind stored in openbaseManifest.
	Kind string
	// RuntimeClassName selects the sandbox isolation runtime ("gvisor", "kata", or "" for default containerd).
	RuntimeClassName string
	// NodeSelector constrains sandbox pods to matching nodes.
	NodeSelector map[string]string
	// Tolerations permits sandbox pods to schedule onto tainted sandbox node pools.
	Tolerations []k8s.Toleration
	// BaseImage sets the default container image used by the SandboxTemplate.
	BaseImage pulumi.StringInput
	// Command optionally sets the default sandbox container entrypoint.
	Command []string
	// ContainerArgs optionally sets the default sandbox container arguments.
	ContainerArgs []string
	// MaxSandboxes caps concurrent pods in the isolated sandbox namespace (defaults to 10).
	MaxSandboxes int
	// IdleTTLSecs sets the idle hibernation/cleanup TTL in seconds (defaults to 900).
	IdleTTLSecs int
	// Resources optionally overrides per-sandbox CPU/memory requests and limits.
	Resources *k8s.ResourceLimits
	// EgressAllowCIDRs overrides allowed external egress CIDRs.
	EgressAllowCIDRs []string
	// ExtraLabels appends additional labels onto sandbox pool resources.
	ExtraLabels map[string]string
}

// SandboxPool is the provisioned isolated agent sandbox pool handle with a K8s() escape hatch.
type SandboxPool struct {
	pulumi.ResourceState
	core.StatelessMeta

	// Namespace is the isolated sandbox namespace ("<project>-<env>-<name>").
	Namespace string
	// TemplateName is the provisioned SandboxTemplate name.
	TemplateName pulumi.StringOutput
	// RuntimeClassName is the configured RuntimeClassName.
	RuntimeClassName pulumi.StringOutput
	// ServiceAccountName is the least-privilege service account assigned to sandbox pods.
	ServiceAccountName pulumi.StringOutput
	// MaxSandboxes is the enforced pod cap.
	MaxSandboxes int
	// IdleTTLSecs is the configured idle TTL in seconds.
	IdleTTLSecs int

	k8sPool *k8s.SandboxPool
}

// SandboxPoolRef provides typed, linkable cross-stack access to an openbase.SandboxPool (or legacy k8s.SandboxPool).
type SandboxPoolRef struct {
	pulumi.ResourceState

	// Name is the logical sandbox pool name.
	Name string
	// Namespace is the isolated sandbox namespace read from openbaseManifest.
	Namespace pulumi.StringOutput
	// TemplateName is the SandboxTemplate name read from openbaseManifest.
	TemplateName pulumi.StringOutput
	// IdleTTLSecs is the idle TTL string read from openbaseManifest.
	IdleTTLSecs pulumi.StringOutput
	// MaxSandboxes is the pod cap string read from openbaseManifest.
	MaxSandboxes pulumi.StringOutput

	k8sRef *k8s.SandboxPoolRef
}

// NewSandboxPool provisions an isolated agent sandbox pool using automatic 4-step cluster placement.
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error) {
	if args == nil {
		args = &SandboxPoolArgs{}
	}
	spec := *args
	target, err := resolveTargetCluster(ctx, spec.Cluster, spec.ClusterName)
	if err != nil {
		return nil, err
	}

	res := &SandboxPool{}
	meta, err := core.InitStateless(ctx, "openbase:openbase:SandboxPool", "openbase-sandbox-pool", res, &res.StatelessMeta, core.StatelessSpec{
		Name: name, Project: spec.ProjectName, Repo: spec.Repo, Environment: spec.Environment, Kind: spec.Kind,
	}, opts...)
	if err != nil {
		return nil, err
	}

	k8sPool, err := k8s.NewSandboxPool(ctx, name, &k8s.SandboxPoolArgs{
		Cluster:             target.k8sInput,
		ProjectName:         spec.ProjectName,
		Repo:                spec.Repo,
		Environment:         spec.Environment,
		Kind:                meta.Kind,
		RuntimeClassName:    spec.RuntimeClassName,
		NodeSelector:        spec.NodeSelector,
		Tolerations:         spec.Tolerations,
		BaseImage:           spec.BaseImage,
		Command:             spec.Command,
		ContainerArgs:       spec.ContainerArgs,
		MaxSandboxes:        spec.MaxSandboxes,
		IdleTTLSecs:         spec.IdleTTLSecs,
		Resources:           spec.Resources,
		EgressAllowCIDRs:    spec.EgressAllowCIDRs,
		ExtraLabels:         spec.ExtraLabels,
		SkipManifestPublish: true,
	}, pulumi.Parent(res))
	if err != nil {
		return nil, err
	}

	res.k8sPool = k8sPool
	res.Namespace = k8sPool.Namespace
	res.TemplateName = k8sPool.TemplateName
	res.RuntimeClassName = k8sPool.RuntimeClassName
	res.ServiceAccountName = k8sPool.ServiceAccountName
	res.MaxSandboxes = k8sPool.MaxSandboxes
	res.IdleTTLSecs = k8sPool.IdleTTLSecs

	desc := k8sPool.Link()
	desc.Name = meta.Name
	desc.Kind = meta.Kind
	res.PublishLink(ctx, desc)
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName":      pulumi.String(meta.CanonicalName),
		"namespace":          pulumi.String(res.Namespace),
		"templateName":       res.TemplateName,
		"runtimeClassName":   res.RuntimeClassName,
		"serviceAccountName": res.ServiceAccountName,
		"maxSandboxes":       pulumi.Int(res.MaxSandboxes),
		"idleTtlSecs":        pulumi.Int(res.IdleTTLSecs),
	})
}

// LookupSandboxPool resolves a linkable openbase.SandboxPool (or legacy k8s.SandboxPool) by alias name.
func LookupSandboxPool(scope *core.ScopeRef, name string) *SandboxPoolRef {
	if scope == nil {
		return nil
	}
	kRef := k8s.LookupSandboxPool(scope, name)
	return &SandboxPoolRef{
		Name:         name,
		Namespace:    kRef.Namespace,
		TemplateName: kRef.TemplateName,
		IdleTTLSecs:  kRef.IdleTTLSecs,
		MaxSandboxes: kRef.MaxSandboxes,
		k8sRef:       kRef,
	}
}

// K8s returns the underlying *k8s.SandboxPool escape hatch on Kubernetes-backed clusters.
func (p *SandboxPool) K8s() *k8s.SandboxPool {
	if p == nil {
		return nil
	}
	return p.k8sPool
}

// OpenBaseMeta returns minimal metadata for the looked-up SandboxPool.
func (r *SandboxPoolRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "openbase-sandbox-pool"}
}

// Link returns the SANDBOX_* runtime bindings for the looked-up SandboxPool.
func (r *SandboxPoolRef) Link() core.LinkDescriptor {
	if r == nil || r.k8sRef == nil {
		return core.LinkDescriptor{}
	}
	desc := r.k8sRef.Link()
	desc.Kind = "openbase-sandbox-pool"
	return desc
}
