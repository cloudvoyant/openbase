package vercel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	vercelprov "github.com/pulumiverse/pulumi-vercel/sdk/v5/go/vercel"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.ServiceResource = (*WebApp)(nil)
	_ core.Resource        = (*WebAppRef)(nil)
)

// ErrProjectSourceRequired reports a missing Vercel project reference on WebAppArgs.
var ErrProjectSourceRequired = errors.New("vercel: project or vercelProjectId is required")

// CDNConfig configures Vercel Edge Network caching and /_vercel/image optimization for a WebApp deployment.
type CDNConfig struct {
	// EnableImageOptimization merges Vercel images configuration (sizes, formats, remotePatterns) into the deployed vercel.json.
	EnableImageOptimization bool
	// ImageSizes overrides allowed /_vercel/image widths (defaults to [640, 828, 1200, 1920, 3840]).
	ImageSizes []int
	// ImageFormats overrides output image MIME types (defaults to ["image/avif", "image/webp"]).
	ImageFormats []string
	// MinimumCacheTTL sets the minimum edge cache TTL in seconds for optimized images (defaults to 3600).
	MinimumCacheTTL int
	// RemoteImageHosts lists additional remote hostnames allowed by /_vercel/image (linked BlobStore hostnames are added automatically).
	RemoteImageHosts []string
	// CacheControl optionally adds a CDN-Cache-Control header rule to vercel.json for static/media assets on the Vercel Edge Network.
	CacheControl string
	// CacheSource optionally overrides the vercel.json header source pattern (defaults to static/media asset extensions so dynamic API/HTML routes are never cached).
	CacheSource string
}

// WebAppArgs configures a per-environment Vercel WebApp deployment, aliases, env vars, and OIDC identity brokering.
type WebAppArgs struct {
	ProjectName              string
	Repo                     string
	Environment              string
	Kind                     string
	Links                    []core.Resource
	Brokers                  []core.IdentityBroker
	Env                      map[string]pulumi.StringInput
	Secrets                  map[string]pulumi.StringInput
	Project                  ProjectInput
	VercelProjectID          pulumi.StringInput
	VercelProjectName        string
	TeamID                   string
	TeamSlug                 string
	BaseDomain               string
	EnableDevEnvironment     bool
	SkipStageEnvironment     bool
	DevCustomEnvironmentID   pulumi.StringInput
	StageCustomEnvironmentID pulumi.StringInput
	SourceDir                string
	PathPrefix               string
	Framework                string
	RootDirectory            string
	DevDomain                string
	ProdDomain               string
	StageDomain              string
	PreviewAlias             string
	ExtraDomains             []string
	// APIToken optionally supplies the Vercel API token for direct REST calls (such as HTTP-01 cert issuance); falls back to Pulumi vercel:apiToken config.
	APIToken pulumi.StringInput
	// CDN optionally configures Vercel Edge Network caching and /_vercel/image optimization via staged vercel.json merging.
	CDN *CDNConfig
	// Visibility declares the 3-tier exposure contract (defaults to core.VisibilityPublic).
	Visibility core.Visibility
	Revision   string
}

// WebApp is the provisioned Vercel WebApp handle with scoped env vars, Deployment, and Aliases.
type WebApp struct {
	pulumi.ResourceState
	core.StatelessMeta

	EnvVariables  []*vercelprov.ProjectEnvironmentVariable
	Deployment    *vercelprov.Deployment
	Alias         *vercelprov.Alias
	Aliases       []*vercelprov.Alias
	CustomDomains []*vercelprov.ProjectDomain
	URL           pulumi.StringOutput
	URLs          pulumi.StringArrayOutput
	AliasHost     pulumi.StringOutput
	DeploymentID  pulumi.StringOutput
	visibility    core.Visibility
}

// ServiceURL returns the primary HTTPS URL of the Vercel WebApp.
func (w *WebApp) ServiceURL() pulumi.StringOutput { return w.URL }

