// Package gcp provides OpenBase Pulumi components for Google Cloud Platform across Account, Project, CloudLoadBalancer, CloudRunService, and Bucket tiers.
package gcp

import (
	"fmt"
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/artifactregistry"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/bigquery"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/billing"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/iam"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/kms"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/organizations"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/projects"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.AccountResource = (*Account)(nil)
	_ AccountInput         = (*Account)(nil)
	_ AccountInput         = (*AccountRef)(nil)
)

// AccountInput is satisfied by in-memory *Account handles and cross-stack *AccountRef lookups.
type AccountInput interface {
	gcpAccountValues() gcpAccountData
}

// BillingConfig configures GCP Cloud Billing linkage and optional BigQuery billing export dataset management on gcp.Account.
type BillingConfig struct {
	// AccountID is the GCP billing account ID (e.g. "012DEE-8FDFF0-2C02F1") inherited by managed per-product gcp.Project stacks.
	AccountID string
	// ExportDatasetID optionally creates or adopts a protected BigQuery dataset (e.g. "billing_export") for Cloud Billing and GKE Cost Allocation export.
	ExportDatasetID string
	// ExportLocation optionally sets the BigQuery dataset location for ExportDatasetID (defaults to "US").
	ExportLocation string
	// ImportExportDatasetID optionally adopts an existing BigQuery dataset (e.g. "devops-466002:billing_export" or "projects/devops-466002/datasets/billing_export") via pulumi.Import.
	ImportExportDatasetID string
}

// ArtifactRegistryConfig configures an optional shared platform-level Docker Artifact Registry repository on gcp.Account.
type ArtifactRegistryConfig struct {
	// RepositoryID overrides the Docker Artifact Registry repository ID (defaults to ImportRepositoryID basename or bounded "<org>-docker-registry").
	RepositoryID string
	// Location overrides the Artifact Registry region (defaults to AccountArgs.Location, e.g. "us-east1").
	Location string
	// Description overrides the Artifact Registry repository description.
	Description string
	// ImportRepositoryID adopts an existing Docker Artifact Registry repository (either a bare repository ID or full "projects/<project>/locations/<location>/repositories/<id>" resource name) via pulumi.Import guarded with Protect(true) and RetainOnDelete(true).
	ImportRepositoryID string
}

// AccountArgs configures account-level GCP prerequisites (APIs, Workload Identity Pool, linked OIDC issuers, KMS, optional billing export, and wildcard Load Balancer).
type AccountArgs struct {
	Org        string
	GCPProject pulumi.StringPtrInput
	// GCPProjectNumber is the numeric GCP project number override.
	//
	// Deprecated: Omit GCPProjectNumber; NewAccount auto-resolves it from GCPProject via organizations.LookupProjectOutput (tracked for removal in DIFF-453).
	GCPProjectNumber string
	// OrgID optionally sets the numeric GCP organization ID (e.g. "835144495") inherited by managed per-product gcp.Project stacks.
	OrgID string
	// Billing optionally configures GCP billing account inheritance and a protected BigQuery Cloud Billing export dataset.
	Billing *BillingConfig
	// Budgets optionally configures monthly Google Cloud Billing alert budgets (50%/80%/100% CURRENT_SPEND by default) on Billing.AccountID.
	Budgets []BudgetSpec
	// ArtifactRegistry optionally provisions or adopts a shared platform-level Docker Artifact Registry repository guarded with Protect(true) and RetainOnDelete(true).
	ArtifactRegistry             *ArtifactRegistryConfig
	Location                     string
	PoolSuffix                   string
	Links                        []core.OIDCProviderSource
	BaseDomain                   string
	EnableLoadBalancer           bool
	Services                     []string
	SkipKeyRing                  bool
	ImportWorkloadIdentityPoolID string
	ImportKeyRingID              string
	ExtraLabels                  map[string]string
}

