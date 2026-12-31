package core

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

// Public API -----------------------------------------------------------------

const (
	// ManifestOutputKey is the structured stack output key written by OpenBase components on a stack.
	ManifestOutputKey = "openbaseManifest"
	// DefaultPlatformProject is the default Pulumi project name for the organization platform stack (<org>/openbase/platform).
	DefaultPlatformProject = "openbase"
	// DefaultPlatformStack is the default Pulumi stack name for the organization platform stack (<org>/openbase/platform).
	DefaultPlatformStack = "platform"
	// PlatformStackEnvVar overrides the default platform stack coordinate ("<org>/<project>/<stack>") via environment variable.
	PlatformStackEnvVar = "OPENBASE_PLATFORM_STACK"
	// DefaultPlatformStackRefName is the logical Pulumi resource name of the memoized platform StackReference.
	DefaultPlatformStackRefName = "openbase-platform-ref"
	// DefaultSharedStackRefName is the logical Pulumi resource name of the memoized shared StackReference.
	DefaultSharedStackRefName = "openbase-shared-ref"
)

var (
	// ErrAmbiguousResource reports multiple manifest entries of the same kind when no explicit name or single Default was found.
	ErrAmbiguousResource = errors.New("core: ambiguous manifest resource")
	// ErrDuplicateClusterName reports two clusters registered with the same name within a stack or across platform and shared tiers.
	ErrDuplicateClusterName = errors.New("core: duplicate cluster name")
	// ErrMultipleDefaultClusters reports more than one cluster marked Default: true within a stack or manifest.
	ErrMultipleDefaultClusters = errors.New("core: multiple default clusters")
)

// DefaultPlatform returns the per-ctx memoized ScopeRef for the organization platform stack (defaulting to "<org>/openbase/platform").
// Override via stackRef[0], Pulumi config "openbase:platformStack", or env OPENBASE_PLATFORM_STACK.
func DefaultPlatform(ctx *pulumi.Context, stackRef ...string) (*ScopeRef, error) {
	if ctx == nil {
		return nil, nil
	}
	explicit := firstNonEmpty(stackRef)
	ref := resolveDefaultPlatformStack(ctx, explicit)
	return memoizedScopeRef(ctx, "platform", ref, DefaultPlatformStackRefName)
}

// DefaultShared returns the per-ctx memoized ScopeRef for the current project's shared stack (defaulting to "<org>/<project>-shared/shared").
func DefaultShared(ctx *pulumi.Context, stackRef ...string) (*ScopeRef, error) {
	if ctx == nil {
		return nil, nil
	}
	explicit := firstNonEmpty(stackRef)
	ref := resolveDefaultSharedStack(ctx, explicit)
	return memoizedScopeRef(ctx, "shared", ref, DefaultSharedStackRefName)
}

// RegisterLocalPlatform binds an in-memory ScopeRef as the memoized DefaultPlatform for ctx (for single-process tests and composition).
func RegisterLocalPlatform(ctx *pulumi.Context, scope *ScopeRef) {
	registerLocalScope(ctx, "platform", scope)
}

// RegisterLocalShared binds an in-memory ScopeRef as the memoized DefaultShared for ctx (for single-process tests and composition).
func RegisterLocalShared(ctx *pulumi.Context, scope *ScopeRef) {
	registerLocalScope(ctx, "shared", scope)
}

// RecordClusterRegistration enforces fail-fast uniqueness for cluster names and Default: true markers within a single stack run.
func RecordClusterRegistration(ctx *pulumi.Context, name string, isDefault bool) error {
	if ctx == nil || strings.TrimSpace(name) == "" {
		return nil
	}
	clusterRegMu.Lock()
	defer clusterRegMu.Unlock()
	reg, ok := clusterRegistries[ctx]
	if !ok {
		reg = &ctxClusterRegistry{names: map[string]bool{}}
		clusterRegistries[ctx] = reg
	}
	if reg.names[name] {
		return fmt.Errorf("%w: cluster %q is already registered in this stack", ErrDuplicateClusterName, name)
	}
	if isDefault && reg.defaultName != "" {
		return fmt.Errorf("%w: both %q and %q are marked Default: true in this stack", ErrMultipleDefaultClusters, reg.defaultName, name)
	}
	reg.names[name] = true
	if isDefault {
		reg.defaultName = name
	}
	return nil
}

