package gcp

import (
	"errors"
	"fmt"
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/artifactregistry"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/logging"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/organizations"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/projects"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatelessResource = (*Project)(nil)
	_ ProjectInput           = (*Project)(nil)
	_ ProjectInput           = (*ProjectRef)(nil)

	// ErrLogSourceProjectRequired reports missing host GCP project when cross-project K8s log routing is enabled.
	ErrLogSourceProjectRequired = errors.New("gcp: log source GCP project is required when ClusterLogs is enabled")
	// ErrLogTargetProjectRequired reports routing cluster logs from Account without a dedicated product GCP project.
	ErrLogTargetProjectRequired = errors.New("gcp: dedicated product GCP project is required when routing cluster logs from Account")
	// ErrProjectGCPProjectRequired reports a gcp.Project handle whose gcpProject output is empty, preventing silent fallback into the platform account's GCP project.
	ErrProjectGCPProjectRequired = errors.New("gcp: Project has an empty gcpProject output; configure a product GCP project in infra/shared instead of falling back to the platform account")
)

// ProjectInput is satisfied by in-memory *Project handles and cross-stack *ProjectRef lookups.
type ProjectInput interface {
	gcpProjectValues() gcpProjectData
}

// ManagedProjectConfig configures opt-in creation or adoption of a dedicated per-product GCP project (organizations.Project) always guarded with Protect(true) and RetainOnDelete(true).
type ManagedProjectConfig struct {
	// ProjectID overrides the GCP project ID created or adopted (defaults to ImportProjectID or bounded ProjectName).
	ProjectID string
	// DisplayName overrides the human-readable GCP project display name (defaults to ProjectName; useful when adopting an existing project whose GCP display name differs from ProjectName).
	DisplayName string
	// ImportProjectID adopts an existing GCP project (such as "difflab-io") into Pulumi state via pulumi.Import.
	ImportProjectID string
	// OrgID overrides the GCP organization ID inherited from Account when creating a managed GCP project (ignored when FolderID is set).
	OrgID string
	// FolderID places a managed GCP project under a GCP folder instead of an organization root (takes precedence over inherited Account.OrgID).
	FolderID string
	// BillingAccount overrides the GCP billing account ID inherited from Account when creating a managed GCP project.
	BillingAccount string
	// Services lists GCP APIs to enable on the product project via projects.Service (short names like "storage" or full "*.googleapis.com" names; defaults to storage, secretmanager, artifactregistry, logging, iam).
	Services []string
}

// ClusterLogsConfig configures $0/mo cross-project Cloud Logging routing from a shared K8s cluster host GCP project into this product's GCP project.
type ClusterLogsConfig struct {
	// SourceGCPProject optionally overrides the host cluster GCP project ID where the Cloud Logging sink and exclusion filter are created (defaults to Account.GCPProject).
	SourceGCPProject pulumi.StringPtrInput
}

// ProjectArgs configures an application's shared GCP resources in infra/shared, including Artifact Registry, optional per-product GCP project management, and cross-project K8s log routing.
type ProjectArgs struct {
	// ProjectName overrides ctx.Project() in canonical naming and labels.
	ProjectName string
	// Repo optionally sets the source repository slug for OpenBase labels.
	Repo string
	// Account links the platform gcp.Account (inheriting OrgID, BillingAccount, BaseDomain, and default ClusterLogs host project).
	Account AccountInput
	// GCPProject explicitly targets a GCP project ID when not using ManagedProject.
	GCPProject pulumi.StringPtrInput
	// Location sets the Artifact Registry region (defaults to "us-central1").
	Location string
	// BaseDomain overrides the base domain inherited from Account.
	BaseDomain string
	// ImportRepositoryID imports an existing Artifact Registry repository instead of creating a new one.
	ImportRepositoryID string
	// SkipArtifactRegistry skips creating a per-product Docker Artifact Registry repository and inherits the shared platform Artifact Registry (RepositoryID/RepositoryURL) from Account when configured.
	SkipArtifactRegistry bool
	// ManagedProject opts in to provisioning or adopting a dedicated per-product GCP project (organizations.Project) guarded with Protect(true) and RetainOnDelete(true).
	ManagedProject *ManagedProjectConfig
	// ClusterLogs enables a host-project Cloud Logging sink, target roles/logging.bucketWriter IAM binding, and host exclusion filter routing <project>-* K8s container logs into this product's GCP project at $0/mo.
	ClusterLogs *ClusterLogsConfig
	// ExtraLabels merges additional GCP resource labels onto managed resources.
	ExtraLabels map[string]string
}