// ServiceVisibility returns the normalized 3-tier Visibility mode of the Vercel WebApp.
func (w *WebApp) ServiceVisibility() core.Visibility { return w.visibility }

// WebAppRef provides typed, linkable cross-stack access to a vercel.WebApp exported in another stack's openbaseManifest.
type WebAppRef struct {
	pulumi.ResourceState

	Name         string
	URL          pulumi.StringOutput
	AliasHost    pulumi.StringOutput
	DeploymentID pulumi.StringOutput
}

// LookupWebApp resolves a linkable vercel.WebApp by alias name from an openbase.LookupEnv ScopeRef.
func LookupWebApp(scope *core.ScopeRef, name string) *WebAppRef {
	if scope == nil {
		return nil
	}
	alias := []string{name}
	return &WebAppRef{
		Name:         name,
		URL:          scope.ManifestAttr("vercel-webapp", alias, "url"),
		AliasHost:    scope.ManifestAttr("vercel-webapp", alias, "aliasHost"),
		DeploymentID: scope.ManifestAttr("vercel-webapp", alias, "deploymentId"),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up WebApp handle.
func (r *WebAppRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "vercel-webapp"}
}

// Link returns the <NAME>_URL binding descriptor for the looked-up WebApp.
func (r *WebAppRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "vercel-webapp",
		Attributes: map[string]pulumi.StringOutput{
			"url":          r.URL,
			"aliasHost":    r.AliasHost,
			"deploymentId": r.DeploymentID,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.PeerServiceBindings(r.Name, r.URL), nil
		},
	}
}