// Account holds account-level enabled GCP APIs, Workload Identity Pool, linked OIDC providers, KMS KeyRing, and optional LoadBalancer.
type Account struct {
	pulumi.ResourceState
	core.AccountMeta

	EnabledServices      []*projects.Service
	WorkloadIdentityPool *iam.WorkloadIdentityPool
	OIDCProviders        map[string]*iam.WorkloadIdentityPoolProvider
	OIDCProviderNames    map[string]pulumi.StringOutput
	KeyRing              *kms.KeyRing
	// BillingExportDataset is the optional protected BigQuery dataset for Cloud Billing and GKE Cost Allocation export (nil when BillingExportDatasetID is unset).
	BillingExportDataset *bigquery.Dataset
	// Budgets lists the optional monthly Google Cloud Billing budgets provisioned by AccountArgs.Budgets.
	Budgets []*billing.Budget
	// ArtifactRegistry is the optional shared platform-level Docker Artifact Registry repository (nil when AccountArgs.ArtifactRegistry is nil).
	ArtifactRegistry *artifactregistry.Repository
	LoadBalancer     *CloudLoadBalancer
	GCPProject       pulumi.StringOutput
	GCPProjectNumber pulumi.StringOutput
	// OrgID is the normalized GCP organization ID exported for per-product gcp.Project inheritance.
	OrgID pulumi.StringOutput
	// BillingAccount is the normalized GCP billing account ID exported for per-product gcp.Project inheritance.
	BillingAccount pulumi.StringOutput
	// BillingExportDatasetID is the provisioned BigQuery billing export dataset ID (empty when omitted).
	BillingExportDatasetID pulumi.StringOutput
	// BillingExportSetupURL is the 1-click Google Cloud Console URL to bind BillingAccount export to BillingExportDatasetID (empty when BillingAccount or dataset is omitted).
	BillingExportSetupURL    pulumi.StringOutput
	BaseDomain               pulumi.StringOutput
	Location                 pulumi.StringOutput
	WorkloadIdentityPoolName pulumi.StringOutput
	KeyRingID                pulumi.StringOutput
	// RepositoryID is the shared platform Docker Artifact Registry repository ID (empty when ArtifactRegistry is nil).
	RepositoryID pulumi.StringOutput
	// RepositoryURL is the full shared platform Docker registry URL (<location>-docker.pkg.dev/<project>/<repo>; empty when ArtifactRegistry is nil).
	RepositoryURL pulumi.StringOutput
	// RepositoryLocation is the GCP region hosting the shared platform Docker Artifact Registry (empty when ArtifactRegistry is nil).
	RepositoryLocation pulumi.StringOutput
}

// AccountRef provides typed cross-stack access to a gcp.Account exported in infra/platform.
type AccountRef struct {
	GCPProject       pulumi.StringOutput
	GCPProjectNumber pulumi.StringOutput
	// OrgID is the looked-up GCP organization ID from the platform manifest.
	OrgID pulumi.StringOutput
	// BillingAccount is the looked-up GCP billing account ID from the platform manifest.
	BillingAccount pulumi.StringOutput
	// BillingExportDatasetID is the looked-up BigQuery billing export dataset ID from the platform manifest.
	BillingExportDatasetID pulumi.StringOutput
	// BillingExportSetupURL is the looked-up Google Cloud Console billing export URL from the platform manifest.
	BillingExportSetupURL    pulumi.StringOutput
	Location                 pulumi.StringOutput
	BaseDomain               pulumi.StringOutput
	WorkloadIdentityPoolName pulumi.StringOutput
	KeyRingID                pulumi.StringOutput
	// RepositoryID is the looked-up shared platform Docker Artifact Registry repository ID from the platform manifest.
	RepositoryID pulumi.StringOutput
	// RepositoryURL is the looked-up shared platform Docker registry URL from the platform manifest.
	RepositoryURL pulumi.StringOutput
	// RepositoryLocation is the looked-up shared platform Docker registry region from the platform manifest.
	RepositoryLocation pulumi.StringOutput

	plat *core.ScopeRef
	name []string
}

// NewAccount provisions account-level GCP prerequisites and attaches any linked OIDC issuers.
func NewAccount(ctx *pulumi.Context, name string, args *AccountArgs, opts ...pulumi.ResourceOption) (*Account, error) {
	if args == nil {
		args = &AccountArgs{}
	}
	name = defaultStr(name, "gcp")
	orgScope := core.OrgScope(args.Org, ctx.Organization())
	res := &Account{
		OIDCProviders:          map[string]*iam.WorkloadIdentityPoolProvider{},
		OIDCProviderNames:      map[string]pulumi.StringOutput{},
		GCPProject:             ptrInputToStringOutput(args.GCPProject),
		GCPProjectNumber:       resolveAccountProjectNumber(ctx, *args),
		OrgID:                  pulumi.String(strings.TrimSpace(args.OrgID)).ToStringOutput(),
		BillingAccount:         pulumi.String(accountBillingID(*args)).ToStringOutput(),
		BillingExportDatasetID: pulumi.String("").ToStringOutput(),
		BillingExportSetupURL:  pulumi.String("").ToStringOutput(),
		RepositoryID:           pulumi.String("").ToStringOutput(),
		RepositoryURL:          pulumi.String("").ToStringOutput(),
		RepositoryLocation:     pulumi.String("").ToStringOutput(),
	}
	info, err := core.InitAccount(ctx, "openbase:gcp:Account", "gcp-account", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}
	if err := provisionGCPAccount(ctx, name, orgScope, info, *args, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildGCPAccountLink(info, *args, res))
	return res, registerAccountOutputs(ctx, *args, res)
}

