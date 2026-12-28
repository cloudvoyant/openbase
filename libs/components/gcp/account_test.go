package gcp_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestAccountOrgAndBillingExports(t *testing.T) {
	t.Run("given a gcp.Account on the platform stack", func(t *testing.T) {
		t.Run("when OrgID and BillingAccount are omitted, then existing resources stay unchanged and OrgID/BillingAccount outputs are empty", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			orgIDCh := make(chan string, 1)
			billingCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:              "cloudvoyant",
					GCPProject:       pulumi.String("devops-466002"),
					GCPProjectNumber: "486452932134",
					Location:         "us-east1",
				})
				if err != nil {
					return err
				}
				acc.OrgID.ApplyT(func(v string) string { orgIDCh <- v; return v })
				acc.BillingAccount.ApplyT(func(v string) string { billingCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Empty(t, <-orgIDCh)
			require.Empty(t, <-billingCh)
			mocks.assertCount(t, "gcp:projects/service:Service", 8)
			mocks.assertCount(t, "gcp:iam/workloadIdentityPool:WorkloadIdentityPool", 1)
			mocks.assertCount(t, "gcp:kms/keyRing:KeyRing", 1)
			mocks.assertCount(t, "gcp:bigquery/dataset:Dataset", 0)
		})

		t.Run("when BillingExportDatasetID is set with BillingAccount, then bigquery API and a protected BigQuery dataset are provisioned and setup URL is exported", func(t *testing.T) {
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
					Org:                    "cloudvoyant",
					GCPProject:             pulumi.String("devops-466002"),
					BillingAccount:         "012DEE-8FDFF0-2C02F1",
					BillingExportDatasetID: "billing_export",
					Location:               "us-east1",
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

			platMocks.assertCount(t, "gcp:projects/service:Service", 9)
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

		t.Run("when ImportBillingExportDatasetID uses project:dataset notation, then BigQuery dataset imports cleanly with Protect and RetainOnDelete", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:                          "cloudvoyant",
					GCPProject:                   pulumi.String("devops-466002"),
					BillingAccount:               "012DEE-8FDFF0-2C02F1",
					ImportBillingExportDatasetID: "devops-466002:billing_export",
					BillingExportLocation:        "US",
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

		t.Run("when OrgID and BillingAccount are configured, then NewAccount exports them and LookupAccount resolves them from openbaseManifest", func(t *testing.T) {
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
			refOrgCh := make(chan string, 1)
			refBillingCh := make(chan string, 1)

			// Act.
			errPlat := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:              "cloudvoyant",
					GCPProject:       pulumi.String("devops-466002"),
					GCPProjectNumber: "486452932134",
					OrgID:            "835144495",
					BillingAccount:   "012DEE-8FDFF0-2C02F1",
					Location:         "us-east1",
					BaseDomain:       "gcp.cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				acc.OrgID.ApplyT(func(v string) string { accOrgCh <- v; return v })
				acc.BillingAccount.ApplyT(func(v string) string { accBillingCh <- v; return v })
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
			require.Equal(t, "835144495", <-refOrgCh)
			require.Equal(t, "012DEE-8FDFF0-2C02F1", <-refBillingCh)
		})
	})
}