// CheckCrossTierClusterConflict fails fast when a dedicated cluster in shared uses the same name as a cluster exported in platform.
func CheckCrossTierClusterConflict(plat *ScopeRef, clusterName string, passThrough pulumi.StringOutput) pulumi.StringOutput {
	if plat == nil || strings.TrimSpace(clusterName) == "" {
		return passThrough
	}
	existing := plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, []string{clusterName}, "clusterId", "")
	return pulumi.All(existing, passThrough).ApplyT(func(vals []any) (string, error) {
		platClusterID, _ := vals[0].(string)
		val, _ := vals[1].(string)
		if strings.TrimSpace(platClusterID) != "" {
			return "", fmt.Errorf("%w: dedicated shared cluster %q collides with platform cluster %q; pick a distinct name", ErrDuplicateClusterName, clusterName, clusterName)
		}
		return val, nil
	}).(pulumi.StringOutput)
}

// DefaultBranchFrom returns the conventional parent branch ("prod" on stage when stageFromProd is true, "dev" on preview-*).
func DefaultBranchFrom(env Environment, explicit string, stageFromProd bool) string {
	if explicit != "" {
		return explicit
	}
	if stageFromProd && env == EnvStage {
		return string(EnvProd)
	}
	if env.IsPreview() {
		return string(EnvDev)
	}
	return ""
}

// DefaultBranchStackRef formats "<org>/<project>/<branchFrom>" when branchFrom is non-empty and explicitRef is empty.
func DefaultBranchStackRef(ctx *pulumi.Context, project, branchFrom, explicitRef string) string {
	if explicitRef != "" || branchFrom == "" || ctx == nil {
		return explicitRef
	}
	org := ctx.Organization()
	if org == "" {
		org = "organization"
	}
	proj := ctx.Project()
	if proj == "" {
		proj = project
	}
	return fmt.Sprintf("%s/%s/%s", org, proj, branchFrom)
}

// RecordStackExports exports non-colliding StackExports and updates openbaseManifest on ctx.
func RecordStackExports(ctx *pulumi.Context, desc LinkDescriptor) {
	if ctx == nil {
		return
	}
	exportTrackersMu.Lock()
	tr, ok := exportTrackers[ctx]
	if !ok {
		tr = &ctxExportTracker{exported: map[string]bool{}}
		exportTrackers[ctx] = tr
	}
	for k, v := range desc.StackExports {
		if tr.exported[k] {
			continue
		}
		tr.exported[k] = true
		ctx.Export(k, v)
	}
	if desc.Name != "" {
		tr.descriptors = append(tr.descriptors, desc)
	}
	descriptors := append([]LinkDescriptor(nil), tr.descriptors...)
	exportTrackersMu.Unlock()

	org := OrgScope(ctx.Organization())
	project := strings.TrimSuffix(ctx.Project(), "-shared")
	if project == "platform" || (project == DefaultPlatformProject && ctx.Stack() == DefaultPlatformStack) {
		project = ""
	}
	ctx.Export(ManifestOutputKey, BuildManifestMap(org, project, "", descriptors))
}

// RemoteGrantHandler binds IAM/access on a remote shared or platform resource referenced via ScopeRef.Resource(name).
type RemoteGrantHandler func(grantCtx LinkGrantContext, remote *RemoteResource) error

// RegisterRemoteGrantHandler registers an access-grant handler for a remote resource kind (e.g. "gcp-bucket").
func RegisterRemoteGrantHandler(kind string, fn RemoteGrantHandler) {
	remoteGrantMu.Lock()
	defer remoteGrantMu.Unlock()
	remoteGrantHandlers[kind] = fn
}

// ResolveParentAttr reads attrKey for the named resource from a parent stack's openbaseManifest, falling back to fallbackTopKey.
func ResolveParentAttr(sr *pulumi.StackReference, kind, name, attrKey, fallbackTopKey string) pulumi.StringOutput {
	if sr == nil {
		return pulumi.String("").ToStringOutput()
	}
	return NewStackScopeRef("", sr).ManifestAttr(kind, []string{name}, attrKey, fallbackTopKey)
}

// RemoteOption configures remote manifest lookup options for ScopeRef.Resource over a StackReference.
type RemoteOption func(*RemoteResource)