// Project is the provisioned handle for an application's shared GCP project, Artifact Registry repository, enabled APIs, and optional cross-project log routing.
type Project struct {
	pulumi.ResourceState
	core.StatelessMeta

	// ManagedProject is the opt-in dedicated GCP organizations.Project (nil when ProjectArgs.ManagedProject is nil).
	ManagedProject *organizations.Project
	// EnabledServices lists GCP APIs enabled on the product project via projects.Service.
	EnabledServices []*projects.Service
	// Repository is the application's shared Docker Artifact Registry repository (nil when ProjectArgs.SkipArtifactRegistry is true).
	Repository *artifactregistry.Repository
	// LogSink is the host-project Cloud Logging sink routing <project>-* K8s container logs into this product project (nil unless ClusterLogs is set).
	LogSink *logging.ProjectSink
	// LogSinkWriterIAM grants roles/logging.bucketWriter to the sink's unique writer identity on the product project (nil unless cross-project ClusterLogs is set).
	LogSinkWriterIAM *projects.IAMMember
	// LogExclusion excludes routed <project>-* K8s container logs from the host project's _Default bucket to prevent double billing (nil unless ClusterLogs is set).
	LogExclusion *logging.ProjectExclusion
	// GCPProject is the effective GCP project ID for this application's resources.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the numeric GCP project number (populated from ManagedProject or inherited from Account).
	GCPProjectNumber pulumi.StringOutput
	// BaseDomain is the normalized base domain propagated to environment resources.
	BaseDomain pulumi.StringOutput
	// RepositoryID is the Artifact Registry repository ID.
	RepositoryID pulumi.StringOutput
	// RepositoryURL is the full Docker registry URL (<location>-docker.pkg.dev/<project>/<repo>).
	RepositoryURL pulumi.StringOutput
	// LogSinkWriterIdentity is the GCP Cloud Logging sink writer identity (empty unless ClusterLogs is set).
	LogSinkWriterIdentity pulumi.StringOutput
}

// ProjectRef provides typed cross-stack access to a shared gcp.Project exported in infra/shared.
type ProjectRef struct {
	// GCPProject is the product's effective GCP project ID from the shared manifest.
	GCPProject pulumi.StringOutput
	// GCPProjectNumber is the product's numeric GCP project number from the shared manifest.
	GCPProjectNumber pulumi.StringOutput
	// BaseDomain is the base domain from the shared manifest.
	BaseDomain pulumi.StringOutput
	// RepositoryID is the Artifact Registry repository ID from the shared manifest.
	RepositoryID pulumi.StringOutput
	// RepositoryURL is the full Docker registry URL from the shared manifest.
	RepositoryURL pulumi.StringOutput
}

