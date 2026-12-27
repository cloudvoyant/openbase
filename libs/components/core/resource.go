package core

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// Visibility defines the 3-tier network and edge-auth exposure contract across OpenBase compute services.
type Visibility string

const (
	// VisibilityPublic exposes the service to the public internet (with optional or default preview edge protection).
	VisibilityPublic Visibility = "public"
	// VisibilityInternal exposes the service only behind platform edge auth (GCP IAM or Envoy Gateway SecurityPolicy).
	VisibilityInternal Visibility = "internal"
	// VisibilityPrivate restricts the service to internal network or cluster-local traffic only.
	VisibilityPrivate Visibility = "private"
)

// ErrInvalidVisibility reports an unsupported service visibility mode.
var ErrInvalidVisibility = errors.New("core: invalid visibility (expected public, internal, or private)")

// ParseVisibility validates a Visibility value, defaulting an empty value to VisibilityPublic.
func ParseVisibility(raw Visibility) (Visibility, error) {
	if raw == "" {
		return VisibilityPublic, nil
	}
	switch raw {
	case VisibilityPublic, VisibilityInternal, VisibilityPrivate:
		return raw, nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidVisibility, raw)
	}
}

// ServiceResource is satisfied by every OpenBase compute service (gcp.CloudRunService, vercel.WebApp, k8s.Service, synthetic.Service).
type ServiceResource interface {
	StatelessResource
	ServiceURL() pulumi.StringOutput
	ServiceVisibility() Visibility
}

// SeedLimits caps eager object-store copying when branching non-CoW storage (GCS, Vercel Blob).
type SeedLimits struct {
	// MaxObjects caps the number of objects copied before failing fast (defaults to 500 when <= 0).
	MaxObjects int
	// MaxBytes caps total bytes copied before failing fast (defaults to 100 MiB when <= 0).
	MaxBytes int64
}

// BranchConfig is the unified cross-environment data lineage contract for every StatefulResource.
type BranchConfig struct {
	// From is a direct override for the parent environment (validated against the active environment).
	From string
	// StageFrom declares the parent environment when stack == "stage" (defaults to "prod" on DBs and "" on object stores).
	StageFrom string
	// PreviewFrom declares the parent environment when stack == "preview-*" (defaults to "dev").
	PreviewFrom string
	// Disabled explicitly disables default tier branching and creates an empty standalone store or branch.
	Disabled bool
	// StackRef overrides the Pulumi StackReference name used to read the parent environment's resource output.
	StackRef string
	// Source overrides the raw upstream native identifier (Neon parent branch ID, source GCS bucket, or source Blob token).
	Source pulumi.StringInput
	// Seed optionally bounds eager object copying for non-CoW storage resources (ignored on environments that do not branch).
	Seed *SeedLimits
}

// BranchDefaults configures provider-specific default tier branching when BranchConfig does not override it.
type BranchDefaults struct {
	// StageFromProd branches stage from prod by default (true for CoW databases, false for object stores).
	StageFromProd bool
	// PreviewFromDev branches preview-* from dev by default (true for managed DBs and object stores, false for custom resources).
	PreviewFromDev bool
}

// LegacyBranchInputs carries deprecated flat branching and SeedConfig fields for backward compatibility.
type LegacyBranchInputs struct {
	// BranchFrom is the deprecated flat parent environment override.
	BranchFrom string
	// StackRef is the deprecated flat BranchStackRef override.
	StackRef string
	// Source is the deprecated flat ParentBranchID or Seed.Source override.
	Source pulumi.StringInput
	// Seed is the deprecated flat SeedConfig override.
	Seed *SeedConfig //nolint:staticcheck // Deprecated compatibility shim for existing stacks.
}

// ResolvedBranch holds normalized branching lineage, stack reference, source override, and seed limits.
type ResolvedBranch struct {
	// From is the resolved parent environment name, or "" when branching is disabled or inapplicable.
	From string
	// Disabled reports whether branching was explicitly disabled via BranchConfig.Disabled.
	Disabled bool
	// StackRef is the resolved Pulumi StackReference name ("<org>/<project>/<from>"), or "".
	StackRef string
	// Source is an optional raw upstream native identifier override.
	Source pulumi.StringInput
	// SeedDisabled reports whether eager seeding is disabled (via BranchConfig.Disabled or legacy SeedConfig.Disabled).
	SeedDisabled bool
	// MaxObjects caps eager object-copy count (0 means provider default).
	MaxObjects int
	// MaxBytes caps eager object-copy byte volume (0 means provider default).
	MaxBytes int64
}