// LookupAccount resolves a gcp.Account by alias name from an infra/platform ScopeRef.
func LookupAccount(plat *core.ScopeRef, name string) *AccountRef {
	if plat == nil {
		return nil
	}
	alias := []string{name}
	return &AccountRef{
		GCPProject:               plat.ManifestAttr("gcp-account", alias, "gcpProject"),
		GCPProjectNumber:         plat.ManifestAttr("gcp-account", alias, "gcpProjectNumber"),
		OrgID:                    plat.ManifestAttr("gcp-account", alias, "orgId"),
		BillingAccount:           plat.ManifestAttr("gcp-account", alias, "billingAccount"),
		BillingExportDatasetID:   plat.ManifestAttr("gcp-account", alias, "billingExportDatasetId"),
		BillingExportSetupURL:    plat.ManifestAttr("gcp-account", alias, "billingExportSetupUrl"),
		Location:                 plat.ManifestAttr("gcp-account", alias, "location"),
		BaseDomain:               plat.ManifestAttr("gcp-account", alias, "baseDomain", "gcpBaseDomain"),
		WorkloadIdentityPoolName: plat.ManifestAttr("gcp-account", alias, "workloadIdentityPoolName"),
		KeyRingID:                plat.ManifestAttr("gcp-account", alias, "keyRingId"),
		RepositoryID:             plat.ManifestAttr("gcp-account", alias, "repositoryId"),
		RepositoryURL:            plat.ManifestAttr("gcp-account", alias, "repositoryUrl"),
		RepositoryLocation:       plat.ManifestAttr("gcp-account", alias, "repositoryLocation"),
		plat:                     plat,
		name:                     alias,
	}
}

// OIDCProviderName returns the full GCP resource name of a linked OIDC provider by issuer ID (or "" when absent).
func (r *Account) OIDCProviderName(id string) pulumi.StringOutput {
	if r == nil {
		return pulumi.String("").ToStringOutput()
	}
	if out, ok := r.OIDCProviderNames[id]; ok {
		return out
	}
	return pulumi.String("").ToStringOutput()
}

// OIDCProviderName returns the full GCP resource name of a linked OIDC provider by issuer ID from the platform manifest.
func (r *AccountRef) OIDCProviderName(id string) pulumi.StringOutput {
	if r == nil || r.plat == nil || id == "" {
		return pulumi.String("").ToStringOutput()
	}
	key := id + "OidcProviderName"
	return r.plat.ManifestAttr("gcp-account", r.name, key, key)
}

// WIFBroker returns a core.IdentityBroker backed by this GCP Account's Workload Identity Pool and linked OIDC providers.
func (r *Account) WIFBroker(gcpProject ...pulumi.StringPtrInput) WIFBroker {
	providers := map[string]pulumi.StringInput{}
	for id, out := range r.OIDCProviderNames {
		providers[id] = out
	}
	proj := nonEmptyStrPtrOutput(r.GCPProject)
	if len(gcpProject) > 0 && gcpProject[0] != nil {
		proj = gcpProject[0].ToStringPtrOutput()
	}
	return WIFBroker{
		GCPProject: proj,
		PoolName:   r.WorkloadIdentityPoolName,
		Providers:  providers,
	}
}

// WIFBroker returns a core.IdentityBroker backed by this looked-up GCP AccountRef.
func (r *AccountRef) WIFBroker(sourceProviders ...string) WIFBroker {
	providers := map[string]pulumi.StringInput{}
	for _, id := range sourceProviders {
		providers[id] = r.OIDCProviderName(id)
	}
	return WIFBroker{
		Account:   r,
		Providers: providers,
	}
}

// Private helpers ------------------------------------------------------------