// NewWebApp provisions a Vercel WebApp component satisfying core.ServiceResource.
func NewWebApp(ctx *pulumi.Context, name string, args *WebAppArgs, opts ...pulumi.ResourceOption) (*WebApp, error) {
	spec, err := normalizeWebAppArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	res := &WebApp{visibility: spec.Visibility}
	meta, err := core.InitStateless(ctx, "openbase:vercel:WebApp", "vercel-webapp", res, &res.StatelessMeta, core.StatelessSpec{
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
	if err := provisionWebApp(ctx, name, meta, spec, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"url":          res.URL,
			"aliasHost":    res.AliasHost,
			"deploymentId": res.DeploymentID,
			"visibility":   pulumi.String(string(res.visibility)).ToStringOutput(),
		},
		StackExports: map[string]pulumi.Input{
			"url":          res.URL,
			"urls":         res.URLs,
			"aliasHost":    res.AliasHost,
			"deploymentId": res.DeploymentID,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.PeerServiceBindings(meta.Name, res.URL), nil
		},
	})
	return res, registerWebAppOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

func normalizeWebAppArgs(ctx *pulumi.Context, args *WebAppArgs) (WebAppArgs, error) {
	if args == nil {
		args = &WebAppArgs{}
	}
	vis, err := core.ParseVisibility(args.Visibility)
	if err != nil {
		return WebAppArgs{}, err
	}
	spec := *args
	if spec.Project == nil && spec.VercelProjectID == nil {
		shared, err := core.DefaultShared(ctx)
		if err != nil {
			return WebAppArgs{}, err
		}
		spec.Project = LookupProject(shared, "")
	}
	spec.Visibility = vis
	if spec.SourceDir != "" && spec.SourceDir != "." && spec.PathPrefix == "" {
		spec.PathPrefix = spec.SourceDir
	}
	return spec, nil
}

type webAppRefs struct {
	projectID   pulumi.StringOutput
	projectName pulumi.StringOutput
	teamID      pulumi.StringOutput
	teamSlug    pulumi.StringOutput
	baseDomain  pulumi.StringOutput
	devEnvID    pulumi.StringOutput
	stageEnvID  pulumi.StringOutput
}

func provisionWebApp(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec WebAppArgs,
	res *WebApp,
) error {
	refs := resolveWebAppRefs(meta, spec)
	resolved, err := resolveWebAppLinks(ctx, meta, spec, refs)
	if err != nil {
		return err
	}
	if err := createScopedProjectEnvVars(ctx, name, meta, spec, refs, resolved, res); err != nil {
		return err
	}
	aliasHost := computeAliasHost(meta, spec, refs)
	res.AliasHost = aliasHost
	res.URL = pulumi.Sprintf("https://%s", aliasHost)
	res.URLs = computeAllWebAppURLs(aliasHost, spec.ExtraDomains)
	return createOptionalDeploymentAndAliases(ctx, name, meta, spec, refs, resolved, aliasHost, res)
}

func resolveWebAppRefs(meta core.ResourceMeta, spec WebAppArgs) webAppRefs {
	refs := initExplicitWebRefs(meta, spec)
	applyProjectInputWebRefs(&refs, spec)
	return refs
}

func initExplicitWebRefs(meta core.ResourceMeta, spec WebAppArgs) webAppRefs {
	var refs webAppRefs
	if spec.VercelProjectID != nil {
		refs.projectID = spec.VercelProjectID.ToStringOutput()
	}
	vName := defaultVercelStr(spec.VercelProjectName, "openbase-"+meta.Project)
	refs.projectName = pulumi.String(vName).ToStringOutput()
	refs.teamID = pulumi.String(spec.TeamID).ToStringOutput()
	refs.teamSlug = pulumi.String(spec.TeamSlug).ToStringOutput()
	refs.baseDomain = pulumi.String(core.NormalizeDomain(spec.BaseDomain)).ToStringOutput()
	if spec.DevCustomEnvironmentID != nil {
		refs.devEnvID = spec.DevCustomEnvironmentID.ToStringOutput()
	}
	if spec.StageCustomEnvironmentID != nil {
		refs.stageEnvID = spec.StageCustomEnvironmentID.ToStringOutput()
	}
	return refs
}

func applyProjectInputWebRefs(refs *webAppRefs, spec WebAppArgs) {
	if spec.Project == nil {
		return
	}
	pv := spec.Project.vercelProjectValues()
	if !isOutSet(refs.projectID) && isOutSet(pv.projectID) {
		refs.projectID = requireVercelProjectID(pv.projectID)
	}
	if !isOutSet(refs.devEnvID) && isOutSet(pv.devCustomEnvironmentID) {
		refs.devEnvID = pv.devCustomEnvironmentID
	}
	if !isOutSet(refs.stageEnvID) && isOutSet(pv.stageCustomEnvironmentID) {
		refs.stageEnvID = pv.stageCustomEnvironmentID
	}
	applyProjectInputNamingRefs(refs, pv, spec)
}

func requireVercelProjectID(out pulumi.StringOutput) pulumi.StringOutput {
	return out.ApplyT(func(v string) (string, error) {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return "", ErrProjectSourceRequired
		}
		return trimmed, nil
	}).(pulumi.StringOutput)
}

func applyProjectInputNamingRefs(refs *webAppRefs, pv vercelProjectData, spec WebAppArgs) {
	if spec.VercelProjectName == "" && isOutSet(pv.vercelProjectName) {
		refs.projectName = pv.vercelProjectName
	}
	if spec.TeamID == "" && isOutSet(pv.teamID) {
		refs.teamID = pv.teamID
	}
	if spec.TeamSlug == "" && isOutSet(pv.teamSlug) {
		refs.teamSlug = pv.teamSlug
	}
	if spec.BaseDomain == "" && isOutSet(pv.baseDomain) {
		refs.baseDomain = pv.baseDomain
	}
}

type webAppEnvVars struct {
	plain   map[string]pulumi.StringOutput
	secrets map[string]pulumi.StringOutput
}