// ResolveBranchConfig normalizes unified BranchConfig and deprecated flat inputs against tier defaults.
func ResolveBranchConfig(
	ctx *pulumi.Context,
	env Environment,
	project string,
	cfg *BranchConfig,
	legacy LegacyBranchInputs,
	defaults BranchDefaults,
) ResolvedBranch {
	if cfg != nil && cfg.Disabled {
		return ResolvedBranch{Disabled: true, SeedDisabled: true}
	}
	from := resolveBranchParentEnv(env, cfg, legacy.BranchFrom, defaults)
	explicitRef := legacy.StackRef
	if cfg != nil && cfg.StackRef != "" {
		explicitRef = cfg.StackRef
	}
	maxObj, maxBytes, seedDisabled := resolveBranchSeedSettings(cfg, legacy.Seed)
	return ResolvedBranch{
		From:         from,
		StackRef:     DefaultBranchStackRef(ctx, project, from, explicitRef),
		Source:       resolveBranchSourceInput(cfg, legacy),
		SeedDisabled: seedDisabled,
		MaxObjects:   maxObj,
		MaxBytes:     maxBytes,
	}
}

// ResourceMeta captures validated lifecycle metadata for any OpenBase component.
type ResourceMeta struct {
	Name          string
	CanonicalName string
	Project       string
	Repo          string
	Kind          string
	Environment   Environment
	Stateful      bool
	Ephemeral     bool
	Protected     bool
	Backup        bool
	BranchFrom    Environment
	Tags          map[string]string
}

// Resource is satisfied by every non-platform OpenBase resource handle (shared project assets and environment products).
type Resource interface {
	pulumi.Resource
	OpenBaseMeta() ResourceMeta
	Link() LinkDescriptor
}

// StatelessResource marks replaceable compute, routing, or project configuration handles.
type StatelessResource interface {
	Resource
}

// StatefulResource marks resource handles that hold persistent data and support BranchFrom.
type StatefulResource interface {
	Resource
	BranchSource() string
}

// StatelessSpec holds shared lifecycle inputs for registering a StatelessResource.
type StatelessSpec struct {
	Name        string
	Project     string
	Repo        string
	Environment string
	Kind        string
	Links       []Resource
}

// StatefulSpec holds shared lifecycle, protection, and BranchFrom inputs for registering a StatefulResource.
type StatefulSpec struct {
	Name        string
	Project     string
	Repo        string
	Environment string
	Kind        string
	BranchFrom  string
	Backup      *bool
	Links       []Resource
}

// StatelessMeta stores metadata and Links on structs that directly embed pulumi.ResourceState.
type StatelessMeta struct {
	meta ResourceMeta
	link LinkDescriptor
}

// OpenBaseMeta returns the validated metadata for the stateless component.
func (b *StatelessMeta) OpenBaseMeta() ResourceMeta { return b.meta }

// Link returns the LinkDescriptor exported by the stateless component.
func (b *StatelessMeta) Link() LinkDescriptor { return b.link }

// SetLink sets the LinkDescriptor exported by the stateless component without stack exports.
func (b *StatelessMeta) SetLink(desc LinkDescriptor) { b.link = desc }

// PublishLink sets the LinkDescriptor and records stack exports and openbaseManifest entries on ctx.
func (b *StatelessMeta) PublishLink(ctx *pulumi.Context, desc LinkDescriptor) {
	b.link = desc
	RecordStackExports(ctx, desc)
}

// StatefulMeta stores metadata, BranchSource, and Links on structs that directly embed pulumi.ResourceState.
type StatefulMeta struct {
	meta ResourceMeta
	link LinkDescriptor
}

// OpenBaseMeta returns the validated metadata for the stateful component.
func (b *StatefulMeta) OpenBaseMeta() ResourceMeta { return b.meta }

// Link returns the LinkDescriptor exported by the stateful component.
func (b *StatefulMeta) Link() LinkDescriptor { return b.link }

// SetLink sets the LinkDescriptor exported by the stateful component without stack exports.
func (b *StatefulMeta) SetLink(desc LinkDescriptor) { b.link = desc }