type gcpAccountData struct {
	local            *Account
	gcpProject       pulumi.StringOutput
	gcpProjectNumber pulumi.StringOutput
	orgID            pulumi.StringOutput
	billingAccount   pulumi.StringOutput
	baseDomain       pulumi.StringOutput
	poolName         pulumi.StringOutput
	repositoryID     pulumi.StringOutput
	repositoryURL    pulumi.StringOutput
	oidcProvider     func(id string) pulumi.StringOutput
}

func (a *Account) gcpAccountValues() gcpAccountData {
	if a == nil {
		return gcpAccountData{}
	}
	return gcpAccountData{
		local:            a,
		gcpProject:       a.GCPProject,
		gcpProjectNumber: a.GCPProjectNumber,
		orgID:            a.OrgID,
		billingAccount:   a.BillingAccount,
		baseDomain:       a.BaseDomain,
		poolName:         a.WorkloadIdentityPoolName,
		repositoryID:     a.RepositoryID,
		repositoryURL:    a.RepositoryURL,
		oidcProvider:     a.OIDCProviderName,
	}
}

func (r *AccountRef) gcpAccountValues() gcpAccountData {
	if r == nil {
		return gcpAccountData{}
	}
	return gcpAccountData{
		gcpProject:       r.GCPProject,
		gcpProjectNumber: r.GCPProjectNumber,
		orgID:            r.OrgID,
		billingAccount:   r.BillingAccount,
		baseDomain:       r.BaseDomain,
		poolName:         r.WorkloadIdentityPoolName,
		repositoryID:     r.RepositoryID,
		repositoryURL:    r.RepositoryURL,
		oidcProvider:     r.OIDCProviderName,
	}
}

var defaultAccountServices = []string{
	"run.googleapis.com",
	"artifactregistry.googleapis.com",
	"iam.googleapis.com",
	"iamcredentials.googleapis.com",
	"sts.googleapis.com",
	"storage.googleapis.com",
	"secretmanager.googleapis.com",
	"cloudkms.googleapis.com",
}

func ptrInputToStringOutput(in pulumi.StringPtrInput) pulumi.StringOutput {
	if in == nil {
		return pulumi.String("").ToStringOutput()
	}
	return in.ToStringPtrOutput().ApplyT(func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}).(pulumi.StringOutput)
}

func provisionGCPAccount(
	ctx *pulumi.Context,
	name, orgScope string,
	info core.AccountInfo,
	spec AccountArgs,
	res *Account,
) error {
	location := defaultStr(spec.Location, "us-central1")
	res.Location = pulumi.String(location).ToStringOutput()
	res.BaseDomain = pulumi.String(core.NormalizeDomain(spec.BaseDomain)).ToStringOutput()

	svcs, err := enableProjectServices(ctx, name, spec, res)
	if err != nil {
		return err
	}
	res.EnabledServices = svcs
	if err := createIdentityFederation(ctx, name, orgScope, spec, res); err != nil {
		return err
	}
	if err := createOptionalKeyRing(ctx, name, location, info, spec, res); err != nil {
		return err
	}
	if err := createOptionalBillingExportDataset(ctx, name, orgScope, info, spec, res); err != nil {
		return err
	}
	if err := createOptionalAccountBudgets(ctx, name, spec, res); err != nil {
		return err
	}
	if err := createOptionalAccountArtifactRegistry(ctx, name, orgScope, location, info, spec, res); err != nil {
		return err
	}
	return createOptionalAccountLB(ctx, name, orgScope, location, spec, res)
}

func enableProjectServices(ctx *pulumi.Context, name string, spec AccountArgs, parent pulumi.Resource) ([]*projects.Service, error) {
	list := resolveAccountServicesList(spec)
	out := make([]*projects.Service, 0, len(list))
	for _, api := range list {
		short := strings.TrimSuffix(api, ".googleapis.com")
		svc, err := projects.NewService(ctx, fmt.Sprintf("%s-api-%s", name, short), &projects.ServiceArgs{
			Project:                  spec.GCPProject,
			Service:                  pulumi.String(api),
			DisableOnDestroy:         pulumi.Bool(false),
			DisableDependentServices: pulumi.Bool(false),
		}, pulumi.Parent(parent))
		if err != nil {
			return nil, err
		}
		out = append(out, svc)
	}
	return out, nil
}