func resolveWebAppLinks(
	ctx *pulumi.Context,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
) (webAppEnvVars, error) {
	brokers := spec.Brokers
	if len(brokers) == 0 && hasGrantAccessLinks(spec.Links) {
		if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
			brokers = core.AutoPlatformBrokers(ctx, plat, "vercel")
		}
	}
	resolved, err := core.ResolveLinks(core.LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: meta.CanonicalName,
		ConsumerMeta: meta,
		Environment:  meta.Environment,
		Subject: core.Subject{
			Provider: "vercel",
			NativeID: refs.projectID,
			Claims: map[string]pulumi.StringOutput{
				"project_id": refs.projectID,
				"owner":      refs.teamSlug,
			},
		},
		Brokers: brokers,
	}, spec.Links)
	if err != nil {
		return webAppEnvVars{}, err
	}
	plain, secrets := core.MergeLinkBindings(resolved.Bindings, spec.Env, spec.Secrets)
	if _, exists := plain["OB_ENVIRONMENT"]; !exists {
		plain["OB_ENVIRONMENT"] = pulumi.String(meta.Environment.String()).ToStringOutput()
	}
	if spec.Revision != "" {
		if _, exists := plain["OB_REVISION"]; !exists {
			plain["OB_REVISION"] = pulumi.String(spec.Revision).ToStringOutput()
		}
	}
	return webAppEnvVars{plain: plain, secrets: secrets}, nil
}

func createScopedProjectEnvVars(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	resolved webAppEnvVars,
	res *WebApp,
) error {
	if shouldSkipProjectEnvVars(meta.Environment, spec, refs) {
		return nil
	}
	useDevCustom := usesDevCustomEnv(spec)
	skipKeys := blobManagedProjectEnvKeys(meta.Environment, useDevCustom, spec.Links)
	if err := registerProjectEnvMap(ctx, name, resolved.plain, false, skipKeys, meta, spec, refs, res); err != nil {
		return err
	}
	return registerProjectEnvMap(ctx, name, resolved.secrets, true, skipKeys, meta, spec, refs, res)
}

func shouldSkipProjectEnvVars(env core.Environment, spec WebAppArgs, refs webAppRefs) bool {
	if env.IsPreview() {
		return true
	}
	if env == core.EnvStage {
		return spec.SkipStageEnvironment || !isOutSet(refs.stageEnvID)
	}
	return false
}

func usesDevCustomEnv(spec WebAppArgs) bool {
	return spec.EnableDevEnvironment || spec.DevCustomEnvironmentID != nil || (spec.Project != nil && spec.Project.vercelProjectValues().hasDevCustomEnv)
}

func registerProjectEnvMap(
	ctx *pulumi.Context,
	name string,
	vars map[string]pulumi.StringOutput,
	isSecret bool,
	skipKeys map[string]bool,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	res *WebApp,
) error {
	for _, k := range sortedMapKeys(vars) {
		if skipKeys[k] {
			continue
		}
		if err := createSingleProjectEnvVar(ctx, name, k, vars[k], isSecret, meta, spec, refs, res); err != nil {
			return err
		}
	}
	return nil
}

func blobManagedProjectEnvKeys(env core.Environment, useDevCustom bool, links []core.Resource) map[string]bool {
	for _, link := range links {
		if link != nil && link.Link().Kind == "vercel-blob" {
			skip := map[string]bool{"BLOB_READ_WRITE_TOKEN": true}
			if env == core.EnvStage || (env == core.EnvDev && useDevCustom) {
				skip["BLOB_BASE_URL"] = true
			}
			return skip
		}
	}
	return nil
}

