// Package gcp provides OpenBase Pulumi components for Google Cloud Platform across Account, Project, CloudLoadBalancer, CloudRunService, and Bucket tiers.
package gcp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	gcppkg "github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp"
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

	// ErrBillingAccountRequired reports Budgets or Billing IAM members configured on gcp.Account without Billing.AccountID.
	ErrBillingAccountRequired = errors.New("gcp: Billing.AccountID is required when Budgets or Billing IAM members are configured")
	// ErrInvalidBudgetAmount reports a non-positive MonthlyUSD value on a BudgetSpec.
	ErrInvalidBudgetAmount = errors.New("gcp: BudgetSpec MonthlyUSD must be greater than zero")
)

// AccountInput is satisfied by in-memory *Account handles and cross-stack *AccountRef lookups.
type AccountInput interface {
	gcpAccountValues() gcpAccountData
}

// BillingConfig configures GCP Cloud Billing linkage, optional billing account IAM bindings, and optional BigQuery billing export dataset management on gcp.Account.
type BillingConfig struct {
	// AccountID is the GCP billing account ID (e.g. "012DEE-8FDFF0-2C02F1") inherited by managed per-product gcp.Project stacks. When set, gcp.Account automatically enables cloudbilling.googleapis.com on the platform project.
	AccountID string
	// UserMembers lists GCP IAM principals granted roles/billing.user on AccountID (e.g. "serviceAccount:github-actions@devops-466002.iam.gserviceaccount.com" or a bare "*.gserviceaccount.com" email) so CI can associate managed product projects with the billing account.
	UserMembers []string
	// ViewerMembers lists GCP IAM principals granted roles/billing.viewer on AccountID (e.g. "serviceAccount:github-actions@devops-466002.iam.gserviceaccount.com" or a bare "*.gserviceaccount.com" email) so CI can inspect billing linkage during refresh and preview.
	ViewerMembers []string
	// ExportDatasetID optionally creates or adopts a protected BigQuery dataset (e.g. "billing_export") for Cloud Billing and GKE Cost Allocation export.
	ExportDatasetID string
	// ExportLocation optionally sets the BigQuery dataset location for ExportDatasetID (defaults to "US").
	ExportLocation string
	// ImportExportDatasetID optionally adopts an existing BigQuery dataset (e.g. "devops-466002:billing_export" or "projects/devops-466002/datasets/billing_export") via pulumi.Import.
	ImportExportDatasetID string
}