// NewProject provisions per-application shared GCP resources (optional dedicated GCP project, APIs, Artifact Registry, and cross-project K8s log routing) on the shared stack.
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error) {
	if err := core.RequireSharedStack(ctx); err != nil {
		return nil, err
	}
	if args == nil {
		args = &ProjectArgs{}
	}
	spec := *args
	if spec.Account == nil && spec.GCPProject == nil {
		if plat, err := core.DefaultPlatform(ctx); err == nil && plat != nil {
			spec.Account = LookupAccount(plat, "")
		}
	}
	name = defaultStr(name, "gcp")
	res := &Project{
		LogSinkWriterIdentity: pulumi.String("").ToStringOutput(),
	}
	meta, err := core.InitStateless(ctx, "openbase:gcp:Project", "gcp-project", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     spec.ProjectName,
		Repo:        spec.Repo,
		Environment: string(core.EnvShared),
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionGCPProject(ctx, name, meta, spec, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildGCPProjectLink(meta, spec, res))
	return res, registerProjectOutputs(ctx, res)
}

// LookupProject resolves a shared gcp.Project by alias name from an infra/shared ScopeRef.
func LookupProject(shared *core.ScopeRef, name string) *ProjectRef {
	if shared == nil {
		return nil
	}
	alias := []string{name}
	return &ProjectRef{
		GCPProject:       shared.ManifestAttr("gcp-project", alias, "gcpProject"),
		GCPProjectNumber: shared.ManifestAttr("gcp-project", alias, "gcpProjectNumber"),
		BaseDomain:       shared.ManifestAttr("gcp-project", alias, "baseDomain"),
		RepositoryID:     shared.ManifestAttr("gcp-project", alias, "repositoryId"),
		RepositoryURL:    shared.ManifestAttr("gcp-project", alias, "repositoryUrl"),
	}
}

// Private helpers ------------------------------------------------------------

var defaultManagedProjectServices = []string{
	"storage.googleapis.com",
	"secretmanager.googleapis.com",
	"artifactregistry.googleapis.com",
	"logging.googleapis.com",
	"iam.googleapis.com",
}

type gcpProjectData struct {
	baseDomain       pulumi.StringOutput
	repositoryID     pulumi.StringOutput
	gcpProject       pulumi.StringOutput
	gcpProjectNumber pulumi.StringOutput
}

func (p *Project) gcpProjectValues() gcpProjectData {
	if p == nil {
		return gcpProjectData{}
	}
	return gcpProjectData{
		baseDomain:       p.BaseDomain,
		repositoryID:     p.RepositoryID,
		gcpProject:       p.GCPProject,
		gcpProjectNumber: p.GCPProjectNumber,
	}
}

func (r *ProjectRef) gcpProjectValues() gcpProjectData {
	if r == nil {
		return gcpProjectData{}
	}
	return gcpProjectData{
		baseDomain:       r.BaseDomain,
		repositoryID:     r.RepositoryID,
		gcpProject:       r.GCPProject,
		gcpProjectNumber: r.GCPProjectNumber,
	}
}

type resolvedProjectAccount struct {
	baseDomain       pulumi.StringOutput
	accountProject   pulumi.StringPtrInput
	gcpProjectNumber pulumi.StringOutput
	orgID            pulumi.StringOutput
	billingAccount   pulumi.StringOutput
	repositoryID     pulumi.StringOutput
	repositoryURL    pulumi.StringOutput
	deps             []pulumi.Resource
}

func provisionGCPProject(ctx *pulumi.Context, name string, meta core.ResourceMeta, spec ProjectArgs, res *Project) error {
	location := defaultStr(spec.Location, "us-central1")
	acc := resolveProjectAccountInputs(spec)
	res.BaseDomain = acc.baseDomain

	gcpProj, projNumber, deps, err := resolveOrCreateManagedProject(ctx, name, meta, spec, acc, res)
	if err != nil {
		return err
	}
	svcList := resolveManagedProjectServices(spec)
	svcs, err := enableProductProjectServices(ctx, name, gcpProj, svcList, deps, res)
	if err != nil {
		return err
	}
	res.EnabledServices = svcs
	for _, svc := range svcs {
		deps = append(deps, svc)
	}

	if err := provisionProjectArtifactRegistry(ctx, name, location, meta, spec, acc, gcpProj, deps, res); err != nil {
		return err
	}
	res.GCPProject = resolveEffectiveProjectIDOutput(gcpProj, res.ManagedProject, res.Repository)
	res.GCPProjectNumber = projNumber

	return provisionOptionalClusterLogRouting(ctx, name, meta, spec, acc, deps, res)
}

func resolveOrCreateManagedProject(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec ProjectArgs,
	acc resolvedProjectAccount,
	res *Project,
) (pulumi.StringPtrInput, pulumi.StringOutput, []pulumi.Resource, error) {
	deps := append([]pulumi.Resource(nil), acc.deps...)
	if spec.ManagedProject == nil {
		gcpProj := spec.GCPProject
		projNum := pulumi.String("").ToStringOutput()
		if gcpProj == nil {
			// Legacy compatibility fallback for unmigrated infra/shared stacks (tracked for removal in DIFF-453).
			gcpProj = acc.accountProject
			if pulumix.IsSet(acc.gcpProjectNumber) {
				projNum = acc.gcpProjectNumber
			}
		}
		return gcpProj, projNum, deps, nil
	}

	cfg := *spec.ManagedProject
	importID := normalizeImportProjectID(cfg.ImportProjectID)
	projectID := resolveManagedProjectID(meta, cfg, importID)
	displayName := defaultStr(strings.TrimSpace(cfg.DisplayName), meta.Project)
	projArgs := &organizations.ProjectArgs{
		Name:           pulumi.String(displayName),
		ProjectId:      pulumi.String(projectID),
		OrgId:          resolveManagedProjectOrgID(cfg, acc),
		FolderId:       optionalTrimmedStringPtr(cfg.FolderID),
		BillingAccount: resolveManagedProjectBillingAccount(cfg, acc),
		Labels:         resolveManagedProjectLabels(meta, spec, importID),
	}
	projOpts := []pulumi.ResourceOption{
		pulumi.Parent(res),
		pulumi.Protect(true),
		pulumi.RetainOnDelete(true),
	}
	if importID != "" {
		projOpts = append(projOpts,
			pulumi.Import(pulumi.ID(importID)),
			pulumi.IgnoreChanges([]string{"name", "labels", "autoCreateNetwork", "deletionPolicy"}),
		)
	}
	managed, err := organizations.NewProject(ctx, name+"-project", projArgs, projOpts...)
	if err != nil {
		return nil, pulumi.StringOutput{}, nil, err
	}
	res.ManagedProject = managed
	deps = append(deps, managed)
	return managed.ProjectId.ToStringPtrOutput(), managed.Number, deps, nil
}

func normalizeImportProjectID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	return strings.TrimPrefix(trimmed, "projects/")
}