func createSingleProjectEnvVar(
	ctx *pulumi.Context,
	name, key string,
	val pulumi.StringOutput,
	isSecret bool,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	res *WebApp,
) error {
	useDevCustom := usesDevCustomEnv(spec)
	sensitive := isSecret
	if meta.Environment == core.EnvDev && !useDevCustom {
		sensitive = false
	}
	evArgs := &vercelprov.ProjectEnvironmentVariableArgs{
		ProjectId: refs.projectID,
		TeamId:    optionalVercelStr(spec.TeamID),
		Key:       pulumi.String(key),
		Value:     val,
		Sensitive: pulumi.Bool(sensitive),
	}
	applyEnvTarget(evArgs, meta.Environment, useDevCustom, refs)
	slug := core.BoundedName(strings.ToLower(key), 28)
	ev, err := vercelprov.NewProjectEnvironmentVariable(ctx, fmt.Sprintf("%s-env-%s-%s", name, meta.Environment, slug), evArgs, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.EnvVariables = append(res.EnvVariables, ev)
	return nil
}

func applyEnvTarget(
	evArgs *vercelprov.ProjectEnvironmentVariableArgs,
	env core.Environment,
	useDevCustom bool,
	refs webAppRefs,
) {
	switch {
	case env == core.EnvDev && useDevCustom && isOutSet(refs.devEnvID):
		evArgs.CustomEnvironmentIds = pulumi.StringArray{refs.devEnvID}
	case env == core.EnvDev:
		evArgs.Targets = pulumi.ToStringArray([]string{"development"})
	case env == core.EnvStage:
		evArgs.CustomEnvironmentIds = pulumi.StringArray{refs.stageEnvID}
	default:
		evArgs.Targets = pulumi.ToStringArray([]string{"production"})
	}
}

func computeAliasHost(meta core.ResourceMeta, spec WebAppArgs, refs webAppRefs) pulumi.StringOutput {
	if explicit := explicitAliasOverride(meta.Environment, spec); explicit != "" {
		return pulumi.String(core.NormalizeDomain(explicit)).ToStringOutput()
	}
	return pulumi.All(refs.projectName, refs.teamSlug, refs.baseDomain).ApplyT(func(vs []any) string {
		vProj := defaultVercelStr(vs[0].(string), "openbase-"+meta.Project)
		team := defaultVercelStr(vs[1].(string), "local")
		base := core.NormalizeDomain(vs[2].(string))
		if base != "" {
			if dom, err := core.EnvironmentDomain(meta.Project, meta.Environment, meta.Name, base); err == nil && dom != "" {
				return dom
			}
		}
		return defaultAliasForEnv(meta.Environment, vProj, team)
	}).(pulumi.StringOutput)
}

func explicitAliasOverride(env core.Environment, spec WebAppArgs) string {
	switch {
	case env.IsPreview():
		return spec.PreviewAlias
	case env == core.EnvDev:
		return spec.DevDomain
	case env == core.EnvStage:
		return spec.StageDomain
	case env == core.EnvProd:
		return spec.ProdDomain
	default:
		return ""
	}
}

func defaultAliasForEnv(env core.Environment, proj, team string) string {
	switch {
	case env.IsPreview():
		return fmt.Sprintf("%s-%s-%s.vercel.app", proj, core.EnvDomainLabel(env), team)
	case env == core.EnvStage:
		return fmt.Sprintf("%s-stage-%s.vercel.app", proj, team)
	case env == core.EnvDev:
		return fmt.Sprintf("%s-dev-%s.vercel.app", proj, team)
	default:
		return fmt.Sprintf("%s-%s.vercel.app", proj, team)
	}
}

func computeAllWebAppURLs(primaryHost pulumi.StringOutput, extraDomains []string) pulumi.StringArrayOutput {
	extras := core.DedupeDomains(extraDomains)
	return primaryHost.ApplyT(func(primary string) []string {
		urls := []string{"https://" + primary}
		for _, d := range extras {
			if d != primary {
				urls = append(urls, "https://"+d)
			}
		}
		return urls
	}).(pulumi.StringArrayOutput)
}

func createOptionalDeploymentAndAliases(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	resolved webAppEnvVars,
	aliasHost pulumi.StringOutput,
	res *WebApp,
) error {
	if spec.SourceDir == "" {
		res.DeploymentID = pulumi.String("").ToStringOutput()
		return nil
	}
	deployDir, err := stageWebAppSourceDir(spec.SourceDir, spec.CDN, spec.Links)
	if err != nil {
		return err
	}
	if deployDir != spec.SourceDir {
		spec.PathPrefix = deployDir
		if core.HasLiveMonitor() {
			logVercelJSON(ctx, res, "INFO", "openbase.vercel.cdn", "vercel.cdn.staged", map[string]any{
				"image_optimization": spec.CDN.EnableImageOptimization,
				"include_blob_host":  hasLinkedBlobStore(spec.Links),
				"cache_source":       defaultVercelStr(spec.CDN.CacheSource, defaultCDNCacheSource),
			})
		}
	}
	dirInfo, err := vercelprov.GetProjectDirectory(ctx, &vercelprov.GetProjectDirectoryArgs{Path: deployDir})
	if err != nil {
		return err
	}
	depArgs := buildDeploymentArgs(meta, spec, refs, resolved, dirInfo.Files)
	dep, err := vercelprov.NewDeployment(ctx, name+"-deploy", depArgs, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.Deployment = dep
	res.DeploymentID = dep.ID().ToStringOutput()
	return bindWebAppAliases(ctx, name, meta, spec, refs, dep, aliasHost, res)
}

func bindWebAppAliases(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	dep *vercelprov.Deployment,
	aliasHost pulumi.StringOutput,
	res *WebApp,
) error {
	apiToken := resolveVercelAPIToken(ctx, spec.APIToken)
	ensuredHost := ensureAliasCertOutput(ctx, aliasHost, refs.teamID, apiToken, "")
	primary, err := vercelprov.NewAlias(ctx, name+"-alias", &vercelprov.AliasArgs{
		DeploymentId: dep.ID(),
		Alias:        ensuredHost,
		TeamId:       optionalVercelStr(spec.TeamID),
	}, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.Alias = primary
	res.Aliases = append(res.Aliases, primary)
	return attachExtraDeploymentAliases(ctx, name, meta, spec, refs, apiToken, dep, res)
}

func attachExtraDeploymentAliases(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	apiToken pulumi.StringOutput,
	dep *vercelprov.Deployment,
	res *WebApp,
) error {
	attachProjDom, customEnvID := extraProjectDomainTarget(meta.Environment, spec, refs)
	for idx, dom := range core.DedupeDomains(spec.ExtraDomains) {
		opts := []pulumi.ResourceOption{pulumi.Parent(res)}
		aliasInput := pulumi.String(dom).ToStringOutput()
		if attachProjDom && !strings.HasSuffix(dom, ".vercel.app") {
			pd, err := vercelprov.NewProjectDomain(ctx, fmt.Sprintf("%s-extra-domain-%d", name, idx), &vercelprov.ProjectDomainArgs{
				ProjectId:           refs.projectID,
				TeamId:              optionalVercelStr(spec.TeamID),
				Domain:              pulumi.String(dom),
				CustomEnvironmentId: customEnvID,
				WaitForReady:        pulumi.Bool(false),
			}, pulumi.Parent(res))
			if err != nil {
				return err
			}
			res.CustomDomains = append(res.CustomDomains, pd)
			opts = append(opts, pulumi.DependsOn([]pulumi.Resource{pd}))
		} else if !strings.HasSuffix(dom, ".vercel.app") {
			aliasInput = ensureAliasCertOutput(ctx, aliasInput, refs.teamID, apiToken, "")
		}
		al, err := vercelprov.NewAlias(ctx, fmt.Sprintf("%s-extra-alias-%d", name, idx), &vercelprov.AliasArgs{
			DeploymentId: dep.ID(),
			Alias:        aliasInput,
			TeamId:       optionalVercelStr(spec.TeamID),
		}, opts...)
		if err != nil {
			return err
		}
		res.Aliases = append(res.Aliases, al)
	}
	return nil
}

func extraProjectDomainTarget(env core.Environment, spec WebAppArgs, refs webAppRefs) (bool, pulumi.StringPtrInput) {
	switch {
	case env == core.EnvProd:
		return true, nil
	case env == core.EnvStage && !spec.SkipStageEnvironment && isOutSet(refs.stageEnvID):
		return true, nonEmptyStringPtrOutput(refs.stageEnvID)
	case env == core.EnvDev && usesDevCustomEnv(spec) && isOutSet(refs.devEnvID):
		return true, nonEmptyStringPtrOutput(refs.devEnvID)
	default:
		return false, nil
	}
}

func buildDeploymentArgs(
	meta core.ResourceMeta,
	spec WebAppArgs,
	refs webAppRefs,
	resolved webAppEnvVars,
	files map[string]string,
) *vercelprov.DeploymentArgs {
	mergedEnv := make(pulumi.StringMap, len(resolved.plain)+len(resolved.secrets))
	for k, v := range resolved.plain {
		mergedEnv[k] = v
	}
	for k, v := range resolved.secrets {
		mergedEnv[k] = v
	}
	depArgs := &vercelprov.DeploymentArgs{
		ProjectId:       refs.projectID,
		TeamId:          optionalVercelStr(spec.TeamID),
		Files:           pulumi.ToStringMap(files),
		PathPrefix:      optionalVercelStr(spec.PathPrefix),
		Production:      pulumi.Bool(meta.Environment == core.EnvProd),
		DeleteOnDestroy: pulumi.Bool(!meta.Environment.IsProtected()),
		Environment:     mergedEnv,
	}
	applyDeploymentCustomEnv(depArgs, meta.Environment, spec, refs)
	return depArgs
}

func applyDeploymentCustomEnv(
	depArgs *vercelprov.DeploymentArgs,
	env core.Environment,
	spec WebAppArgs,
	refs webAppRefs,
) {
	if env == core.EnvStage && !spec.SkipStageEnvironment && isOutSet(refs.stageEnvID) {
		depArgs.CustomEnvironmentId = nonEmptyStringPtrOutput(refs.stageEnvID)
	}
	if env == core.EnvDev && usesDevCustomEnv(spec) && isOutSet(refs.devEnvID) {
		depArgs.CustomEnvironmentId = nonEmptyStringPtrOutput(refs.devEnvID)
	}
}

func nonEmptyStringPtrOutput(out pulumi.StringOutput) pulumi.StringPtrOutput {
	return out.ApplyT(func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}).(pulumi.StringPtrOutput)
}

func registerWebAppOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *WebApp) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName": pulumi.String(meta.CanonicalName),
		"url":           res.URL,
		"urls":          res.URLs,
		"aliasHost":     res.AliasHost,
		"deploymentId":  res.DeploymentID,
	})
}