// PublishLink sets the LinkDescriptor and records stack exports and openbaseManifest entries on ctx.
func (b *StatefulMeta) PublishLink(ctx *pulumi.Context, desc LinkDescriptor) {
	b.link = desc
	RecordStackExports(ctx, desc)
}

// BranchSource returns the persistent source environment when branching, or "".
func (b *StatefulMeta) BranchSource() string { return b.meta.BranchFrom.String() }

// ResolveProject returns explicit when non-empty, otherwise ctx.Project() with any "-shared" suffix trimmed.
func ResolveProject(ctx *pulumi.Context, explicit string) string {
	if explicit != "" {
		return explicit
	}
	if ctx == nil {
		return ""
	}
	return strings.TrimSuffix(ctx.Project(), "-shared")
}

// RequireSharedStack validates that the active stack resolves to core.EnvShared for <provider>.NewProject constructors.
func RequireSharedStack(ctx *pulumi.Context) error {
	env, err := ResolveEnvironment(ctx, "")
	if err != nil {
		return err
	}
	if env != EnvShared {
		return fmt.Errorf("%w: Project resources require the shared stack, got %q", ErrInvalidEnvironment, env)
	}
	return nil
}

// BuildStatelessMeta validates StatelessSpec and produces deterministic metadata.
func BuildStatelessMeta(ctx *pulumi.Context, spec StatelessSpec, defaultKind string) (ResourceMeta, error) {
	env, err := ResolveEnvironment(ctx, spec.Environment)
	if err != nil {
		return ResourceMeta{}, err
	}
	project := ResolveProject(ctx, spec.Project)
	canonical, err := CanonicalName(project, env, spec.Name)
	if err != nil {
		return ResourceMeta{}, err
	}
	kind := spec.Kind
	if kind == "" {
		kind = defaultKind
	}
	meta := ResourceMeta{
		Name:          spec.Name,
		CanonicalName: canonical,
		Project:       project,
		Repo:          spec.Repo,
		Kind:          kind,
		Environment:   env,
		Stateful:      false,
		Ephemeral:     env.IsEphemeral(),
		Protected:     false,
	}
	meta.Tags = StandardTags(meta)
	return meta, nil
}

// BuildStatefulMeta validates StatefulSpec (including BranchFrom) and produces deterministic metadata.
func BuildStatefulMeta(ctx *pulumi.Context, spec StatefulSpec, defaultKind string) (ResourceMeta, error) {
	env, err := ResolveEnvironment(ctx, spec.Environment)
	if err != nil {
		return ResourceMeta{}, err
	}
	branchSrc, err := ValidateBranchSource(env, spec.BranchFrom)
	if err != nil {
		return ResourceMeta{}, err
	}
	project := ResolveProject(ctx, spec.Project)
	canonical, err := CanonicalName(project, env, spec.Name)
	if err != nil {
		return ResourceMeta{}, err
	}
	kind := spec.Kind
	if kind == "" {
		kind = defaultKind
	}
	protected := env.IsProtected()
	backup := protected
	if spec.Backup != nil {
		backup = *spec.Backup
	}
	meta := ResourceMeta{
		Name:          spec.Name,
		CanonicalName: canonical,
		Project:       project,
		Repo:          spec.Repo,
		Kind:          kind,
		Environment:   env,
		Stateful:      true,
		Ephemeral:     env.IsEphemeral(),
		Protected:     protected,
		Backup:        backup,
		BranchFrom:    branchSrc,
	}
	meta.Tags = StandardTags(meta)
	return meta, nil
}

// InitStateless validates spec and registers a provider StatelessResource component.
func InitStateless(
	ctx *pulumi.Context,
	typeToken, defaultKind string,
	self pulumi.ComponentResource,
	holder *StatelessMeta,
	spec StatelessSpec,
	opts ...pulumi.ResourceOption,
) (ResourceMeta, error) {
	meta, err := BuildStatelessMeta(ctx, spec, defaultKind)
	if err != nil {
		return ResourceMeta{}, err
	}
	holder.meta = meta
	if err := ctx.RegisterComponentResource(typeToken, spec.Name, self, opts...); err != nil {
		return ResourceMeta{}, err
	}
	return meta, nil
}