func resolveManagedProjectID(meta core.ResourceMeta, cfg ManagedProjectConfig, importID string) string {
	if id := strings.TrimSpace(cfg.ProjectID); id != "" {
		return id
	}
	if importID != "" {
		return importID
	}
	return core.BoundedName(meta.Project, 30)
}

func resolveManagedProjectOrgID(cfg ManagedProjectConfig, acc resolvedProjectAccount) pulumi.StringPtrInput {
	if strings.TrimSpace(cfg.FolderID) != "" {
		return nil
	}
	if id := strings.TrimSpace(cfg.OrgID); id != "" {
		return pulumi.String(id)
	}
	if pulumix.IsSet(acc.orgID) {
		return nonEmptyStrPtrOutput(acc.orgID)
	}
	return nil
}

func resolveManagedProjectBillingAccount(cfg ManagedProjectConfig, acc resolvedProjectAccount) pulumi.StringPtrInput {
	if id := strings.TrimSpace(cfg.BillingAccount); id != "" {
		return pulumi.String(id)
	}
	if pulumix.IsSet(acc.billingAccount) {
		return nonEmptyStrPtrOutput(acc.billingAccount)
	}
	return nil
}

func optionalTrimmedStringPtr(raw string) pulumi.StringPtrInput {
	if trimmed := strings.TrimSpace(raw); trimmed != "" {
		return pulumi.String(trimmed)
	}
	return nil
}

func resolveManagedProjectLabels(meta core.ResourceMeta, spec ProjectArgs, importID string) pulumi.StringMapInput {
	if importID != "" && len(spec.ExtraLabels) == 0 {
		return nil
	}
	return core.GCPLabels(meta, spec.ExtraLabels)
}

func resolveManagedProjectServices(spec ProjectArgs) []string {
	if spec.ManagedProject == nil {
		return nil
	}
	if len(spec.ManagedProject.Services) > 0 {
		return spec.ManagedProject.Services
	}
	if !spec.SkipArtifactRegistry {
		return defaultManagedProjectServices
	}
	out := make([]string, 0, len(defaultManagedProjectServices))
	for _, svc := range defaultManagedProjectServices {
		if svc != "artifactregistry.googleapis.com" {
			out = append(out, svc)
		}
	}
	return out
}

func enableProductProjectServices(
	ctx *pulumi.Context,
	name string,
	gcpProj pulumi.StringPtrInput,
	list []string,
	deps []pulumi.Resource,
	parent pulumi.Resource,
) ([]*projects.Service, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]*projects.Service, 0, len(list))
	for _, rawAPI := range list {
		api := normalizeGCPServiceName(rawAPI)
		if api == "" {
			continue
		}
		short := strings.TrimSuffix(api, ".googleapis.com")
		svc, err := projects.NewService(ctx, fmt.Sprintf("%s-api-%s", name, short), &projects.ServiceArgs{
			Project:                  gcpProj,
			Service:                  pulumi.String(api),
			DisableOnDestroy:         pulumi.Bool(false),
			DisableDependentServices: pulumi.Bool(false),
		}, pulumi.Parent(parent), pulumi.DependsOn(deps))
		if err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, nil
}