// BudgetSpec configures a monthly Google Cloud Billing budget alert scoped to a single GCP project.
type BudgetSpec struct {
	// Name optionally overrides the Pulumi logical resource name (defaults to "<account>-budget-<ProjectID>").
	Name string
	// ProjectID sets the GCP project ID whose spend is monitored (defaults to the Account's GCPProject).
	ProjectID string
	// DisplayName sets the budget display name in Google Cloud Billing (defaults to ProjectID).
	DisplayName string
	// MonthlyUSD sets the monthly USD budget limit (must be > 0).
	MonthlyUSD int
	// Thresholds overrides the default CURRENT_SPEND alert percentages (defaults to 0.5, 0.8, 1.0).
	Thresholds []float64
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

// AccountArgs configures account-level GCP prerequisites (APIs, Workload Identity Pool, linked OIDC issuers, KMS, optional billing export/budgets, shared Artifact Registry, and wildcard Load Balancer).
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

// Account holds account-level enabled GCP APIs, Workload Identity Pool, linked OIDC providers, KMS KeyRing, optional billing resources, Artifact Registry, and LoadBalancer.
type Account struct {
	pulumi.ResourceState
	core.AccountMeta

	EnabledServices      []*projects.Service
	WorkloadIdentityPool *iam.WorkloadIdentityPool
	OIDCProviders        map[string]*iam.WorkloadIdentityPoolProvider
	OIDCProviderNames    map[string]pulumi.StringOutput
	KeyRing              *kms.KeyRing
	// BillingIAMMembers lists the optional Cloud Billing account IAM bindings provisioned from Billing.UserMembers and Billing.ViewerMembers.
	BillingIAMMembers []*billing.AccountIamMember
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
	spec, name, orgScope, location, err := prepareAccountSpec(ctx, name, args)
	if err != nil {
		return nil, err
	}
	res := initAccountState(ctx, spec, location)
	info, err := core.InitAccount(ctx, "openbase:gcp:Account", "gcp-account", res, &res.AccountMeta, core.AccountSpec{
		Name: name,
		Org:  orgScope,
	}, opts...)
	if err != nil {
		return nil, err
	}
	parent := pulumi.Parent(res)

	// 1. Account-level GCP service APIs (plus cloudbilling/bigquery/billingbudgets when Billing features are configured).
	if err := enableAccountServices(ctx, name, spec, res); err != nil {
		return nil, err
	}
	svcDeps := pulumi.DependsOn(accountServiceResources(res.EnabledServices))

	// 2. Workload Identity Pool and linked OIDC federation providers.
	pool, err := iam.NewWorkloadIdentityPool(ctx, name+"-wif-pool", &iam.WorkloadIdentityPoolArgs{
		Project:                spec.GCPProject,
		WorkloadIdentityPoolId: pulumi.String(resolveAccountPoolID(orgScope, spec.PoolSuffix)),
		DisplayName:            pulumi.String(core.BoundedName(orgScope+" OIDC Pool", 32)),
	}, withOptionalImport(spec.ImportWorkloadIdentityPoolID, parent)...)
	if err != nil {
		return nil, err
	}
	res.WorkloadIdentityPool = pool
	res.WorkloadIdentityPoolName = pool.Name
	if err := attachAccountOIDCProviders(ctx, name, spec, pool, res); err != nil {
		return nil, err
	}

	// 3. Optional account KMS KeyRing.
	if !spec.SkipKeyRing {
		kr, err := kms.NewKeyRing(ctx, name+"-kr", &kms.KeyRingArgs{
			Project:  spec.GCPProject,
			Location: pulumi.String(location),
			Name:     pulumi.String(core.BoundedName(info.CanonicalName+"-kr", 63)),
		}, withOptionalImport(spec.ImportKeyRingID, parent)...)
		if err != nil {
			return nil, err
		}
		res.KeyRing = kr
		res.KeyRingID = kr.ID().ToStringOutput()
	}

	// 4. Optional Cloud Billing account IAM bindings (roles/billing.user and roles/billing.viewer).
	billingAccountID := accountBillingID(spec)
	if err := attachAccountBillingIAM(ctx, name, billingAccountID, spec, parent, svcDeps, res); err != nil {
		return nil, err
	}

	// 5. Optional protected BigQuery Cloud Billing export dataset.
	if hasBillingExportDataset(spec) {
		dsCfg := resolveBillingExportConfig(spec)
		ds, err := bigquery.NewDataset(ctx, name+"-billing-export", &bigquery.DatasetArgs{
			Project:      spec.GCPProject,
			DatasetId:    pulumi.String(dsCfg.datasetID),
			Location:     pulumi.String(dsCfg.location),
			FriendlyName: pulumi.String(fmt.Sprintf("%s Cloud Billing Export", orgScope)),
			Description:  pulumi.String("OpenBase managed BigQuery dataset for Google Cloud Billing and GKE Cost Allocation export"),
			Labels:       core.GCPAccountLabels(info, spec.ExtraLabels),
		}, withOptionalImport(dsCfg.importID, parent, pulumi.Protect(true), pulumi.RetainOnDelete(true), svcDeps)...)
		if err != nil {
			return nil, err
		}
		res.BillingExportDataset = ds
		res.BillingExportDatasetID = ds.DatasetId
		res.BillingExportSetupURL = billingExportSetupURL(billingAccountID)
	}

	// 6. Optional monthly Google Cloud Billing alert budgets (via explicit quota-project GCP provider).
	if err := provisionAccountBudgets(ctx, name, billingAccountID, spec, parent, svcDeps, res); err != nil {
		return nil, err
	}

	// 7. Optional protected shared Docker Artifact Registry repository and wildcard Cloud Load Balancer.
	if err := provisionOptionalAccountRegistryAndLB(ctx, name, orgScope, location, info, spec, parent, svcDeps, res); err != nil {
		return nil, err
	}

	res.PublishLink(ctx, buildGCPAccountLink(info, spec, res))
	return res, registerAccountOutputs(ctx, spec, res)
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

var defaultBudgetThresholds = []float64{0.5, 0.8, 1.0}

func prepareAccountSpec(ctx *pulumi.Context, name string, args *AccountArgs) (AccountArgs, string, string, string, error) {
	if args == nil {
		args = &AccountArgs{}
	}
	spec := *args
	if (len(spec.Budgets) > 0 || hasBillingIAMMembers(spec)) && accountBillingID(spec) == "" {
		return AccountArgs{}, "", "", "", ErrBillingAccountRequired
	}
	for _, b := range spec.Budgets {
		if b.MonthlyUSD <= 0 {
			return AccountArgs{}, "", "", "", fmt.Errorf("%w: project %q has MonthlyUSD=%d", ErrInvalidBudgetAmount, b.ProjectID, b.MonthlyUSD)
		}
	}
	name = defaultStr(name, "gcp")
	orgScope := core.OrgScope(spec.Org, ctx.Organization())
	location := defaultStr(spec.Location, "us-central1")
	return spec, name, orgScope, location, nil
}

func initAccountState(ctx *pulumi.Context, spec AccountArgs, location string) *Account {
	empty := pulumi.String("").ToStringOutput()
	return &Account{
		OIDCProviders:          map[string]*iam.WorkloadIdentityPoolProvider{},
		OIDCProviderNames:      map[string]pulumi.StringOutput{},
		GCPProject:             ptrInputToStringOutput(spec.GCPProject),
		GCPProjectNumber:       resolveAccountProjectNumber(ctx, spec),
		OrgID:                  pulumi.String(strings.TrimSpace(spec.OrgID)).ToStringOutput(),
		BillingAccount:         pulumi.String(accountBillingID(spec)).ToStringOutput(),
		BillingExportDatasetID: empty,
		BillingExportSetupURL:  empty,
		BaseDomain:             pulumi.String(core.NormalizeDomain(spec.BaseDomain)).ToStringOutput(),
		Location:               pulumi.String(location).ToStringOutput(),
		KeyRingID:              empty,
		RepositoryID:           empty,
		RepositoryURL:          empty,
		RepositoryLocation:     empty,
	}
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

func enableAccountServices(ctx *pulumi.Context, name string, spec AccountArgs, res *Account) error {
	parent := pulumi.Parent(res)
	for _, api := range resolveAccountServicesList(spec) {
		short := strings.TrimSuffix(api, ".googleapis.com")
		svc, err := projects.NewService(ctx, fmt.Sprintf("%s-api-%s", name, short), &projects.ServiceArgs{
			Project:                  spec.GCPProject,
			Service:                  pulumi.String(api),
			DisableOnDestroy:         pulumi.Bool(false),
			DisableDependentServices: pulumi.Bool(false),
		}, parent)
		if err != nil {
			return err
		}
		res.EnabledServices = append(res.EnabledServices, svc)
	}
	return nil
}

func attachAccountOIDCProviders(ctx *pulumi.Context, name string, spec AccountArgs, pool *iam.WorkloadIdentityPool, res *Account) error {
	parent := pulumi.Parent(res)
	for _, issuer := range collectAccountOIDCIssuers(spec.Links) {
		provID := normalizeOIDCProviderID(issuer.ID)
		prov, err := iam.NewWorkloadIdentityPoolProvider(ctx, name+"-"+provID, &iam.WorkloadIdentityPoolProviderArgs{
			Project:                        spec.GCPProject,
			WorkloadIdentityPoolId:         pool.WorkloadIdentityPoolId,
			WorkloadIdentityPoolProviderId: pulumi.String(core.BoundedName(provID, 32)),
			DisplayName:                    pulumi.String(core.BoundedName(defaultStr(issuer.DisplayName, issuer.ID), 32)),
			AttributeCondition:             optionalCondition(issuer.AttributeCondition),
			AttributeMapping:               buildGCPAttributeMapping(issuer),
			Oidc: &iam.WorkloadIdentityPoolProviderOidcArgs{
				IssuerUri:        pulumi.String(issuer.IssuerURI),
				AllowedAudiences: toStringArrayOrNil(issuer.AllowedAudiences),
			},
		}, parent)
		if err != nil {
			return err
		}
		res.OIDCProviders[issuer.ID] = prov
		res.OIDCProviderNames[issuer.ID] = prov.Name
	}
	return nil
}

func attachAccountBillingIAM(
	ctx *pulumi.Context,
	name, billingAccountID string,
	spec AccountArgs,
	parent, svcDeps pulumi.ResourceOption,
	res *Account,
) error {
	for _, binding := range collectBillingIAMBindings(name, spec) {
		iamMem, err := billing.NewAccountIamMember(ctx, binding.logicalName, &billing.AccountIamMemberArgs{
			BillingAccountId: pulumi.String(billingAccountID),
			Role:             pulumi.String(binding.role),
			Member:           pulumi.String(binding.member),
		}, parent, svcDeps)
		if err != nil {
			return err
		}
		res.BillingIAMMembers = append(res.BillingIAMMembers, iamMem)
	}
	return nil
}

func provisionAccountBudgets(
	ctx *pulumi.Context,
	name, billingAccountID string,
	spec AccountArgs,
	parent, svcDeps pulumi.ResourceOption,
	res *Account,
) error {
	if len(spec.Budgets) == 0 {
		return nil
	}
	// Billing Budgets API requires an explicit quota/billing project header so local ADC quota defaults never trigger USER_PROJECT_DENIED.
	billingProv, err := gcppkg.NewProvider(ctx, name+"-billing-budgets-provider", &gcppkg.ProviderArgs{
		Project:             spec.GCPProject,
		BillingProject:      spec.GCPProject,
		UserProjectOverride: pulumi.Bool(true),
	}, parent)
	if err != nil {
		return err
	}
	for idx, b := range spec.Budgets {
		projID := strings.TrimSpace(b.ProjectID)
		logicalName := resolveBudgetLogicalName(name, idx, b, projID)
		displayName := defaultStr(strings.TrimSpace(b.DisplayName), defaultStr(projID, logicalName))
		// Omit AllUpdatesRule so Google Cloud Billing sends alerts to Billing Account Admins/Users by default without requiring a Pub/Sub topic or Monitoring channel.
		budget, err := billing.NewBudget(ctx, logicalName, &billing.BudgetArgs{
			BillingAccount: pulumi.String(billingAccountID),
			DisplayName:    pulumi.String(displayName),
			BudgetFilter: &billing.BudgetBudgetFilterArgs{
				CalendarPeriod: pulumi.String("MONTH"),
				Projects:       pulumi.StringArray{pulumi.Sprintf("projects/%s", resolveBudgetProjectNumber(ctx, projID, spec, res))},
			},
			Amount: &billing.BudgetAmountArgs{
				SpecifiedAmount: &billing.BudgetAmountSpecifiedAmountArgs{
					CurrencyCode: pulumi.String("USD"),
					Units:        pulumi.String(strconv.Itoa(b.MonthlyUSD)),
				},
			},
			ThresholdRules: buildBudgetThresholdRules(b.Thresholds),
		}, parent, pulumi.Provider(billingProv), svcDeps)
		if err != nil {
			return err
		}
		res.Budgets = append(res.Budgets, budget)
	}
	return nil
}

func provisionOptionalAccountRegistryAndLB(
	ctx *pulumi.Context,
	name, orgScope, location string,
	info core.AccountInfo,
	spec AccountArgs,
	parent, svcDeps pulumi.ResourceOption,
	res *Account,
) error {
	if spec.ArtifactRegistry != nil {
		arCfg := resolveAccountArtifactRegistryConfig(orgScope, location, spec)
		repo, err := artifactregistry.NewRepository(ctx, name+"-ar", &artifactregistry.RepositoryArgs{
			Project:      spec.GCPProject,
			Location:     pulumi.String(arCfg.location),
			RepositoryId: pulumi.String(arCfg.repoID),
			Format:       pulumi.String("DOCKER"),
			Description:  pulumi.String(arCfg.description),
			Labels:       core.GCPAccountLabels(info, spec.ExtraLabels),
		}, buildAccountArtifactRegistryOpts(arCfg, spec.GCPProject, parent, svcDeps)...)
		if err != nil {
			return err
		}
		res.ArtifactRegistry = repo
		res.RepositoryID = repo.RepositoryId
		res.RepositoryLocation = pulumi.String(arCfg.location).ToStringOutput()
		res.RepositoryURL = pulumi.Sprintf("%s-docker.pkg.dev/%s/%s", arCfg.location, repo.Project, repo.RepositoryId)
	}
	if hasAccountLoadBalancer(spec) {
		lb, err := NewCloudLoadBalancer(ctx, name+"-lb", &CloudLoadBalancerArgs{
			ProjectName: orgScope,
			Environment: string(core.EnvShared),
			GCPProject:  spec.GCPProject,
			Location:    location,
			BaseDomain:  spec.BaseDomain,
			ExtraLabels: spec.ExtraLabels,
		}, parent)
		if err != nil {
			return err
		}
		res.LoadBalancer = lb
	}
	return nil
}

func resolveAccountServicesList(spec AccountArgs) []string {
	base := spec.Services
	if len(base) == 0 {
		base = defaultAccountServices
	}
	list := append([]string(nil), base...)
	if accountBillingID(spec) != "" && !containsService(list, "cloudbilling.googleapis.com") {
		list = append(list, "cloudbilling.googleapis.com")
	}
	if hasBillingExportDataset(spec) && !containsService(list, "bigquery.googleapis.com") {
		list = append(list, "bigquery.googleapis.com")
	}
	if len(spec.Budgets) > 0 && !containsService(list, "billingbudgets.googleapis.com") {
		list = append(list, "billingbudgets.googleapis.com")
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

type billingIAMBinding struct {
	logicalName string
	role        string
	member      string
}

func hasBillingIAMMembers(spec AccountArgs) bool {
	if spec.Billing == nil {
		return false
	}
	return len(normalizeBillingIAMMembers(spec.Billing.UserMembers)) > 0 ||
		len(normalizeBillingIAMMembers(spec.Billing.ViewerMembers)) > 0
}

func collectBillingIAMBindings(accountName string, spec AccountArgs) []billingIAMBinding {
	if spec.Billing == nil {
		return nil
	}
	users := normalizeBillingIAMMembers(spec.Billing.UserMembers)
	viewers := normalizeBillingIAMMembers(spec.Billing.ViewerMembers)
	bindings := make([]billingIAMBinding, 0, len(users)+len(viewers))
	for idx, member := range users {
		bindings = append(bindings, billingIAMBinding{
			logicalName: fmt.Sprintf("%s-billing-user-%d", accountName, idx),
			role:        "roles/billing.user",
			member:      member,
		})
	}
	for idx, member := range viewers {
		bindings = append(bindings, billingIAMBinding{
			logicalName: fmt.Sprintf("%s-billing-viewer-%d", accountName, idx),
			role:        "roles/billing.viewer",
			member:      member,
		})
	}
	return bindings
}

func normalizeBillingIAMMembers(members []string) []string {
	out := make([]string, 0, len(members))
	seen := make(map[string]struct{}, len(members))
	for _, raw := range members {
		normalized := normalizeBillingIAMMember(raw)
		if normalized == "" {
			continue
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func normalizeBillingIAMMember(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if !strings.Contains(trimmed, ":") && strings.HasSuffix(trimmed, ".gserviceaccount.com") {
		return "serviceAccount:" + trimmed
	}
	return trimmed
}

func hasAccountLoadBalancer(spec AccountArgs) bool {
	return spec.EnableLoadBalancer && core.NormalizeDomain(spec.BaseDomain) != ""
}

func containsService(list []string, target string) bool {
	for _, api := range list {
		if normalizeGCPServiceName(api) == target {
			return true
		}
	}
	return false
}

func resolveAccountPoolID(orgScope, poolSuffix string) string {
	raw := "ob-" + orgScope + "-pool"
	if poolSuffix != "" {
		raw = fmt.Sprintf("ob-%s-%s", orgScope, poolSuffix)
	}
	return core.BoundedName(raw, 32)
}

func collectAccountOIDCIssuers(links []core.OIDCProviderSource) []core.OIDCIssuer {
	issuers := make([]core.OIDCIssuer, 0, len(links))
	for _, src := range links {
		if src == nil {
			continue
		}
		if issuer, ok := src.OIDCIssuerSpec(); ok {
			issuers = append(issuers, issuer)
		}
	}
	return issuers
}

func normalizeOIDCProviderID(id string) string {
	if !strings.HasSuffix(id, "-oidc") {
		return id + "-oidc"
	}
	return id
}

func withOptionalImport(importID string, base ...pulumi.ResourceOption) []pulumi.ResourceOption {
	opts := append([]pulumi.ResourceOption(nil), base...)
	if importID != "" {
		opts = append(opts, pulumi.Import(pulumi.ID(importID)))
	}
	return opts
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

type billingExportConfig struct {
	datasetID string
	location  string
	importID  string
}

func resolveBillingExportConfig(spec AccountArgs) billingExportConfig {
	importID, inferredID := normalizeBillingExportImportID(spec.Billing.ImportExportDatasetID)
	datasetID := defaultStr(strings.TrimSpace(spec.Billing.ExportDatasetID), inferredID)
	return billingExportConfig{
		datasetID: datasetID,
		location:  defaultStr(strings.TrimSpace(spec.Billing.ExportLocation), "US"),
		importID:  importID,
	}
}

func billingExportSetupURL(billingAccountID string) pulumi.StringOutput {
	if billingAccountID == "" {
		return pulumi.String("").ToStringOutput()
	}
	return pulumi.String(fmt.Sprintf("https://console.cloud.google.com/billing/%s/export", billingAccountID)).ToStringOutput()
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

func resolveBudgetProjectNumber(
	ctx *pulumi.Context,
	projID string,
	spec AccountArgs,
	res *Account,
) pulumi.StringOutput {
	if projID == "" {
		return res.GCPProjectNumber
	}
	if staticAccProj, ok := staticStringPtrValue(spec.GCPProject); ok && staticAccProj == projID {
		return res.GCPProjectNumber
	}
	return organizations.LookupProjectOutput(ctx, organizations.LookupProjectOutputArgs{
		ProjectId: pulumi.String(projID),
	}).Number()
}

func resolveBudgetLogicalName(accountName string, idx int, b BudgetSpec, projID string) string {
	if n := strings.TrimSpace(b.Name); n != "" {
		return n
	}
	if projID != "" {
		return core.BoundedName(accountName+"-budget-"+projID, 63)
	}
	return fmt.Sprintf("%s-budget-%d", accountName, idx)
}

func buildBudgetThresholdRules(thresholds []float64) billing.BudgetThresholdRuleArray {
	list := thresholds
	if len(list) == 0 {
		list = defaultBudgetThresholds
	}
	rules := make(billing.BudgetThresholdRuleArray, 0, len(list))
	for _, pct := range list {
		rules = append(rules, &billing.BudgetThresholdRuleArgs{
			ThresholdPercent: pulumi.Float64(pct),
			SpendBasis:       pulumi.String("CURRENT_SPEND"),
		})
	}
	return rules
}

type accountArtifactRegistryConfig struct {
	repoID      string
	location    string
	description string
	importPath  string
}

func resolveAccountArtifactRegistryConfig(orgScope, defaultLocation string, spec AccountArgs) accountArtifactRegistryConfig {
	cfg := *spec.ArtifactRegistry
	arLoc := defaultStr(strings.TrimSpace(cfg.Location), defaultLocation)
	importPath, importedRepoID := normalizeArtifactRegistryImportID(cfg.ImportRepositoryID)
	repoID := defaultStr(strings.TrimSpace(cfg.RepositoryID), defaultStr(importedRepoID, core.BoundedName(orgScope+"-docker-registry", 63)))
	desc := defaultStr(strings.TrimSpace(cfg.Description), fmt.Sprintf("Shared Docker Artifact Registry for %s projects", orgScope))
	return accountArtifactRegistryConfig{
		repoID:      repoID,
		location:    arLoc,
		description: desc,
		importPath:  importPath,
	}
}

func buildAccountArtifactRegistryOpts(
	cfg accountArtifactRegistryConfig,
	gcpProject pulumi.StringPtrInput,
	parent, svcDeps pulumi.ResourceOption,
) []pulumi.ResourceOption {
	opts := []pulumi.ResourceOption{
		parent,
		svcDeps,
		pulumi.Protect(true),
		pulumi.RetainOnDelete(true),
	}
	if cfg.importPath != "" {
		opts = append(opts,
			pulumi.Import(resolveArtifactRegistryImportID(cfg.importPath, cfg.location, gcpProject)),
			pulumi.IgnoreChanges([]string{"labels", "description", "cleanupPolicyDryRun", "dockerConfig"}),
		)
	}
	return opts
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