func resolveAccountServicesList(spec AccountArgs) []string {
	base := spec.Services
	if len(base) == 0 {
		base = defaultAccountServices
	}
	list := append([]string(nil), base...)
	if hasBillingExportDataset(spec) && !containsService(list, "bigquery.googleapis.com") {
		list = append(list, "bigquery.googleapis.com")
	}
	return list
}

func resolveAccountProjectNumber(ctx *pulumi.Context, spec AccountArgs) pulumi.StringOutput {
	if num := strings.TrimSpace(spec.GCPProjectNumber); num != "" { //nolint:staticcheck // Temporary compatibility shim (DIFF-453).
		return pulumi.String(num).ToStringOutput()
	}
	if spec.GCPProject == nil {
		return pulumi.String("").ToStringOutput()
	}
	return organizations.LookupProjectOutput(ctx, organizations.LookupProjectOutputArgs{
		ProjectId: spec.GCPProject,
	}).Number()
}

func accountBillingID(spec AccountArgs) string {
	if spec.Billing == nil {
		return ""
	}
	return strings.TrimSpace(spec.Billing.AccountID)
}

func hasBillingExportDataset(spec AccountArgs) bool {
	if spec.Billing == nil {
		return false
	}
	return strings.TrimSpace(spec.Billing.ExportDatasetID) != "" || strings.TrimSpace(spec.Billing.ImportExportDatasetID) != ""
}

func containsService(list []string, target string) bool {
	for _, api := range list {
		if normalizeGCPServiceName(api) == target {
			return true
		}
	}
	return false
}

func createIdentityFederation(
	ctx *pulumi.Context,
	name, orgScope string,
	spec AccountArgs,
	res *Account,
) error {
	rawPool := "ob-" + orgScope + "-pool"
	if spec.PoolSuffix != "" {
		rawPool = fmt.Sprintf("ob-%s-%s", orgScope, spec.PoolSuffix)
	}
	poolID := core.BoundedName(rawPool, 32)
	poolOpts := []pulumi.ResourceOption{pulumi.Parent(res)}
	if spec.ImportWorkloadIdentityPoolID != "" {
		poolOpts = append(poolOpts, pulumi.Import(pulumi.ID(spec.ImportWorkloadIdentityPoolID)))
	}
	pool, err := iam.NewWorkloadIdentityPool(ctx, name+"-wif-pool", &iam.WorkloadIdentityPoolArgs{
		Project:                spec.GCPProject,
		WorkloadIdentityPoolId: pulumi.String(poolID),
		DisplayName:            pulumi.String(core.BoundedName(orgScope+" OIDC Pool", 32)),
	}, poolOpts...)
	if err != nil {
		return err
	}
	res.WorkloadIdentityPool = pool
	res.WorkloadIdentityPoolName = pool.Name
	for _, src := range spec.Links {
		if err := attachLinkedOIDCProvider(ctx, name, spec.GCPProject, pool, src, res); err != nil {
			return err
		}
	}
	return nil
}