func normalizeGCPServiceName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, ".") {
		return trimmed
	}
	return trimmed + ".googleapis.com"
}

func provisionProjectArtifactRegistry(
	ctx *pulumi.Context,
	name, location string,
	meta core.ResourceMeta,
	spec ProjectArgs,
	acc resolvedProjectAccount,
	gcpProj pulumi.StringPtrInput,
	deps []pulumi.Resource,
	res *Project,
) error {
	if spec.SkipArtifactRegistry {
		res.RepositoryID = acc.repositoryID
		res.RepositoryURL = acc.repositoryURL
		return nil
	}
	repo, err := createProductArtifactRegistry(ctx, name, location, meta, spec, gcpProj, deps, res)
	if err != nil {
		return err
	}
	res.Repository = repo
	res.RepositoryID = repo.RepositoryId
	res.RepositoryURL = pulumi.Sprintf("%s-docker.pkg.dev/%s/%s", location, repo.Project, repo.RepositoryId)
	return nil
}

func createProductArtifactRegistry(
	ctx *pulumi.Context,
	name, location string,
	meta core.ResourceMeta,
	spec ProjectArgs,
	gcpProj pulumi.StringPtrInput,
	deps []pulumi.Resource,
	parent pulumi.Resource,
) (*artifactregistry.Repository, error) {
	repoOpts := []pulumi.ResourceOption{pulumi.Parent(parent), pulumi.DependsOn(deps)}
	if spec.ImportRepositoryID != "" {
		repoOpts = append(repoOpts, pulumi.Import(pulumi.ID(spec.ImportRepositoryID)))
	}
	return artifactregistry.NewRepository(ctx, name+"-ar", &artifactregistry.RepositoryArgs{
		Project:      gcpProj,
		Location:     pulumi.String(location),
		RepositoryId: pulumi.String(core.BoundedName(meta.CanonicalName, 63)),
		Format:       pulumi.String("DOCKER"),
		Labels:       core.GCPLabels(meta, spec.ExtraLabels),
	}, repoOpts...)
}

func resolveEffectiveProjectIDOutput(
	gcpProj pulumi.StringPtrInput,
	managed *organizations.Project,
	repo *artifactregistry.Repository,
) pulumi.StringOutput {
	if managed != nil {
		return managed.ProjectId
	}
	if gcpProj != nil {
		return ptrInputToStringOutput(gcpProj)
	}
	if repo != nil {
		return repo.Project
	}
	return pulumi.String("").ToStringOutput()
}

func provisionOptionalClusterLogRouting(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec ProjectArgs,
	acc resolvedProjectAccount,
	deps []pulumi.Resource,
	res *Project,
) error {
	if spec.ClusterLogs == nil {
		return nil
	}
	sourceProj, err := resolveLogSourceProject(spec, acc)
	if err != nil {
		return err
	}
	filter := fmt.Sprintf(`resource.type="k8s_container" AND resource.labels.namespace_name=~"^%s-"`, meta.Project)
	destination := pulumi.Sprintf("logging.googleapis.com/projects/%s/locations/global/buckets/_Default", res.GCPProject)

	sink, err := logging.NewProjectSink(ctx, name+"-cluster-logs-sink", &logging.ProjectSinkArgs{
		Project:              sourceProj,
		Name:                 pulumi.String(core.BoundedName(meta.CanonicalName+"-k8s-logs", 100)),
		Description:          pulumi.String(fmt.Sprintf("Routes %s-* K8s container logs into product GCP project", meta.Project)),
		Destination:          destination,
		Filter:               pulumi.String(filter),
		UniqueWriterIdentity: pulumi.Bool(true),
	}, pulumi.Parent(res), pulumi.DependsOn(deps))
	if err != nil {
		return err
	}
	exclDeps := []pulumi.Resource{sink}
	if !isKnownSameProjectLogTarget(meta, spec) {
		writerIAM, err := projects.NewIAMMember(ctx, name+"-cluster-logs-writer", &projects.IAMMemberArgs{
			Project: res.GCPProject,
			Role:    pulumi.String("roles/logging.bucketWriter"),
			Member:  sink.WriterIdentity,
		}, pulumi.Parent(res), pulumi.DependsOn(append(append([]pulumi.Resource(nil), deps...), sink)))
		if err != nil {
			return err
		}
		res.LogSinkWriterIAM = writerIAM
		exclDeps = append(exclDeps, writerIAM)
	}
	exclusion, err := logging.NewProjectExclusion(ctx, name+"-cluster-logs-exclusion", &logging.ProjectExclusionArgs{
		Project:     sourceProj,
		Name:        pulumi.String(core.BoundedName(meta.CanonicalName+"-k8s-logs-excl", 100)),
		Description: pulumi.String(fmt.Sprintf("Excludes routed %s-* K8s container logs from host _Default bucket", meta.Project)),
		Filter:      pulumi.String(filter),
	}, pulumi.Parent(res), pulumi.DependsOn(exclDeps))
	if err != nil {
		return err
	}
	res.LogSink = sink
	res.LogExclusion = exclusion
	res.LogSinkWriterIdentity = sink.WriterIdentity
	return nil
}

