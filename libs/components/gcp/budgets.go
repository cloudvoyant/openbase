package gcp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	gcppkg "github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/billing"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/organizations"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/projects"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	// ErrBillingAccountRequired reports Budgets configured on gcp.Account without Billing.AccountID.
	ErrBillingAccountRequired = errors.New("gcp: Billing.AccountID is required when Budgets are configured")
	// ErrInvalidBudgetAmount reports a non-positive MonthlyUSD value on a BudgetSpec.
	ErrInvalidBudgetAmount = errors.New("gcp: BudgetSpec MonthlyUSD must be greater than zero")
)

// BudgetSpec configures a monthly Google Cloud Billing budget alert scoped to a single GCP project.
type BudgetSpec struct {
	// Name optionally overrides the Pulumi logical resource name (defaults to "budget-" + ProjectID).
	Name string
	// ProjectID sets the GCP project ID whose spend is monitored (defaults to the Account's GCPProject).
	ProjectID string
	// DisplayName sets the budget display name in Google Cloud Billing (defaults to ProjectID).
	DisplayName string
	// MonthlyUSD sets the monthly USD budget limit (must be > 0).
	MonthlyUSD int
	// Thresholds overrides the default CURRENT_SPEND alert percentages (defaults to 0.5, 0.8, 1.0).
	Thresholds []float64
	// LegacyTopLevelAlias optionally preserves a pre-existing top-level (parent=Stack) Pulumi resource name during migration.
	LegacyTopLevelAlias string
}

// Private helpers ------------------------------------------------------------

var defaultBudgetThresholds = []float64{0.5, 0.8, 1.0}

func createOptionalAccountBudgets(
	ctx *pulumi.Context,
	name string,
	spec AccountArgs,
	res *Account,
) error {
	if len(spec.Budgets) == 0 {
		return nil
	}
	billingAccountID := accountBillingID(spec)
	if billingAccountID == "" {
		return ErrBillingAccountRequired
	}
	for _, b := range spec.Budgets {
		if b.MonthlyUSD <= 0 {
			return fmt.Errorf("%w: project %q has MonthlyUSD=%d", ErrInvalidBudgetAmount, b.ProjectID, b.MonthlyUSD)
		}
	}

	hasLegacy := hasAnyLegacyBudgetAlias(spec.Budgets)
	budgetAPI, err := ensureBillingBudgetsAPI(ctx, name, spec, hasLegacy, res)
	if err != nil {
		return err
	}
	billingProv, err := createBillingBudgetsProvider(ctx, name, spec, hasLegacy, res)
	if err != nil {
		return err
	}

	for idx, b := range spec.Budgets {
		budget, err := createSingleAccountBudget(ctx, name, idx, billingAccountID, b, spec, budgetAPI, billingProv, res)
		if err != nil {
			return err
		}
		res.Budgets = append(res.Budgets, budget)
	}
	return nil
}

func hasAnyLegacyBudgetAlias(specs []BudgetSpec) bool {
	for _, b := range specs {
		if strings.TrimSpace(b.LegacyTopLevelAlias) != "" {
			return true
		}
	}
	return false
}

func ensureBillingBudgetsAPI(
	ctx *pulumi.Context,
	name string,
	spec AccountArgs,
	hasLegacy bool,
	res *Account,
) (*projects.Service, error) {
	opts := []pulumi.ResourceOption{pulumi.Parent(res)}
	if hasLegacy {
		opts = append(opts, pulumi.Aliases([]pulumi.Alias{{
			Name:     pulumi.String("platform-api-billingbudgets"),
			NoParent: pulumi.Bool(true),
		}}))
	}
	svc, err := projects.NewService(ctx, name+"-api-billingbudgets", &projects.ServiceArgs{
		Project:                  spec.GCPProject,
		Service:                  pulumi.String("billingbudgets.googleapis.com"),
		DisableOnDestroy:         pulumi.Bool(false),
		DisableDependentServices: pulumi.Bool(false),
	}, opts...)
	if err != nil {
		return nil, err
	}
	res.EnabledServices = append(res.EnabledServices, svc)
	return svc, nil
}

func createBillingBudgetsProvider(
	ctx *pulumi.Context,
	name string,
	spec AccountArgs,
	hasLegacy bool,
	res *Account,
) (*gcppkg.Provider, error) {
	opts := []pulumi.ResourceOption{pulumi.Parent(res)}
	if hasLegacy {
		opts = append(opts, pulumi.Aliases([]pulumi.Alias{{
			Name:     pulumi.String("gcp-billing-budgets"),
			NoParent: pulumi.Bool(true),
		}}))
	}
	// Billing Budgets API requires an explicit quota/billing project header so local ADC quota defaults never trigger USER_PROJECT_DENIED.
	return gcppkg.NewProvider(ctx, name+"-billing-budgets-provider", &gcppkg.ProviderArgs{
		Project:             spec.GCPProject,
		BillingProject:      spec.GCPProject,
		UserProjectOverride: pulumi.Bool(true),
	}, opts...)
}

func createSingleAccountBudget(
	ctx *pulumi.Context,
	accountName string,
	idx int,
	billingAccountID string,
	b BudgetSpec,
	spec AccountArgs,
	budgetAPI *projects.Service,
	billingProv *gcppkg.Provider,
	res *Account,
) (*billing.Budget, error) {
	projID := strings.TrimSpace(b.ProjectID)
	projNumOut := resolveBudgetProjectNumber(ctx, projID, spec, res)
	logicalName := resolveBudgetLogicalName(accountName, idx, b, projID)
	displayName := strings.TrimSpace(b.DisplayName)
	if displayName == "" {
		displayName = defaultStr(projID, logicalName)
	}

	opts := []pulumi.ResourceOption{
		pulumi.Parent(res),
		pulumi.Provider(billingProv),
		pulumi.DependsOn([]pulumi.Resource{budgetAPI}),
	}
	if legacy := strings.TrimSpace(b.LegacyTopLevelAlias); legacy != "" {
		opts = append(opts, pulumi.Aliases([]pulumi.Alias{{
			Name:     pulumi.String(legacy),
			NoParent: pulumi.Bool(true),
		}}))
	}

	// Omit AllUpdatesRule so Google Cloud Billing sends alerts to Billing Account Admins/Users by default without requiring a Pub/Sub topic or Monitoring channel.
	return billing.NewBudget(ctx, logicalName, &billing.BudgetArgs{
		BillingAccount: pulumi.String(billingAccountID),
		DisplayName:    pulumi.String(displayName),
		BudgetFilter: &billing.BudgetBudgetFilterArgs{
			CalendarPeriod: pulumi.String("MONTH"),
			Projects:       pulumi.StringArray{pulumi.Sprintf("projects/%s", projNumOut)},
		},
		Amount: &billing.BudgetAmountArgs{
			SpecifiedAmount: &billing.BudgetAmountSpecifiedAmountArgs{
				CurrencyCode: pulumi.String("USD"),
				Units:        pulumi.String(strconv.Itoa(b.MonthlyUSD)),
			},
		},
		ThresholdRules: buildBudgetThresholdRules(b.Thresholds),
	}, opts...)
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