func attachLinkedOIDCProvider(
	ctx *pulumi.Context,
	name string,
	gcpProject pulumi.StringPtrInput,
	pool *iam.WorkloadIdentityPool,
	src core.OIDCProviderSource,
	res *Account,
) error {
	if src == nil {
		return nil
	}
	issuer, ok := src.OIDCIssuerSpec()
	if !ok {
		return nil
	}
	provID := issuer.ID
	if !strings.HasSuffix(provID, "-oidc") {
		provID += "-oidc"
	}
	prov, err := iam.NewWorkloadIdentityPoolProvider(ctx, name+"-"+provID, &iam.WorkloadIdentityPoolProviderArgs{
		Project:                        gcpProject,
		WorkloadIdentityPoolId:         pool.WorkloadIdentityPoolId,
		WorkloadIdentityPoolProviderId: pulumi.String(core.BoundedName(provID, 32)),
		DisplayName:                    pulumi.String(core.BoundedName(defaultStr(issuer.DisplayName, issuer.ID), 32)),
		AttributeCondition:             optionalCondition(issuer.AttributeCondition),
		AttributeMapping:               buildGCPAttributeMapping(issuer),
		Oidc: &iam.WorkloadIdentityPoolProviderOidcArgs{
			IssuerUri:        pulumi.String(issuer.IssuerURI),
			AllowedAudiences: toStringArrayOrNil(issuer.AllowedAudiences),
		},
	}, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.OIDCProviders[issuer.ID] = prov
	res.OIDCProviderNames[issuer.ID] = prov.Name
	return nil
}

func buildGCPAttributeMapping(issuer core.OIDCIssuer) pulumi.StringMap {
	mapping := pulumi.StringMap{
		"google.subject": pulumi.String(defaultStr(issuer.SubjectExpr, "assertion.sub")),
	}
	for claim, expr := range issuer.Claims {
		mapping["attribute."+claim] = pulumi.String(expr)
	}
	return mapping
}

func optionalCondition(cond string) pulumi.StringPtrInput {
	if strings.TrimSpace(cond) == "" {
		return nil
	}
	return pulumi.String(cond)
}

func createOptionalKeyRing(
	ctx *pulumi.Context,
	name, location string,
	info core.AccountInfo,
	spec AccountArgs,
	res *Account,
) error {
	if spec.SkipKeyRing {
		res.KeyRingID = pulumi.String("").ToStringOutput()
		return nil
	}
	ringName := core.BoundedName(info.CanonicalName+"-kr", 63)
	krOpts := []pulumi.ResourceOption{pulumi.Parent(res)}
	if spec.ImportKeyRingID != "" {
		krOpts = append(krOpts, pulumi.Import(pulumi.ID(spec.ImportKeyRingID)))
	}
	kr, err := kms.NewKeyRing(ctx, name+"-kr", &kms.KeyRingArgs{
		Project:  spec.GCPProject,
		Location: pulumi.String(location),
		Name:     pulumi.String(ringName),
	}, krOpts...)
	if err != nil {
		return err
	}
	res.KeyRing = kr
	res.KeyRingID = kr.ID().ToStringOutput()
	return nil
}

func createOptionalBillingExportDataset(
	ctx *pulumi.Context,
	name, orgScope string,
	info core.AccountInfo,
	spec AccountArgs,
	res *Account,
) error {
	if !hasBillingExportDataset(spec) {
		return nil
	}
	importID, inferredID := normalizeBillingExportImportID(spec.Billing.ImportExportDatasetID)
	datasetID := strings.TrimSpace(spec.Billing.ExportDatasetID)
	if datasetID == "" {
		datasetID = inferredID
	}
	dsOpts := []pulumi.ResourceOption{
		pulumi.Parent(res),
		pulumi.Protect(true),
		pulumi.RetainOnDelete(true),
		pulumi.DependsOn(accountServiceResources(res.EnabledServices)),
	}
	if importID != "" {
		dsOpts = append(dsOpts, pulumi.Import(pulumi.ID(importID)))
	}
	ds, err := bigquery.NewDataset(ctx, name+"-billing-export", &bigquery.DatasetArgs{
		Project:      spec.GCPProject,
		DatasetId:    pulumi.String(datasetID),
		Location:     pulumi.String(defaultStr(strings.TrimSpace(spec.Billing.ExportLocation), "US")),
		FriendlyName: pulumi.String(fmt.Sprintf("%s Cloud Billing Export", orgScope)),
		Description:  pulumi.String("OpenBase managed BigQuery dataset for Google Cloud Billing and GKE Cost Allocation export"),
		Labels:       core.GCPAccountLabels(info, spec.ExtraLabels),
	}, dsOpts...)
	if err != nil {
		return err
	}
	res.BillingExportDataset = ds
	res.BillingExportDatasetID = ds.DatasetId
	if billingAcc := accountBillingID(spec); billingAcc != "" {
		res.BillingExportSetupURL = pulumi.String(fmt.Sprintf("https://console.cloud.google.com/billing/%s/export", billingAcc)).ToStringOutput()
	}
	return nil
}

func normalizeBillingExportImportID(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if proj, ds, ok := strings.Cut(trimmed, ":"); ok {
		return fmt.Sprintf("projects/%s/datasets/%s", strings.TrimSpace(proj), strings.TrimSpace(ds)), strings.TrimSpace(ds)
	}
	if strings.HasPrefix(trimmed, "projects/") && strings.Contains(trimmed, "/datasets/") {
		parts := strings.Split(trimmed, "/datasets/")
		return trimmed, strings.TrimSpace(parts[len(parts)-1])
	}
	if proj, ds, ok := strings.Cut(trimmed, "/"); ok {
		return fmt.Sprintf("projects/%s/datasets/%s", strings.TrimSpace(proj), strings.TrimSpace(ds)), strings.TrimSpace(ds)
	}
	return trimmed, trimmed
}

func accountServiceResources(svcs []*projects.Service) []pulumi.Resource {
	deps := make([]pulumi.Resource, 0, len(svcs))
	for _, svc := range svcs {
		deps = append(deps, svc)
	}
	return deps
}

func createOptionalAccountArtifactRegistry(
	ctx *pulumi.Context,
	name, orgScope, defaultLocation string,
	info core.AccountInfo,
	spec AccountArgs,
	res *Account,
) error {
	if spec.ArtifactRegistry == nil {
		return nil
	}
	cfg := *spec.ArtifactRegistry
	arLoc := defaultStr(strings.TrimSpace(cfg.Location), defaultLocation)
	importPath, importedRepoID := normalizeArtifactRegistryImportID(cfg.ImportRepositoryID)
	repoID := defaultStr(strings.TrimSpace(cfg.RepositoryID), defaultStr(importedRepoID, core.BoundedName(orgScope+"-docker-registry", 63)))
	desc := defaultStr(strings.TrimSpace(cfg.Description), fmt.Sprintf("Shared Docker Artifact Registry for %s projects", orgScope))

	repoOpts := []pulumi.ResourceOption{
		pulumi.Parent(res),
		pulumi.DependsOn(accountServiceResources(res.EnabledServices)),
		pulumi.Protect(true),
		pulumi.RetainOnDelete(true),
	}
	if importPath != "" {
		repoOpts = append(repoOpts,
			pulumi.Import(resolveArtifactRegistryImportID(importPath, arLoc, spec.GCPProject)),
			pulumi.IgnoreChanges([]string{"labels", "description", "cleanupPolicyDryRun", "dockerConfig"}),
		)
	}
	repo, err := artifactregistry.NewRepository(ctx, name+"-ar", &artifactregistry.RepositoryArgs{
		Project:      spec.GCPProject,
		Location:     pulumi.String(arLoc),
		RepositoryId: pulumi.String(repoID),
		Format:       pulumi.String("DOCKER"),
		Description:  pulumi.String(desc),
		Labels:       core.GCPAccountLabels(info, spec.ExtraLabels),
	}, repoOpts...)
	if err != nil {
		return err
	}
	res.ArtifactRegistry = repo
	res.RepositoryID = repo.RepositoryId
	res.RepositoryLocation = pulumi.String(arLoc).ToStringOutput()
	res.RepositoryURL = pulumi.Sprintf("%s-docker.pkg.dev/%s/%s", arLoc, repo.Project, repo.RepositoryId)
	return nil
}

func normalizeArtifactRegistryImportID(raw string) (string, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ""
	}
	if strings.Contains(trimmed, "/repositories/") {
		parts := strings.Split(trimmed, "/repositories/")
		return trimmed, strings.TrimSpace(parts[len(parts)-1])
	}
	return trimmed, trimmed
}