// WithRemoteKind specifies the remote resource kind (e.g. "gcp-bucket") so GrantAccess runs synchronously.
func WithRemoteKind(kind string) RemoteOption {
	return func(r *RemoteResource) { r.kind = kind }
}

// ScopeRef provides typed output and resource lookup over an in-memory map or a Pulumi StackReference.
type ScopeRef struct {
	stackName string
	sr        *pulumi.StackReference
	localAcc  map[string]AccountResource
	localRes  map[string]Resource
}

// NewStackScopeRef wraps a Pulumi StackReference for cross-stack lookups.
func NewStackScopeRef(stackName string, sr *pulumi.StackReference) *ScopeRef {
	return &ScopeRef{stackName: stackName, sr: sr}
}

// NewLocalAccountScopeRef wraps in-memory AccountResource handles for single-process composition and tests.
func NewLocalAccountScopeRef(stackName string, items map[string]AccountResource) *ScopeRef {
	return &ScopeRef{stackName: stackName, localAcc: items}
}

// NewLocalResourceScopeRef wraps in-memory Resource handles for single-process composition and tests.
func NewLocalResourceScopeRef(stackName string, items map[string]Resource) *ScopeRef {
	return &ScopeRef{stackName: stackName, localRes: items}
}

// StackName returns the StackReference identifier ("<org>/<project>/<stack>"), or "" when purely in-memory.
func (r *ScopeRef) StackName() string {
	if r == nil {
		return ""
	}
	return r.stackName
}

// StackReference returns the underlying Pulumi StackReference when backed by remote state.
func (r *ScopeRef) StackReference() *pulumi.StackReference {
	if r == nil {
		return nil
	}
	return r.sr
}

// ResolveStackReference returns r.StackReference() when non-nil, or creates a new StackReference for explicitRef.
func ResolveStackReference(ctx *pulumi.Context, resName string, ref *ScopeRef, explicitRef string) (*pulumi.StackReference, error) {
	if ref != nil && ref.sr != nil {
		return ref.sr, nil
	}
	stackName := explicitRef
	if stackName == "" && ref != nil {
		stackName = ref.stackName
	}
	if stackName == "" {
		return nil, nil
	}
	return pulumi.NewStackReference(ctx, resName, &pulumi.StackReferenceArgs{
		Name: pulumi.String(stackName),
	})
}

// Output reads a top-level stack output key as a StringOutput (returning "" when absent).
func (r *ScopeRef) Output(key string) pulumi.StringOutput {
	if r == nil || r.sr == nil {
		return pulumi.String("").ToStringOutput()
	}
	return r.sr.GetOutput(pulumi.String(key)).ApplyT(func(v any) string {
		if s, ok := v.(string); ok {
			return s
		}
		return ""
	}).(pulumi.StringOutput)
}

// ManifestAttr resolves attrKey for a manifest resource matching explicit name[0] or unique/default kind,
// falling back to fallbackTopKey when the stack has no manifest entries for kind.
func (r *ScopeRef) ManifestAttr(kind string, name []string, attrKey string, fallbackTopKey ...string) pulumi.StringOutput {
	return r.ManifestKindsAttr([]string{kind}, name, attrKey, fallbackTopKey...)
}

// ManifestKindsAttr resolves attrKey across one or more compatible manifest kinds (such as "openbase-cluster" and "k8s-cluster"),
// honoring explicit name[0], single match, or a unique Default: true entry while failing fast on ambiguity or multiple defaults.
func (r *ScopeRef) ManifestKindsAttr(kinds []string, name []string, attrKey string, fallbackTopKey ...string) pulumi.StringOutput {
	if r == nil {
		return pulumi.String("").ToStringOutput()
	}
	explicitName := firstNonEmpty(name)
	topKey := firstNonEmpty(fallbackTopKey)
	if len(fallbackTopKey) == 0 {
		topKey = attrKey
	}
	if r.sr == nil {
		return r.resolveLocalManifestAttr(kinds, explicitName, attrKey)
	}
	return r.resolveRemoteManifestAttr(kinds, explicitName, attrKey, topKey)
}