// InitStateful validates spec and registers a provider StatefulResource component.
func InitStateful(
	ctx *pulumi.Context,
	typeToken, defaultKind string,
	self pulumi.ComponentResource,
	holder *StatefulMeta,
	spec StatefulSpec,
	opts ...pulumi.ResourceOption,
) (ResourceMeta, error) {
	meta, err := BuildStatefulMeta(ctx, spec, defaultKind)
	if err != nil {
		return ResourceMeta{}, err
	}
	holder.meta = meta
	if err := ctx.RegisterComponentResource(typeToken, spec.Name, self, opts...); err != nil {
		return ResourceMeta{}, err
	}
	return meta, nil
}

// ChildOptions returns pulumi.Parent(parent) plus Protect when meta.Protected is true.
func ChildOptions(parent pulumi.Resource, meta ResourceMeta, extra ...pulumi.ResourceOption) []pulumi.ResourceOption {
	opts := []pulumi.ResourceOption{pulumi.Parent(parent)}
	if meta.Stateful && meta.Protected {
		opts = append(opts, pulumi.Protect(true))
	}
	return append(opts, extra...)
}

// SeedConfig groups optional eager-seeding settings for stateful storage components with BranchFrom set.
//
// Deprecated: Use BranchConfig and SeedLimits instead.
type SeedConfig struct {
	// Disabled skips eager seeding from the BranchFrom parent resource on creation.
	Disabled bool
	// Source optionally overrides the parent bucket name (GCS) or parent store read-write token (Vercel Blob).
	Source pulumi.StringInput
	// MaxObjects caps the number of objects copied before failing fast (defaults to 500 when <= 0).
	MaxObjects int
	// MaxBytes caps total bytes copied before failing fast (defaults to 100 MiB when <= 0).
	MaxBytes int64
}

// HasLiveMonitor reports whether the process is connected to a live Pulumi engine monitor (PULUMI_MONITOR is unset under pulumi.WithMocks, where RegisterResourceHook panics with "not implemented" in pulumi/sdk/v3).
func HasLiveMonitor() bool {
	return strings.TrimSpace(os.Getenv("PULUMI_MONITOR")) != ""
}

// CustomStatelessArgs configures an escape-hatch StatelessResource component wrapping custom Pulumi resources.
type CustomStatelessArgs struct {
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	Links       []Resource
	Attributes  map[string]pulumi.StringInput
	GrantAccess func(LinkGrantContext) error
	Bindings    func(LinkGrantContext) (LinkBindings, error)
}

// CustomStateless is the provisioned handle returned by NewCustomStateless.
type CustomStateless struct {
	pulumi.ResourceState
	StatelessMeta
}

// NewCustomStateless registers an escape-hatch StatelessResource with canonical tags and access Links.
func NewCustomStateless(ctx *pulumi.Context, name string, args *CustomStatelessArgs, opts ...pulumi.ResourceOption) (*CustomStateless, error) {
	if args == nil {
		args = &CustomStatelessArgs{}
	}
	res := &CustomStateless{}
	meta, err := InitStateless(ctx, "openbase:core:StatelessResource", "custom-stateless", res, &res.StatelessMeta, StatelessSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
		Kind:        args.Kind,
		Links:       args.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	desc, err := buildEscapeHatchLink(ctx, meta, args.Links, args.Attributes, args.GrantAccess, args.Bindings)
	if err != nil {
		return nil, err
	}
	res.PublishLink(ctx, desc)
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{"canonicalName": pulumi.String(meta.CanonicalName)})
}

// CustomStatefulArgs configures an escape-hatch StatefulResource component wrapping custom Pulumi resources.
type CustomStatefulArgs struct {
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	// Branch configures unified cross-environment data lineage (From, StageFrom, PreviewFrom, Disabled, StackRef, Source, Seed).
	Branch *BranchConfig
	// BranchFrom is the deprecated flat parent environment override.
	//
	// Deprecated: Use Branch (&core.BranchConfig{From: ...}) instead.
	BranchFrom  string
	Backup      *bool
	Links       []Resource
	Attributes  map[string]pulumi.StringInput
	GrantAccess func(LinkGrantContext) error
	Bindings    func(LinkGrantContext) (LinkBindings, error)
}

// CustomStateful is the provisioned handle returned by NewCustomStateful.
type CustomStateful struct {
	pulumi.ResourceState
	StatefulMeta
}