func sortedMapKeys(m map[string]pulumi.StringOutput) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

var (
	defaultCDNImageSizes   = []int{640, 828, 1200, 1920, 3840}
	defaultCDNImageFormats = []string{"image/avif", "image/webp"}
)

const (
	defaultCDNMinCacheTTL = 3600
	vercelBlobHostPattern = "*.public.blob.vercel-storage.com"
	defaultCDNCacheSource = "/(.*\\.(?:png|jpg|jpeg|webp|avif|gif|svg|ico|css|js|woff2))"
)

func hasGrantAccessLinks(links []core.Resource) bool {
	for _, link := range links {
		if link != nil && link.Link().GrantAccess != nil {
			return true
		}
	}
	return false
}

func hasLinkedBlobStore(links []core.Resource) bool {
	for _, link := range links {
		if link != nil && link.Link().Kind == "vercel-blob" {
			return true
		}
	}
	return false
}

func stageWebAppSourceDir(sourceDir string, cdn *CDNConfig, links []core.Resource) (string, error) {
	if cdn == nil || (!cdn.EnableImageOptimization && strings.TrimSpace(cdn.CacheControl) == "") {
		return sourceDir, nil
	}
	stagedDir, err := os.MkdirTemp("", "openbase-vercel-stage-*")
	if err != nil {
		return "", fmt.Errorf("vercel: create CDN staging dir: %w", err)
	}
	if err := copyDirContents(sourceDir, stagedDir); err != nil {
		_ = os.RemoveAll(stagedDir)
		return "", err
	}
	if err := mergeStagedVercelJSON(stagedDir, cdn, hasLinkedBlobStore(links)); err != nil {
		_ = os.RemoveAll(stagedDir)
		return "", err
	}
	return stagedDir, nil
}