// ManifestKindsAttrByName resolves attrKey across kinds using a dynamic cluster/resource name Output (falling back to sole/Default:true when dynamicName resolves to "").
func (r *ScopeRef) ManifestKindsAttrByName(kinds []string, dynamicName pulumi.StringOutput, attrKey string, fallbackTopKey ...string) pulumi.StringOutput {
	if r == nil {
		return pulumi.String("").ToStringOutput()
	}
	if !isStringOutputSet(dynamicName) {
		return r.ManifestKindsAttr(kinds, nil, attrKey, fallbackTopKey...)
	}
	topKey := firstNonEmpty(fallbackTopKey)
	if len(fallbackTopKey) == 0 {
		topKey = attrKey
	}
	if r.sr == nil {
		return dynamicName.ApplyT(func(name string) (any, error) {
			return r.resolveLocalManifestAttr(kinds, strings.TrimSpace(name), attrKey), nil
		}).(pulumi.StringOutput)
	}
	manifestOut := r.sr.GetOutput(pulumi.String(ManifestOutputKey))
	fallbackOut := pulumi.String("").ToStringOutput()
	if topKey != "" {
		fallbackOut = r.Output(topKey)
	}
	return pulumi.All(dynamicName, manifestOut, fallbackOut).ApplyT(func(vals []any) (string, error) {
		name, _ := vals[0].(string)
		fallback, _ := vals[2].(string)
		return extractRemoteAttrValue(vals[1], kinds, strings.TrimSpace(name), attrKey, fallback)
	}).(pulumi.StringOutput)
}

// Resource returns a linkable RemoteResource handle for a named resource in the referenced stack.
func (r *ScopeRef) Resource(name string, opts ...RemoteOption) *RemoteResource {
	if r == nil {
		return nil
	}
	out := &RemoteResource{name: name, scope: r}
	if local, ok := r.localRes[name]; ok {
		out.local = local
	} else if acc, ok := r.localAcc[name]; ok {
		desc := acc.Link()
		out.localDesc = &desc
	}
	for _, opt := range opts {
		opt(out)
	}
	return out
}

// LookupManifestAttr reads a string attribute for a named resource inside a remote stack's openbaseManifest output.
func LookupManifestAttr(sr *pulumi.StackReference, resName, key string) pulumi.StringOutput {
	if sr == nil || resName == "" || key == "" {
		return pulumi.String("").ToStringOutput()
	}
	return lookupManifestMapField(sr, resName, "attributes", key)
}

// RemoteResource adapts a resource exported in a remote stack into a local core.Resource for Links.
type RemoteResource struct {
	pulumi.ResourceState
	name      string
	kind      string
	scope     *ScopeRef
	local     Resource
	localDesc *LinkDescriptor
}

// Name returns the resource's logical name inside the referenced stack.
func (r *RemoteResource) Name() string { return r.name }

// OpenBaseMeta returns synthetic shared metadata for the remote resource.
func (r *RemoteResource) OpenBaseMeta() ResourceMeta {
	if r.local != nil {
		return r.local.OpenBaseMeta()
	}
	return ResourceMeta{Name: r.name, Kind: r.kind, Environment: EnvShared}
}

// Link reconstructs a LinkDescriptor from in-memory state or the referenced stack's openbaseManifest output.
func (r *RemoteResource) Link() LinkDescriptor {
	if r.local != nil {
		return r.local.Link()
	}
	if r.localDesc != nil {
		return *r.localDesc
	}
	return r.remoteManifestLink()
}

// Attr reads an attribute exported in the remote resource's manifest entry.
func (r *RemoteResource) Attr(key string) pulumi.StringOutput {
	if r == nil {
		return pulumi.String("").ToStringOutput()
	}
	if r.local != nil {
		if out, ok := r.local.Link().Attributes[key]; ok {
			return out
		}
	}
	if r.localDesc != nil {
		if out, ok := r.localDesc.Attributes[key]; ok {
			return out
		}
	}
	if r.scope == nil || r.scope.sr == nil {
		return pulumi.String("").ToStringOutput()
	}
	return lookupManifestMapField(r.scope.sr, r.name, "attributes", key)
}