// isKnownSameProjectLogTarget returns true when ClusterLogs.SourceGCPProject is explicitly the same concrete GCP project ID as the target project.
// Google Cloud Logging omits writerIdentity for same-project _Default bucket sinks, so skipping the redundant IAM binding avoids invalid empty-member errors in single-project sandboxes.
func isKnownSameProjectLogTarget(meta core.ResourceMeta, spec ProjectArgs) bool {
	if spec.ClusterLogs == nil {
		return false
	}
	src, ok := staticStringPtrValue(spec.ClusterLogs.SourceGCPProject)
	if !ok || src == "" {
		return false
	}
	if spec.ManagedProject != nil {
		target := resolveManagedProjectID(meta, *spec.ManagedProject, normalizeImportProjectID(spec.ManagedProject.ImportProjectID))
		return src == target
	}
	target, ok := staticStringPtrValue(spec.GCPProject)
	return ok && src == target
}

func staticStringPtrValue(in pulumi.StringPtrInput) (string, bool) {
	switch v := in.(type) {
	case pulumi.String:
		return strings.TrimSpace(string(v)), true
	case *pulumi.String:
		if v == nil {
			return "", false
		}
		return strings.TrimSpace(string(*v)), true
	default:
		return "", false
	}
}

func resolveLogSourceProject(spec ProjectArgs, acc resolvedProjectAccount) (pulumi.StringPtrInput, error) {
	if spec.ClusterLogs.SourceGCPProject != nil {
		return spec.ClusterLogs.SourceGCPProject, nil
	}
	if acc.accountProject == nil {
		return nil, ErrLogSourceProjectRequired
	}
	if spec.ManagedProject == nil && spec.GCPProject == nil {
		return nil, ErrLogTargetProjectRequired
	}
	return acc.accountProject.ToStringPtrOutput().ApplyT(func(p *string) (*string, error) {
		if p == nil || strings.TrimSpace(*p) == "" {
			return nil, ErrLogSourceProjectRequired
		}
		trimmed := strings.TrimSpace(*p)
		return &trimmed, nil
	}).(pulumi.StringPtrOutput), nil
}

func resolveProjectAccountInputs(spec ProjectArgs) resolvedProjectAccount {
	out := resolvedProjectAccount{
		baseDomain:    pulumi.String(core.NormalizeDomain(spec.BaseDomain)).ToStringOutput(),
		repositoryID:  pulumi.String("").ToStringOutput(),
		repositoryURL: pulumi.String("").ToStringOutput(),
	}
	if spec.Account == nil {
		return out
	}
	acc := spec.Account.gcpAccountValues()
	if acc.local != nil {
		for _, svc := range acc.local.EnabledServices {
			out.deps = append(out.deps, svc)
		}
	}
	if pulumix.IsSet(acc.gcpProject) {
		out.accountProject = nonEmptyStrPtrOutput(acc.gcpProject)
	}
	out.gcpProjectNumber = acc.gcpProjectNumber
	out.orgID = acc.orgID
	out.billingAccount = acc.billingAccount
	if pulumix.IsSet(acc.repositoryID) {
		out.repositoryID = acc.repositoryID
	}
	if pulumix.IsSet(acc.repositoryURL) {
		out.repositoryURL = acc.repositoryURL
	}
	if core.NormalizeDomain(spec.BaseDomain) == "" && pulumix.IsSet(acc.baseDomain) {
		out.baseDomain = acc.baseDomain
	}
	return out
}