func copyDirContents(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		return copySingleFile(path, dst)
	})
}

func copySingleFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func mergeStagedVercelJSON(stagedDir string, cdn *CDNConfig, includeBlobHost bool) error {
	cfgPath := filepath.Join(stagedDir, "vercel.json")
	doc := map[string]any{}
	if raw, err := os.ReadFile(cfgPath); err == nil {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("vercel: parse %s: %w", cfgPath, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if cdn.EnableImageOptimization {
		doc["images"] = buildMergedImagesConfig(doc["images"], cdn, includeBlobHost)
	}
	if cc := strings.TrimSpace(cdn.CacheControl); cc != "" {
		doc["headers"] = appendCDNHeaderRule(doc["headers"], defaultVercelStr(cdn.CacheSource, defaultCDNCacheSource), cc)
	}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("vercel: encode staged vercel.json: %w", err)
	}
	return os.WriteFile(cfgPath, append(encoded, '\n'), 0o600)
}

func buildMergedImagesConfig(existing any, cdn *CDNConfig, includeBlobHost bool) map[string]any {
	images := map[string]any{}
	if m, ok := existing.(map[string]any); ok {
		for k, v := range m {
			images[k] = v
		}
	}
	sizes := cdn.ImageSizes
	if len(sizes) == 0 {
		sizes = defaultCDNImageSizes
	}
	formats := cdn.ImageFormats
	if len(formats) == 0 {
		formats = defaultCDNImageFormats
	}
	ttl := cdn.MinimumCacheTTL
	if ttl <= 0 {
		ttl = defaultCDNMinCacheTTL
	}
	if _, ok := images["sizes"]; !ok {
		images["sizes"] = sizes
	}
	if _, ok := images["formats"]; !ok {
		images["formats"] = formats
	}
	if _, ok := images["minimumCacheTTL"]; !ok {
		images["minimumCacheTTL"] = ttl
	}
	images["remotePatterns"] = mergeRemotePatterns(images["remotePatterns"], cdn.RemoteImageHosts, includeBlobHost)
	return images
}

func mergeRemotePatterns(existing any, hosts []string, includeBlobHost bool) []any {
	var patterns []any
	seen := map[string]bool{}
	if list, ok := existing.([]any); ok {
		for _, item := range list {
			patterns = append(patterns, item)
			if m, ok := item.(map[string]any); ok {
				if h, ok := m["hostname"].(string); ok {
					seen[strings.ToLower(strings.TrimSpace(h))] = true
				}
			}
		}
	}
	allHosts := make([]string, 0, len(hosts)+1)
	if includeBlobHost {
		allHosts = append(allHosts, vercelBlobHostPattern)
	}
	allHosts = append(allHosts, hosts...)
	for _, h := range allHosts {
		clean := strings.ToLower(strings.TrimSpace(h))
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		patterns = append(patterns, map[string]string{
			"protocol": "https",
			"hostname": clean,
		})
	}
	return patterns
}

func appendCDNHeaderRule(existing any, source, cacheControl string) []any {
	var headers []any
	if list, ok := existing.([]any); ok {
		headers = slices.Clone(list)
	}
	headers = append(headers, map[string]any{
		"source": source,
		"headers": []map[string]string{
			{"key": "CDN-Cache-Control", "value": cacheControl},
		},
	})
	return headers
}
