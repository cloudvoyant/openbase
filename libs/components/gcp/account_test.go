package gcp_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestAccountUnit(t *testing.T) {
	t.Run("given a gcp.Account on the platform stack", func(t *testing.T) {
		t.Run("when OrgID, Billing, and GCPProjectNumber are omitted, then existing resources stay unchanged, GCPProjectNumber auto-resolves, and OrgID/BillingAccount outputs are empty", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			projNumCh := make(chan string, 1)
			orgIDCh := make(chan string, 1)
			billingCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Location:   "us-east1",
				})
				if err != nil {
					return err
				}
				acc.GCPProjectNumber.ApplyT(func(v string) string { projNumCh <- v; return v })
				acc.OrgID.ApplyT(func(v string) string { orgIDCh <- v; return v })
				acc.BillingAccount.ApplyT(func(v string) string { billingCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "486452932134", <-projNumCh)
			require.Empty(t, <-orgIDCh)
			require.Empty(t, <-billingCh)
			mocks.assertCount(t, "gcp:projects/service:Service", 8)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPool:WorkloadIdentityPool", 1)
			mocks.assertCount(t, "gcp:kms/keyRing:KeyRing", 1)
			mocks.assertCount(t, "gcp:bigquery/dataset:Dataset", 0)
		})

		t.Run("when linked OIDC providers are configured, then WIF pool and providers are provisioned on platform", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("cloudvoyant-openbase"),
					Links: []core.OIDCProviderSource{
						core.GitHubActionsOIDC("cloudvoyant"),
						core.OIDCIssuer{
							ID:                 "vercel",
							DisplayName:        "Vercel OIDC",
							IssuerURI:          "https://oidc.vercel.com/cloudvoyant",
							AllowedAudiences:   []string{"https://vercel.com/cloudvoyant"},
							AttributeCondition: "assertion.owner == 'cloudvoyant'",
							Claims:             map[string]string{"project_id": "assertion.project_id"},
						},
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "gcp:projects/service:Service", 8)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPool:WorkloadIdentityPool", 1)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPoolProvider:WorkloadIdentityPoolProvider", 2)
			mocks.assertCount(t, "gcp:kms/keyRing:KeyRing", 1)
		})

		t.Run("when SkipKeyRing and custom Services are set, then it omits KeyRing and enables only requested APIs", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("cloudvoyant-openbase"),
					Links: []core.OIDCProviderSource{
						core.OIDCIssuer{
							ID:               "custom",
							IssuerURI:        "https://oidc.example.com",
							AllowedAudiences: []string{"https://example.com"},
						},
					},
					SkipKeyRing: true,
					Services:    []string{"run.googleapis.com", "storage.googleapis.com"},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "gcp:projects/service:Service", 2)
			mocks.assertCount(t, "gcp:kms/keyRing:KeyRing", 0)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPool:WorkloadIdentityPool", 1)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPoolProvider:WorkloadIdentityPoolProvider", 1)
		})

		t.Run("when Billing.ExportDatasetID is set with Billing.AccountID, then bigquery API and a protected BigQuery dataset are provisioned and setup URL is exported", func(t *testing.T) {
			// Arrange.
			platMocks := newGCPMocks()
			consumerMocks := newGCPMocksWithStackOutputs(resource.PropertyMap{
				"openbaseManifest": resource.NewObjectProperty(resource.PropertyMap{
					"resources": resource.NewObjectProperty(resource.PropertyMap{
						"gcp": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("gcp-account"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"gcpProject":             resource.NewStringProperty("devops-466002"),
								"billingAccount":         resource.NewStringProperty("012DEE-8FDFF0-2C02F1"),
								"billingExportDatasetId": resource.NewStringProperty("billing_export"),
								"billingExportSetupUrl":  resource.NewStringProperty("https://console.cloud.google.com/billing/012DEE-8FDFF0-2C02F1/export"),
							}),
						}),
					}),
				}),
			})
			dsIDCh := make(chan string, 1)
			setupURLCh := make(chan string, 1)
			refDSCh := make(chan string, 1)
			refURLCh := make(chan string, 1)

			// Act.
			errPlat := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing: &gcp.BillingConfig{
						AccountID:       "012DEE-8FDFF0-2C02F1",
						ExportDatasetID: "billing_export",
					},
					Location: "us-east1",
				})
				if err != nil {
					return err
				}
				acc.BillingExportDatasetID.ApplyT(func(v string) string { dsIDCh <- v; return v })
				acc.BillingExportSetupURL.ApplyT(func(v string) string { setupURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", platMocks))

			errLookup := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				ref := gcp.LookupAccount(plat, "gcp")
				ref.BillingExportDatasetID.ApplyT(func(v string) string { refDSCh <- v; return v })
				ref.BillingExportSetupURL.ApplyT(func(v string) string { refURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", consumerMocks))

			// Assert.
			require.NoError(t, errPlat)
			require.NoError(t, errLookup)
			require.Equal(t, "billing_export", <-dsIDCh)
			require.Equal(t, "https://console.cloud.google.com/billing/012DEE-8FDFF0-2C02F1/export", <-setupURLCh)
			require.Equal(t, "billing_export", <-refDSCh)
			require.Equal(t, "https://console.cloud.google.com/billing/012DEE-8FDFF0-2C02F1/export", <-refURLCh)

			platMocks.assertCount(t, "gcp:projects/service:Service", 10)
			billingSvc, ok := platMocks.findByName("gcp:projects/service:Service", "gcp-api-cloudbilling")
			require.True(t, ok)
			require.Equal(t, "cloudbilling.googleapis.com", billingSvc.inputs["service"].StringValue())
			bqSvc, ok := platMocks.findByName("gcp:projects/service:Service", "gcp-api-bigquery")
			require.True(t, ok)
			require.Equal(t, "bigquery.googleapis.com", bqSvc.inputs["service"].StringValue())

			dsRec, ok := platMocks.findFirst("gcp:bigquery/dataset:Dataset")
			require.True(t, ok)
			require.True(t, dsRec.protect)
			require.True(t, dsRec.retainOnDelete)
			require.Empty(t, dsRec.importID)
			require.Equal(t, "billing_export", dsRec.inputs["datasetId"].StringValue())
			require.Equal(t, "US", dsRec.inputs["location"].StringValue())
			require.Equal(t, "devops-466002", dsRec.inputs["project"].StringValue())
		})

		t.Run("when Billing.ImportExportDatasetID uses project:dataset notation, then BigQuery dataset imports cleanly with Protect and RetainOnDelete", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing: &gcp.BillingConfig{
						AccountID:             "012DEE-8FDFF0-2C02F1",
						ImportExportDatasetID: "devops-466002:billing_export",
						ExportLocation:        "US",
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			dsRec, ok := mocks.findFirst("gcp:bigquery/dataset:Dataset")
			require.True(t, ok)
			require.True(t, dsRec.protect)
			require.True(t, dsRec.retainOnDelete)
			require.Equal(t, "projects/devops-466002/datasets/billing_export", dsRec.importID)
			require.Equal(t, "billing_export", dsRec.inputs["datasetId"].StringValue())
		})

		t.Run("when OrgID and Billing.AccountID are configured, then NewAccount exports them and LookupAccount resolves them from openbaseManifest", func(t *testing.T) {
			// Arrange.
			platMocks := newGCPMocks()
			consumerMocks := newGCPMocksWithStackOutputs(resource.PropertyMap{
				"openbaseManifest": resource.NewObjectProperty(resource.PropertyMap{
					"resources": resource.NewObjectProperty(resource.PropertyMap{
						"gcp": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("gcp-account"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"gcpProject":       resource.NewStringProperty("devops-466002"),
								"gcpProjectNumber": resource.NewStringProperty("486452932134"),
								"orgId":            resource.NewStringProperty("835144495"),
								"billingAccount":   resource.NewStringProperty("012DEE-8FDFF0-2C02F1"),
								"location":         resource.NewStringProperty("us-east1"),
								"baseDomain":       resource.NewStringProperty("gcp.cloudvoyant.io"),
							}),
						}),
					}),
				}),
			})
			accOrgCh := make(chan string, 1)
			accBillingCh := make(chan string, 1)
			accNumCh := make(chan string, 1)
			refOrgCh := make(chan string, 1)
			refBillingCh := make(chan string, 1)

			// Act.
			errPlat := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:              "cloudvoyant",
					GCPProject:       pulumi.String("devops-466002"),
					GCPProjectNumber: "486452932134", //nolint:staticcheck // Verifies deprecated override shim (DIFF-453).
					OrgID:            "835144495",
					Billing:          &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1"},
					Location:         "us-east1",
					BaseDomain:       "gcp.cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				acc.OrgID.ApplyT(func(v string) string { accOrgCh <- v; return v })
				acc.BillingAccount.ApplyT(func(v string) string { accBillingCh <- v; return v })
				acc.GCPProjectNumber.ApplyT(func(v string) string { accNumCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", platMocks))

			errLookup := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				ref := gcp.LookupAccount(plat, "gcp")
				ref.OrgID.ApplyT(func(v string) string { refOrgCh <- v; return v })
				ref.BillingAccount.ApplyT(func(v string) string { refBillingCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", consumerMocks))

			// Assert.
			require.NoError(t, errPlat)
			require.NoError(t, errLookup)
			require.Equal(t, "835144495", <-accOrgCh)
			require.Equal(t, "012DEE-8FDFF0-2C02F1", <-accBillingCh)
			require.Equal(t, "486452932134", <-accNumCh)
			require.Equal(t, "835144495", <-refOrgCh)
			require.Equal(t, "012DEE-8FDFF0-2C02F1", <-refBillingCh)
		})

		t.Run("when Budgets are configured with Billing.AccountID, then billingbudgets API, quota-project provider, and monthly 50/80/100% budgets are provisioned without AllUpdatesRule", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing:    &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1"},
					Budgets: []gcp.BudgetSpec{
						{ProjectID: "devops-466002", DisplayName: "Platform", MonthlyUSD: 150},
						{ProjectID: "difflab-io", DisplayName: "Difflab", MonthlyUSD: 100},
					},
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", mocks))

			errNoBilling := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Budgets:    []gcp.BudgetSpec{{ProjectID: "devops-466002", MonthlyUSD: 150}},
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newGCPMocks()))

			errBadAmt := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing:    &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1"},
					Budgets:    []gcp.BudgetSpec{{ProjectID: "devops-466002", MonthlyUSD: 0}},
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newGCPMocks()))

			// Assert.
			require.NoError(t, err)
			require.ErrorIs(t, errNoBilling, gcp.ErrBillingAccountRequired)
			require.ErrorIs(t, errBadAmt, gcp.ErrInvalidBudgetAmount)
			mocks.assertCount(t, "gcp:projects/service:Service", 10)
			billingSvc, ok := mocks.findByName("gcp:projects/service:Service", "gcp-api-cloudbilling")
			require.True(t, ok)
			require.Equal(t, "cloudbilling.googleapis.com", billingSvc.inputs["service"].StringValue())
			budgetAPI, ok := mocks.findByName("gcp:projects/service:Service", "gcp-api-billingbudgets")
			require.True(t, ok)
			require.Equal(t, "billingbudgets.googleapis.com", budgetAPI.inputs["service"].StringValue())
			mocks.assertCount(t, "gcp:billing/budget:Budget", 2)
			mocks.assertCount(t, "pulumi:providers:gcp", 1)
			provRec, ok := mocks.findFirst("pulumi:providers:gcp")
			require.True(t, ok)
			require.True(t, provRec.inputs["userProjectOverride"].BoolValue())
			require.Equal(t, "devops-466002", provRec.inputs["billingProject"].StringValue())
			bRec, ok := mocks.findFirst("gcp:billing/budget:Budget")
			require.True(t, ok)
			require.Equal(t, "012DEE-8FDFF0-2C02F1", bRec.inputs["billingAccount"].StringValue())
			_, hasAllUpdates := bRec.inputs["allUpdatesRule"]
			require.False(t, hasAllUpdates)
		})

		t.Run("when ArtifactRegistry is configured on NewAccount, then a protected shared DOCKER repository is provisioned or imported and resolved via LookupAccount", func(t *testing.T) {
			// Arrange.
			platMocks := newGCPMocks()
			importMocks := newGCPMocks()
			consumerMocks := newGCPMocksWithStackOutputs(resource.PropertyMap{
				"openbaseManifest": resource.NewObjectProperty(resource.PropertyMap{
					"resources": resource.NewObjectProperty(resource.PropertyMap{
						"gcp": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("gcp-account"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"gcpProject":         resource.NewStringProperty("devops-466002"),
								"repositoryId":       resource.NewStringProperty("cloudvoyant-docker-registry"),
								"repositoryUrl":      resource.NewStringProperty("us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry"),
								"repositoryLocation": resource.NewStringProperty("us-east1"),
							}),
						}),
					}),
				}),
			})
			accIDCh := make(chan string, 1)
			accURLCh := make(chan string, 1)
			accLocCh := make(chan string, 1)
			refIDCh := make(chan string, 1)
			refURLCh := make(chan string, 1)
			refLocCh := make(chan string, 1)

			// Act.
			errCreate := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:              "cloudvoyant",
					GCPProject:       pulumi.String("devops-466002"),
					Location:         "us-east1",
					ArtifactRegistry: &gcp.ArtifactRegistryConfig{},
				})
				if err != nil {
					return err
				}
				acc.RepositoryID.ApplyT(func(v string) string { accIDCh <- v; return v })
				acc.RepositoryURL.ApplyT(func(v string) string { accURLCh <- v; return v })
				acc.RepositoryLocation.ApplyT(func(v string) string { accLocCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", platMocks))

			errImport := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Location:   "us-east1",
					ArtifactRegistry: &gcp.ArtifactRegistryConfig{
						ImportRepositoryID: "cloudvoyant-docker-registry",
						Description:        "Docker registry for all cloudvoyant projects",
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", importMocks))

			errLookup := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				ref := gcp.LookupAccount(plat, "gcp")
				ref.RepositoryID.ApplyT(func(v string) string { refIDCh <- v; return v })
				ref.RepositoryURL.ApplyT(func(v string) string { refURLCh <- v; return v })
				ref.RepositoryLocation.ApplyT(func(v string) string { refLocCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", consumerMocks))

			// Assert.
			require.NoError(t, errCreate)
			require.NoError(t, errImport)
			require.NoError(t, errLookup)
			require.Equal(t, "cloudvoyant-docker-registry", <-accIDCh)
			require.Equal(t, "us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry", <-accURLCh)
			require.Equal(t, "us-east1", <-accLocCh)
			require.Equal(t, "cloudvoyant-docker-registry", <-refIDCh)
			require.Equal(t, "us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry", <-refURLCh)
			require.Equal(t, "us-east1", <-refLocCh)

			createRec, ok := platMocks.findFirst("gcp:artifactregistry/repository:Repository")
			require.True(t, ok)
			require.True(t, createRec.protect)
			require.True(t, createRec.retainOnDelete)
			require.Empty(t, createRec.importID)
			require.Equal(t, "DOCKER", createRec.inputs["format"].StringValue())
			require.Equal(t, "us-east1", createRec.inputs["location"].StringValue())
			require.Equal(t, "cloudvoyant-docker-registry", createRec.inputs["repositoryId"].StringValue())

			importRec, ok := importMocks.findFirst("gcp:artifactregistry/repository:Repository")
			require.True(t, ok)
			require.True(t, importRec.protect)
			require.True(t, importRec.retainOnDelete)
			require.Equal(t, "projects/devops-466002/locations/us-east1/repositories/cloudvoyant-docker-registry", importRec.importID)
			require.Equal(t, "cloudvoyant-docker-registry", importRec.inputs["repositoryId"].StringValue())
		})

		t.Run("when Billing.UserMembers and Billing.ViewerMembers are configured", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			var iamCount int

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing: &gcp.BillingConfig{
						AccountID: "012DEE-8FDFF0-2C02F1",
						UserMembers: []string{
							"github-actions@devops-466002.iam.gserviceaccount.com",
							"serviceAccount:github-actions@devops-466002.iam.gserviceaccount.com",
							"   ",
						},
						ViewerMembers: []string{
							"github-actions@devops-466002.iam.gserviceaccount.com",
							"user:ops@cloudvoyant.io",
						},
					},
				})
				if err != nil {
					return err
				}
				iamCount = len(acc.BillingIAMMembers)
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			errMissingAccount := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("devops-466002"),
					Billing: &gcp.BillingConfig{
						UserMembers: []string{"github-actions@devops-466002.iam.gserviceaccount.com"},
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", newGCPMocks()))

			// Assert.
			t.Run("then cloudbilling API is enabled and deduplicated normalized roles/billing.{user,viewer} bindings are provisioned", func(t *testing.T) {
				require.NoError(t, err)
				require.Equal(t, 3, iamCount)
				mocks.assertCount(t, "gcp:projects/service:Service", 9)
				billingSvc, ok := mocks.findByName("gcp:projects/service:Service", "gcp-api-cloudbilling")
				require.True(t, ok)
				require.Equal(t, "cloudbilling.googleapis.com", billingSvc.inputs["service"].StringValue())

				mocks.assertCount(t, "gcp:billing/accountIamMember:AccountIamMember", 3)
				userRec, ok := mocks.findByName("gcp:billing/accountIamMember:AccountIamMember", "gcp-billing-user-0")
				require.True(t, ok)
				require.Equal(t, "012DEE-8FDFF0-2C02F1", userRec.inputs["billingAccountId"].StringValue())
				require.Equal(t, "roles/billing.user", userRec.inputs["role"].StringValue())
				require.Equal(t, "serviceAccount:github-actions@devops-466002.iam.gserviceaccount.com", userRec.inputs["member"].StringValue())

				viewerSA, ok := mocks.findByName("gcp:billing/accountIamMember:AccountIamMember", "gcp-billing-viewer-0")
				require.True(t, ok)
				require.Equal(t, "012DEE-8FDFF0-2C02F1", viewerSA.inputs["billingAccountId"].StringValue())
				require.Equal(t, "roles/billing.viewer", viewerSA.inputs["role"].StringValue())
				require.Equal(t, "serviceAccount:github-actions@devops-466002.iam.gserviceaccount.com", viewerSA.inputs["member"].StringValue())

				viewerUser, ok := mocks.findByName("gcp:billing/accountIamMember:AccountIamMember", "gcp-billing-viewer-1")
				require.True(t, ok)
				require.Equal(t, "roles/billing.viewer", viewerUser.inputs["role"].StringValue())
				require.Equal(t, "user:ops@cloudvoyant.io", viewerUser.inputs["member"].StringValue())
			})

			t.Run("then configuring Billing IAM members without Billing.AccountID returns ErrBillingAccountRequired", func(t *testing.T) {
				require.ErrorIs(t, errMissingAccount, gcp.ErrBillingAccountRequired)
			})
		})
	})
}