func buildGCPProjectLink(meta core.ResourceMeta, spec ProjectArgs, res *Project) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"baseDomain":       res.BaseDomain,
		"repositoryId":     res.RepositoryID,
		"repositoryUrl":    res.RepositoryURL,
		"gcpProject":       res.GCPProject,
		"gcpProjectNumber": res.GCPProjectNumber,
	}
	exports := map[string]pulumi.Input{
		"baseDomain":    res.BaseDomain,
		"repositoryId":  res.RepositoryID,
		"repositoryUrl": res.RepositoryURL,
		"gcpProject":    res.GCPProject,
	}
	if spec.ManagedProject != nil || res.ManagedProject != nil {
		exports["gcpProjectNumber"] = res.GCPProjectNumber
	}
	if res.LogSink != nil {
		attrs["logSinkWriterIdentity"] = res.LogSinkWriterIdentity
		exports["logSinkWriterIdentity"] = res.LogSinkWriterIdentity
	}
	return core.LinkDescriptor{
		Name:         meta.Name,
		Kind:         meta.Kind,
		Attributes:   attrs,
		StackExports: exports,
	}
}

func registerProjectOutputs(ctx *pulumi.Context, res *Project) error {
	outs := pulumi.Map{
		"baseDomain":       res.BaseDomain,
		"repositoryId":     res.RepositoryID,
		"repositoryUrl":    res.RepositoryURL,
		"gcpProject":       res.GCPProject,
		"gcpProjectNumber": res.GCPProjectNumber,
	}
	if res.LogSink != nil {
		outs["logSinkWriterIdentity"] = res.LogSinkWriterIdentity
	}
	return ctx.RegisterResourceOutputs(res, outs)
}

func nonEmptyStrPtrOutput(out pulumi.StringOutput) pulumi.StringPtrOutput {
	return out.ApplyT(func(s string) *string {
		if s == "" {
			return nil
		}
		return &s
	}).(pulumi.StringPtrOutput)
}

func resolveProductGCPProject(explicit pulumi.StringPtrInput, proj ProjectInput, acc AccountInput) pulumi.StringPtrInput {
	if explicit != nil {
		return explicit
	}
	if proj != nil {
		return requireProjectGCPProject(proj.gcpProjectValues().gcpProject)
	}
	if acc != nil {
		accProj := acc.gcpAccountValues().gcpProject
		if pulumix.IsSet(accProj) {
			return nonEmptyStrPtrOutput(accProj)
		}
	}
	return nil
}

func resolveProductGCPProjectWithDefaultShared(
	ctx *pulumi.Context,
	envOverride string,
	explicit pulumi.StringPtrInput,
	proj ProjectInput,
	acc AccountInput,
) (pulumi.StringPtrInput, ProjectInput) {
	if explicit != nil || proj != nil || acc != nil {
		return resolveProductGCPProject(explicit, proj, acc), proj
	}
	if env, err := core.ResolveEnvironment(ctx, envOverride); err == nil && env == core.EnvShared {
		return nil, nil
	}
	shared, err := core.DefaultShared(ctx)
	if err != nil || shared == nil {
		return nil, nil
	}
	ref := LookupProject(shared, "")
	if ref == nil {
		return nil, nil
	}
	return nonEmptyStrPtrOutput(ref.GCPProject), ref
}

func requireProjectGCPProject(out pulumi.StringOutput) pulumi.StringPtrOutput {
	if !pulumix.IsSet(out) {
		return pulumi.String("").ToStringOutput().ApplyT(func(string) (*string, error) {
			return nil, ErrProjectGCPProjectRequired
		}).(pulumi.StringPtrOutput)
	}
	return out.ApplyT(func(s string) (*string, error) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			return nil, ErrProjectGCPProjectRequired
		}
		return &trimmed, nil
	}).(pulumi.StringPtrOutput)
}