// BuildManifestMap serializes LinkDescriptors into the openbaseManifest Pulumi output map.
func BuildManifestMap(org, project, platformStack string, descriptors []LinkDescriptor) pulumi.Map {
	resources := pulumi.Map{}
	for _, d := range descriptors {
		if d.Name == "" {
			continue
		}
		resources[d.Name] = pulumi.Map{
			"kind":       pulumi.String(d.Kind),
			"attributes": toOutputMap(d.Attributes),
		}
	}
	return pulumi.Map{
		"org":           pulumi.String(org),
		"project":       pulumi.String(project),
		"platformStack": pulumi.String(platformStack),
		"resources":     resources,
	}
}

// Private helpers ------------------------------------------------------------

type ctxExportTracker struct {
	exported    map[string]bool
	descriptors []LinkDescriptor
}

type ctxClusterRegistry struct {
	names       map[string]bool
	defaultName string
}

var (
	exportTrackersMu sync.Mutex
	exportTrackers   = map[*pulumi.Context]*ctxExportTracker{}

	scopeMemoMu   sync.Mutex
	memoScopeRefs = map[*pulumi.Context]map[string]*ScopeRef{}

	clusterRegMu      sync.Mutex
	clusterRegistries = map[*pulumi.Context]*ctxClusterRegistry{}

	remoteGrantMu       sync.RWMutex
	remoteGrantHandlers = map[string]RemoteGrantHandler{}
)

func resolveDefaultPlatformStack(ctx *pulumi.Context, explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	if cfgVal := strings.TrimSpace(config.New(ctx, "openbase").Get("platformStack")); cfgVal != "" {
		return cfgVal
	}
	if cfgVal := strings.TrimSpace(config.New(ctx, "").Get("platformStack")); cfgVal != "" {
		return cfgVal
	}
	if envVal := strings.TrimSpace(os.Getenv(PlatformStackEnvVar)); envVal != "" {
		return envVal
	}
	stackOrg := strings.TrimSpace(ctx.Organization())
	if stackOrg == "" {
		stackOrg = "organization"
	}
	return fmt.Sprintf("%s/%s/%s", stackOrg, DefaultPlatformProject, DefaultPlatformStack)
}

func resolveDefaultSharedStack(ctx *pulumi.Context, explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return strings.TrimSpace(explicit)
	}
	stackOrg := strings.TrimSpace(ctx.Organization())
	if stackOrg == "" {
		stackOrg = "organization"
	}
	proj := ResolveProject(ctx, "")
	return fmt.Sprintf("%s/%s-shared/shared", stackOrg, proj)
}

func registerLocalScope(ctx *pulumi.Context, tier string, scope *ScopeRef) {
	if ctx == nil || scope == nil {
		return
	}
	scopeMemoMu.Lock()
	defer scopeMemoMu.Unlock()
	byKey, ok := memoScopeRefs[ctx]
	if !ok {
		byKey = map[string]*ScopeRef{}
		memoScopeRefs[ctx] = byKey
	}
	byKey[tier+":local"] = scope
}

func memoizedScopeRef(ctx *pulumi.Context, tier, stackName, logicalName string) (*ScopeRef, error) {
	scopeMemoMu.Lock()
	byKey, ok := memoScopeRefs[ctx]
	if !ok {
		byKey = map[string]*ScopeRef{}
		memoScopeRefs[ctx] = byKey
	}
	if local, hasLocal := byKey[tier+":local"]; hasLocal {
		scopeMemoMu.Unlock()
		return local, nil
	}
	cacheKey := tier + ":" + stackName
	if existing, found := byKey[cacheKey]; found {
		scopeMemoMu.Unlock()
		return existing, nil
	}
	// If another default ref for the same tier already exists with a different stackName, give the extra StackReference a distinct logical name.
	resName := logicalName
	if hasTierRef(byKey, tier) {
		resName = BoundedName(logicalName+"-"+sanitizeScopeRefName(stackName), 63)
	}
	scopeMemoMu.Unlock()

	sr, err := pulumi.NewStackReference(ctx, resName, &pulumi.StackReferenceArgs{
		Name: pulumi.String(stackName),
	})
	if err != nil {
		return nil, err
	}
	scope := NewStackScopeRef(stackName, sr)
	scopeMemoMu.Lock()
	memoScopeRefs[ctx][cacheKey] = scope
	scopeMemoMu.Unlock()
	return scope, nil
}