func resolveArtifactRegistryImportID(importPath, location string, gcpProject pulumi.StringPtrInput) pulumi.IDInput {
	if strings.HasPrefix(importPath, "projects/") || gcpProject == nil {
		return pulumi.ID(importPath)
	}
	return gcpProject.ToStringPtrOutput().ApplyT(func(p *string) pulumi.ID {
		if p == nil || strings.TrimSpace(*p) == "" {
			return pulumi.ID(importPath)
		}
		return pulumi.ID(fmt.Sprintf("projects/%s/locations/%s/repositories/%s", strings.TrimSpace(*p), location, importPath))
	}).(pulumi.IDOutput)
}

func createOptionalAccountLB(
	ctx *pulumi.Context,
	name, orgScope, location string,
	spec AccountArgs,
	res *Account,
) error {
	if !spec.EnableLoadBalancer || core.NormalizeDomain(spec.BaseDomain) == "" {
		return nil
	}
	lb, err := NewCloudLoadBalancer(ctx, name+"-lb", &CloudLoadBalancerArgs{
		ProjectName: orgScope,
		Environment: string(core.EnvShared),
		GCPProject:  spec.GCPProject,
		Location:    location,
		BaseDomain:  spec.BaseDomain,
		ExtraLabels: spec.ExtraLabels,
	}, pulumi.Parent(res))
	if err != nil {
		return err
	}
	res.LoadBalancer = lb
	return nil
}