// NewCustomStateful registers an escape-hatch StatefulResource with BranchConfig, tags, and access Links.
func NewCustomStateful(ctx *pulumi.Context, name string, args *CustomStatefulArgs, opts ...pulumi.ResourceOption) (*CustomStateful, error) {
	if args == nil {
		args = &CustomStatefulArgs{}
	}
	branchFrom := args.BranchFrom
	if env, err := ResolveEnvironment(ctx, args.Environment); err == nil {
		resolved := ResolveBranchConfig(ctx, env, ResolveProject(ctx, args.ProjectName), args.Branch, LegacyBranchInputs{
			BranchFrom: args.BranchFrom,
		}, BranchDefaults{})
		branchFrom = resolved.From
	}
	res := &CustomStateful{}
	meta, err := InitStateful(ctx, "openbase:core:StatefulResource", "custom-stateful", res, &res.StatefulMeta, StatefulSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
		Kind:        args.Kind,
		BranchFrom:  branchFrom,
		Backup:      args.Backup,
		Links:       args.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	desc, err := buildEscapeHatchLink(ctx, meta, args.Links, args.Attributes, args.GrantAccess, args.Bindings)
	if err != nil {
		return nil, err
	}
	res.PublishLink(ctx, desc)
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName": pulumi.String(meta.CanonicalName),
		"branchFrom":    pulumi.String(meta.BranchFrom.String()),
	})
}

// Private helpers ------------------------------------------------------------

func resolveBranchParentEnv(env Environment, cfg *BranchConfig, legacyFrom string, defaults BranchDefaults) string {
	if from := explicitBranchFrom(cfg, legacyFrom); from != "" {
		return from
	}
	if env == EnvStage {
		return tierBranchFrom(cfg, true, defaults.StageFromProd)
	}
	if env.IsPreview() {
		return tierBranchFrom(cfg, false, defaults.PreviewFromDev)
	}
	return ""
}

func explicitBranchFrom(cfg *BranchConfig, legacyFrom string) string {
	if cfg != nil && cfg.From != "" {
		return cfg.From
	}
	return legacyFrom
}

func tierBranchFrom(cfg *BranchConfig, isStage, fallbackEnabled bool) string {
	if isStage {
		if cfg != nil && cfg.StageFrom != "" {
			return cfg.StageFrom
		}
		if fallbackEnabled {
			return string(EnvProd)
		}
		return ""
	}
	if cfg != nil && cfg.PreviewFrom != "" {
		return cfg.PreviewFrom
	}
	if fallbackEnabled {
		return string(EnvDev)
	}
	return ""
}

func resolveBranchSeedSettings(cfg *BranchConfig, legacySeed *SeedConfig) (int, int64, bool) { //nolint:staticcheck // Deprecated compatibility shim.
	if cfg != nil && cfg.Seed != nil {
		return cfg.Seed.MaxObjects, cfg.Seed.MaxBytes, false
	}
	if legacySeed != nil {
		return legacySeed.MaxObjects, legacySeed.MaxBytes, legacySeed.Disabled
	}
	return 0, 0, false
}

func resolveBranchSourceInput(cfg *BranchConfig, legacy LegacyBranchInputs) pulumi.StringInput {
	if cfg != nil && cfg.Source != nil {
		return cfg.Source
	}
	if legacy.Source != nil {
		return legacy.Source
	}
	if legacy.Seed != nil {
		return legacy.Seed.Source
	}
	return nil
}

func buildEscapeHatchLink(
	ctx *pulumi.Context,
	meta ResourceMeta,
	links []Resource,
	attrs map[string]pulumi.StringInput,
	grantAccess func(LinkGrantContext) error,
	bindings func(LinkGrantContext) (LinkBindings, error),
) (LinkDescriptor, error) {
	_, err := ResolveLinks(LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: meta.CanonicalName,
		ConsumerMeta: meta,
		Environment:  meta.Environment,
	}, links)
	if err != nil {
		return LinkDescriptor{}, err
	}
	attrMap := map[string]pulumi.StringOutput{}
	for k, v := range attrs {
		attrMap[k] = v.ToStringOutput()
	}
	return LinkDescriptor{
		Name:        meta.Name,
		Kind:        meta.Kind,
		Attributes:  attrMap,
		GrantAccess: grantAccess,
		Bindings:    bindings,
	}, nil
}