func hasTierRef(byKey map[string]*ScopeRef, tier string) bool {
	prefix := tier + ":"
	for k := range byKey {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func sanitizeScopeRefName(ref string) string {
	return strings.NewReplacer("/", "-", ":", "-", "_", "-").Replace(strings.ToLower(ref))
}

func firstNonEmpty(vals []string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (r *ScopeRef) resolveLocalManifestAttr(kinds []string, explicitName, attrKey string) pulumi.StringOutput {
	desc, err := r.selectLocalDescriptor(kinds, explicitName)
	if err != nil {
		return pulumi.String("").ToStringOutput().ApplyT(func(string) (string, error) {
			return "", err
		}).(pulumi.StringOutput)
	}
	if out, ok := desc.Attributes[attrKey]; ok {
		return out
	}
	return pulumi.String("").ToStringOutput()
}

func (r *ScopeRef) selectLocalDescriptor(kinds []string, explicitName string) (LinkDescriptor, error) {
	if explicitName != "" {
		if acc, ok := r.localAcc[explicitName]; ok {
			return acc.Link(), nil
		}
		if res, ok := r.localRes[explicitName]; ok {
			return res.Link(), nil
		}
		return LinkDescriptor{}, nil
	}
	matches, names := r.collectLocalDescriptorsByKinds(kinds)
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		return selectDefaultLocalDescriptor(kinds[0], matches, names)
	}
	return LinkDescriptor{}, nil
}

func selectDefaultLocalDescriptor(kindLabel string, matches []LinkDescriptor, names []string) (LinkDescriptor, error) {
	var defaults []LinkDescriptor
	var defaultNames []string
	for i, d := range matches {
		if isLocalDescriptorDefault(d) {
			defaults = append(defaults, d)
			defaultNames = append(defaultNames, names[i])
		}
	}
	if len(defaults) == 1 {
		return defaults[0], nil
	}
	if len(defaults) > 1 {
		return LinkDescriptor{}, fmt.Errorf("%w: multiple default %s entries (%s)", ErrMultipleDefaultClusters, kindLabel, strings.Join(defaultNames, ", "))
	}
	return LinkDescriptor{}, fmt.Errorf("%w: multiple %s entries (%s); pass explicit name", ErrAmbiguousResource, kindLabel, strings.Join(names, ", "))
}

func isLocalDescriptorDefault(d LinkDescriptor) bool {
	if out, ok := d.Attributes["default"]; ok && isStringOutputSet(out) {
		// Local descriptors in tests typically wrap literal pulumi.String("true").
		return strings.Contains(fmt.Sprintf("%v", out), "true")
	}
	return false
}

func (r *ScopeRef) collectLocalDescriptorsByKinds(kinds []string) ([]LinkDescriptor, []string) {
	type namedDesc struct {
		name string
		desc LinkDescriptor
	}
	var items []namedDesc
	for k, acc := range r.localAcc {
		if d := acc.Link(); slices.Contains(kinds, d.Kind) {
			items = append(items, namedDesc{name: k, desc: d})
		}
	}
	for k, res := range r.localRes {
		if d := res.Link(); slices.Contains(kinds, d.Kind) {
			items = append(items, namedDesc{name: k, desc: d})
		}
	}
	slices.SortFunc(items, func(a, b namedDesc) int { return strings.Compare(a.name, b.name) })
	matches := make([]LinkDescriptor, len(items))
	names := make([]string, len(items))
	for i, it := range items {
		matches[i] = it.desc
		names[i] = it.name
	}
	return matches, names
}

func (r *ScopeRef) resolveRemoteManifestAttr(kinds []string, explicitName, attrKey, topKey string) pulumi.StringOutput {
	manifestOut := r.sr.GetOutput(pulumi.String(ManifestOutputKey))
	fallbackOut := pulumi.String("").ToStringOutput()
	if topKey != "" {
		fallbackOut = r.Output(topKey)
	}
	return pulumi.All(manifestOut, fallbackOut).ApplyT(func(vals []any) (string, error) {
		fallback, _ := vals[1].(string)
		return extractRemoteAttrValue(vals[0], kinds, explicitName, attrKey, fallback)
	}).(pulumi.StringOutput)
}

func extractRemoteAttrValue(manifestRoot any, kinds []string, explicitName, attrKey, fallback string) (string, error) {
	resources := extractManifestResourcesMap(manifestRoot)
	matches, names := filterManifestEntriesByKinds(resources, kinds)
	if explicitName != "" {
		if entry, ok := resources[explicitName].(map[string]any); ok {
			if v := readManifestEntryAttr(entry, attrKey); v != "" {
				return v, nil
			}
			if len(matches) <= 1 && fallback != "" {
				return fallback, nil
			}
			return "", nil
		}
		if len(matches) == 0 {
			return fallback, nil
		}
		return "", nil
	}
	if len(matches) > 1 {
		selected, err := selectDefaultRemoteEntry(kinds[0], matches, names)
		if err != nil {
			return "", err
		}
		if v := readManifestEntryAttr(selected, attrKey); v != "" {
			return v, nil
		}
		return fallback, nil
	}
	if len(matches) == 1 {
		if v := readManifestEntryAttr(matches[0], attrKey); v != "" {
			return v, nil
		}
	}
	return fallback, nil
}

func selectDefaultRemoteEntry(kindLabel string, matches []map[string]any, names []string) (map[string]any, error) {
	var defaults []map[string]any
	var defaultNames []string
	for i, entry := range matches {
		if strings.EqualFold(strings.TrimSpace(readManifestEntryAttr(entry, "default")), "true") {
			defaults = append(defaults, entry)
			defaultNames = append(defaultNames, names[i])
		}
	}
	if len(defaults) == 1 {
		return defaults[0], nil
	}
	if len(defaults) > 1 {
		return nil, fmt.Errorf("%w: multiple default %s entries in manifest (%s)", ErrMultipleDefaultClusters, kindLabel, strings.Join(defaultNames, ", "))
	}
	return nil, fmt.Errorf("%w: multiple %s entries in manifest (%s); pass explicit name", ErrAmbiguousResource, kindLabel, strings.Join(names, ", "))
}

func extractManifestResourcesMap(root any) map[string]any {
	top, ok := root.(map[string]any)
	if !ok {
		return nil
	}
	resources, _ := top["resources"].(map[string]any)
	return resources
}

func filterManifestEntriesByKinds(resources map[string]any, kinds []string) ([]map[string]any, []string) {
	type namedEntry struct {
		name  string
		entry map[string]any
	}
	var items []namedEntry
	for resName, raw := range resources {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if entryKind, _ := entry["kind"].(string); slices.Contains(kinds, entryKind) {
			items = append(items, namedEntry{name: resName, entry: entry})
		}
	}
	slices.SortFunc(items, func(a, b namedEntry) int { return strings.Compare(a.name, b.name) })
	matches := make([]map[string]any, len(items))
	names := make([]string, len(items))
	for i, it := range items {
		matches[i] = it.entry
		names[i] = it.name
	}
	return matches, names
}

func readManifestEntryAttr(entry map[string]any, attrKey string) string {
	if entry == nil {
		return ""
	}
	attrs, ok := entry["attributes"].(map[string]any)
	if !ok {
		return ""
	}
	s, _ := attrs[attrKey].(string)
	return s
}

func toOutputMap(in map[string]pulumi.StringOutput) pulumi.Map {
	m := pulumi.Map{}
	for k, v := range in {
		m[k] = v
	}
	return m
}

func (r *RemoteResource) remoteManifestLink() LinkDescriptor {
	return LinkDescriptor{
		Name: r.name,
		Kind: r.kind,
		GrantAccess: func(grantCtx LinkGrantContext) error {
			if r.kind == "" {
				return nil
			}
			remoteGrantMu.RLock()
			fn := remoteGrantHandlers[r.kind]
			remoteGrantMu.RUnlock()
			if fn == nil {
				return nil
			}
			return fn(grantCtx, r)
		},
	}
}

func lookupManifestMapField(sr *pulumi.StackReference, resName, section, key string) pulumi.StringOutput {
	return sr.GetOutput(pulumi.String(ManifestOutputKey)).ApplyT(func(v any) string {
		resMap := extractManifestResource(v, resName)
		sec, ok := resMap[section].(map[string]any)
		if !ok {
			return ""
		}
		if s, ok := sec[key].(string); ok {
			return s
		}
		return ""
	}).(pulumi.StringOutput)
}

func extractManifestResource(root any, resName string) map[string]any {
	resources := extractManifestResourcesMap(root)
	if resources == nil {
		return nil
	}
	entry, _ := resources[resName].(map[string]any)
	return entry
}