func buildGCPAccountLink(info core.AccountInfo, spec AccountArgs, res *Account) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"gcpProject":               res.GCPProject,
		"gcpProjectNumber":         res.GCPProjectNumber,
		"orgId":                    res.OrgID,
		"billingAccount":           res.BillingAccount,
		"billingExportDatasetId":   res.BillingExportDatasetID,
		"billingExportSetupUrl":    res.BillingExportSetupURL,
		"location":                 res.Location,
		"baseDomain":               res.BaseDomain,
		"workloadIdentityPoolName": res.WorkloadIdentityPoolName,
		"keyRingId":                res.KeyRingID,
		"repositoryId":             res.RepositoryID,
		"repositoryUrl":            res.RepositoryURL,
		"repositoryLocation":       res.RepositoryLocation,
	}
	exports := collectGCPAccountExports(spec, res)
	for id, provName := range res.OIDCProviderNames {
		key := id + "OidcProviderName"
		attrs[key] = provName
		exports[key] = provName
	}
	return core.LinkDescriptor{
		Name:         info.Name,
		Kind:         info.Kind,
		Attributes:   attrs,
		StackExports: exports,
	}
}

func collectGCPAccountExports(spec AccountArgs, res *Account) map[string]pulumi.Input {
	exports := map[string]pulumi.Input{
		"location":                 res.Location,
		"gcpBaseDomain":            res.BaseDomain,
		"workloadIdentityPoolName": res.WorkloadIdentityPoolName,
		"keyRingId":                res.KeyRingID,
		"repositoryId":             res.RepositoryID,
		"repositoryUrl":            res.RepositoryURL,
		"repositoryLocation":       res.RepositoryLocation,
	}
	if spec.GCPProject != nil {
		exports["gcpProject"] = spec.GCPProject
		exports["gcpProjectNumber"] = res.GCPProjectNumber
	} else if spec.GCPProjectNumber != "" { //nolint:staticcheck // Temporary compatibility shim (DIFF-453).
		exports["gcpProjectNumber"] = res.GCPProjectNumber
	}
	if strings.TrimSpace(spec.OrgID) != "" {
		exports["orgId"] = res.OrgID
	}
	if accountBillingID(spec) != "" {
		exports["billingAccount"] = res.BillingAccount
	}
	if res.BillingExportDataset != nil {
		exports["billingExportDatasetId"] = res.BillingExportDatasetID
		if accountBillingID(spec) != "" {
			exports["billingExportSetupUrl"] = res.BillingExportSetupURL
		}
	}
	if res.ArtifactRegistry != nil {
		exports["artifactRegistryId"] = res.RepositoryID
		exports["artifactRegistryUrl"] = res.RepositoryURL
		exports["artifactRegistryLocation"] = res.RepositoryLocation
	}
	if res.LoadBalancer != nil {
		exports["loadBalancerIp"] = res.LoadBalancer.IPAddress
		exports["dnsAuthRecordName"] = res.LoadBalancer.DnsAuthRecordName
		exports["dnsAuthRecordData"] = res.LoadBalancer.DnsAuthRecordData
	}
	return exports
}

func registerAccountOutputs(ctx *pulumi.Context, spec AccountArgs, res *Account) error {
	outs := pulumi.Map{
		"gcpProjectNumber":         res.GCPProjectNumber,
		"orgId":                    res.OrgID,
		"billingAccount":           res.BillingAccount,
		"billingExportDatasetId":   res.BillingExportDatasetID,
		"billingExportSetupUrl":    res.BillingExportSetupURL,
		"location":                 res.Location,
		"baseDomain":               res.BaseDomain,
		"gcpBaseDomain":            res.BaseDomain,
		"workloadIdentityPoolName": res.WorkloadIdentityPoolName,
		"keyRingId":                res.KeyRingID,
		"repositoryId":             res.RepositoryID,
		"repositoryUrl":            res.RepositoryURL,
		"repositoryLocation":       res.RepositoryLocation,
	}
	for id, provName := range res.OIDCProviderNames {
		outs[id+"OidcProviderName"] = provName
	}
	if spec.GCPProject != nil {
		outs["gcpProject"] = spec.GCPProject
	}
	if res.LoadBalancer != nil {
		outs["loadBalancerIp"] = res.LoadBalancer.IPAddress
		outs["dnsAuthRecordName"] = res.LoadBalancer.DnsAuthRecordName
		outs["dnsAuthRecordData"] = res.LoadBalancer.DnsAuthRecordData
	}
	return ctx.RegisterResourceOutputs(res, outs)
}

func defaultStr(val, fallback string) string {
	if val != "" {
		return val
	}
	return fallback
}
