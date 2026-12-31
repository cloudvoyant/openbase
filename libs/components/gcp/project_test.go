package gcp_test

import (
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestProjectUnit(t *testing.T) {
	platformOutputs := resource.PropertyMap{
		"openbaseManifest": resource.NewObjectProperty(resource.PropertyMap{
			"resources": resource.NewObjectProperty(resource.PropertyMap{
				"gcp": resource.NewObjectProperty(resource.PropertyMap{
					"kind": resource.NewStringProperty("gcp-account"),
					"attributes": resource.NewObjectProperty(resource.PropertyMap{
						"gcpProject":       resource.NewStringProperty("devops-466002"),
						"gcpProjectNumber": resource.NewStringProperty("486452932134"),
						"orgId":            resource.NewStringProperty("835144495"),
						"billingAccount":   resource.NewStringProperty("012DEE-8FDFF0-2C02F1"),
						"baseDomain":       resource.NewStringProperty("gcp.cloudvoyant.io"),
					}),
				}),
			}),
		}),
	}

	t.Run("given a platform gcp.Account exporting OrgID and BillingAccount", func(t *testing.T) {
		t.Run("when multiple gcp.Project apps run without ManagedProject or ClusterLogs, then each app gets its own Artifact Registry without provisioning projects, APIs, or log sinks", func(t *testing.T) {
			// Arrange.
			sharedMocks := newGCPMocksWithStackOutputs(platformOutputs)

			// Act.
			errShared := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				gcpAcc := gcp.LookupAccount(plat, "gcp")
				appA, err := gcp.NewProject(ctx, "gcp-a", &gcp.ProjectArgs{
					ProjectName: "storefront",
					Account:     gcpAcc,
				})
				if err != nil {
					return err
				}
				appB, err := gcp.NewProject(ctx, "gcp-b", &gcp.ProjectArgs{
					ProjectName: "billing",
					Account:     gcpAcc,
				})
				if err != nil {
					return err
				}
				assertProjectNotNil(t, appA)
				assertProjectNotNil(t, appB)
				return nil
			}, pulumi.WithMocks("storefront-shared", "shared", sharedMocks))

			// Assert.
			require.NoError(t, errShared)
			sharedMocks.assertCount(t, "gcp:artifactregistry/repository:Repository", 2)
			sharedMocks.assertCount(t, "gcp:iam/workloadIdentityPool:WorkloadIdentityPool", 0)
			sharedMocks.assertCount(t, "gcp:organizations/project:Project", 0)
			sharedMocks.assertCount(t, "gcp:projects/service:Service", 0)
			sharedMocks.assertCount(t, "gcp:logging/projectSink:ProjectSink", 0)
		})

		t.Run("when ManagedProject is configured, then organizations.Project inherits OrgID and BillingAccount with Protect and RetainOnDelete and enables default product APIs", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocksWithStackOutputs(platformOutputs)
			projIDCh := make(chan string, 1)
			projNumCh := make(chan string, 1)
			repoURLCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				proj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName:    "premise-io",
					Account:        gcp.LookupAccount(plat, "gcp"),
					ManagedProject: &gcp.ManagedProjectConfig{},
					Location:       "us-east1",
				})
				if err != nil {
					return err
				}
				proj.GCPProject.ApplyT(func(v string) string { projIDCh <- v; return v })
				proj.GCPProjectNumber.ApplyT(func(v string) string { projNumCh <- v; return v })
				proj.RepositoryURL.ApplyT(func(v string) string { repoURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("premise-io-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "premise-io", <-projIDCh)
			require.Equal(t, "850911899305", <-projNumCh)
			require.Equal(t, "us-east1-docker.pkg.dev/premise-io/premise-io-gcp", <-repoURLCh)

			mocks.assertCount(t, "gcp:organizations/project:Project", 1)
			mocks.assertCount(t, "gcp:projects/service:Service", 5)
			mocks.assertCount(t, "gcp:artifactregistry/repository:Repository", 1)

			projRec, ok := mocks.findFirst("gcp:organizations/project:Project")
			require.True(t, ok)
			require.True(t, projRec.protect)
			require.True(t, projRec.retainOnDelete)
			require.Empty(t, projRec.importID)
			require.Equal(t, "premise-io", projRec.inputs["projectId"].StringValue())
			require.Equal(t, "835144495", projRec.inputs["orgId"].StringValue())
			require.Equal(t, "012DEE-8FDFF0-2C02F1", projRec.inputs["billingAccount"].StringValue())

			repoRec, ok := mocks.findFirst("gcp:artifactregistry/repository:Repository")
			require.True(t, ok)
			require.Equal(t, "premise-io", repoRec.inputs["project"].StringValue())
		})

		t.Run("when ManagedProject.ImportProjectID is set with FolderID and short Service names, then organizations.Project imports cleanly with Protect/RetainOnDelete and FolderID suppresses OrgID", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocksWithStackOutputs(platformOutputs)
			projIDCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				proj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName: "difflab-io",
					Account:     gcp.LookupAccount(plat, "gcp"),
					ManagedProject: &gcp.ManagedProjectConfig{
						ImportProjectID: "projects/difflab-io",
						FolderID:        "123456789012",
						BillingAccount:  "CUSTOM-BILLING-01",
						Services:        []string{"storage", "secretmanager.googleapis.com"},
					},
				})
				if err != nil {
					return err
				}
				proj.GCPProject.ApplyT(func(v string) string { projIDCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "difflab-io", <-projIDCh)
			mocks.assertCount(t, "gcp:organizations/project:Project", 1)
			mocks.assertCount(t, "gcp:projects/service:Service", 2)

			projRec, ok := mocks.findFirst("gcp:organizations/project:Project")
			require.True(t, ok)
			require.True(t, projRec.protect)
			require.True(t, projRec.retainOnDelete)
			require.Equal(t, "difflab-io", projRec.importID)
			require.Equal(t, "difflab-io", projRec.inputs["projectId"].StringValue())
			require.Equal(t, "123456789012", projRec.inputs["folderId"].StringValue())
			require.Equal(t, "CUSTOM-BILLING-01", projRec.inputs["billingAccount"].StringValue())
			_, hasOrgID := projRec.inputs["orgId"]
			require.False(t, hasOrgID)

			storageSvc, ok := mocks.findByName("gcp:projects/service:Service", "gcp-api-storage")
			require.True(t, ok)
			require.Equal(t, "storage.googleapis.com", storageSvc.inputs["service"].StringValue())
			require.Equal(t, "difflab-io", storageSvc.inputs["project"].StringValue())
		})

		t.Run("when ClusterLogs is enabled on an isolated product project, then a host Cloud Logging sink, target bucketWriter IAM, and host exclusion filter are created", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocksWithStackOutputs(platformOutputs)
			writerCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				proj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName:    "difflab-io",
					Account:        gcp.LookupAccount(plat, "gcp"),
					ManagedProject: &gcp.ManagedProjectConfig{ImportProjectID: "difflab-io"},
					ClusterLogs:    &gcp.ClusterLogsConfig{},
				})
				if err != nil {
					return err
				}
				proj.LogSinkWriterIdentity.ApplyT(func(v string) string { writerCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			writerID := <-writerCh
			require.Equal(t, "serviceAccount:service-486452932134@gcp-sa-logging.iam.gserviceaccount.com", writerID)

			sinkRec, ok := mocks.findFirst("gcp:logging/projectSink:ProjectSink")
			require.True(t, ok)
			require.Equal(t, "devops-466002", sinkRec.inputs["project"].StringValue())
			require.Equal(t, "logging.googleapis.com/projects/difflab-io/locations/global/buckets/_Default", sinkRec.inputs["destination"].StringValue())
			require.Equal(t, `resource.type="k8s_container" AND resource.labels.namespace_name=~"^difflab-io-"`, sinkRec.inputs["filter"].StringValue())
			require.True(t, sinkRec.inputs["uniqueWriterIdentity"].BoolValue())

			iamRec, ok := mocks.findFirst("gcp:projects/iAMMember:IAMMember")
			require.True(t, ok)
			require.Equal(t, "difflab-io", iamRec.inputs["project"].StringValue())
			require.Equal(t, "roles/logging.bucketWriter", iamRec.inputs["role"].StringValue())
			require.Equal(t, writerID, iamRec.inputs["member"].StringValue())

			exclRec, ok := mocks.findFirst("gcp:logging/projectExclusion:ProjectExclusion")
			require.True(t, ok)
			require.Equal(t, "devops-466002", exclRec.inputs["project"].StringValue())
			require.Equal(t, `resource.type="k8s_container" AND resource.labels.namespace_name=~"^difflab-io-"`, exclRec.inputs["filter"].StringValue())
		})

		t.Run("when ClusterLogs is misconfigured without a dedicated target project or source project, then NewProject returns sentinel validation errors", func(t *testing.T) {
			// Arrange.
			mocksWithPlat := newGCPMocksWithStackOutputs(platformOutputs)
			mocksNoPlat := newGCPMocksWithStackOutputs(resource.PropertyMap{
				"empty": resource.NewStringProperty("true"),
			})

			// Act.
			errNoTarget := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				_, err = gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName: "difflab-io",
					Account:     gcp.LookupAccount(plat, "gcp"),
					ClusterLogs: &gcp.ClusterLogsConfig{},
				})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocksWithPlat))

			errNoSource := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName:    "difflab-io",
					ManagedProject: &gcp.ManagedProjectConfig{},
					ClusterLogs:    &gcp.ClusterLogsConfig{},
				})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocksNoPlat))

			// Assert.
			require.ErrorIs(t, errNoTarget, gcp.ErrLogTargetProjectRequired)
			require.ErrorIs(t, errNoSource, gcp.ErrLogSourceProjectRequired)
		})

		t.Run("when ClusterLogs.SourceGCPProject explicitly matches the imported target project (single-project sandbox), then sink and exclusion are created without an empty-member IAM binding", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName: "obclo300e2e",
					ManagedProject: &gcp.ManagedProjectConfig{
						ImportProjectID: "cloudvoyant-openbase",
						DisplayName:     "OpenBase",
					},
					ClusterLogs: &gcp.ClusterLogsConfig{
						SourceGCPProject: pulumi.String("cloudvoyant-openbase"),
					},
				})
				return err
			}, pulumi.WithMocks("obclo300e2e-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "gcp:logging/projectSink:ProjectSink", 1)
			mocks.assertCount(t, "gcp:logging/projectExclusion:ProjectExclusion", 1)
			mocks.assertCount(t, "gcp:projects/iAMMember:IAMMember", 0)
			projRec, ok := mocks.findFirst("gcp:organizations/project:Project")
			require.True(t, ok)
			require.Equal(t, "OpenBase", projRec.inputs["name"].StringValue())
		})

		t.Run("when SkipArtifactRegistry is true, then NewProject skips creating a per-product repository, omits artifactregistry API by default, and inherits the platform repository URL", func(t *testing.T) {
			// Arrange.
			sharedRegistryPlatOutputs := resource.PropertyMap{
				"openbaseManifest": resource.NewObjectProperty(resource.PropertyMap{
					"resources": resource.NewObjectProperty(resource.PropertyMap{
						"gcp": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("gcp-account"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"gcpProject":         resource.NewStringProperty("devops-466002"),
								"gcpProjectNumber":   resource.NewStringProperty("486452932134"),
								"orgId":              resource.NewStringProperty("835144495"),
								"billingAccount":     resource.NewStringProperty("012DEE-8FDFF0-2C02F1"),
								"baseDomain":         resource.NewStringProperty("gcp.cloudvoyant.io"),
								"repositoryId":       resource.NewStringProperty("cloudvoyant-docker-registry"),
								"repositoryUrl":      resource.NewStringProperty("us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry"),
								"repositoryLocation": resource.NewStringProperty("us-east1"),
							}),
						}),
					}),
				}),
			}
			mocks := newGCPMocksWithStackOutputs(sharedRegistryPlatOutputs)
			repoIDCh := make(chan string, 1)
			repoURLCh := make(chan string, 1)
			projIDCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				proj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
					ProjectName:          "difflab-io",
					Account:              gcp.LookupAccount(plat, "gcp"),
					ManagedProject:       &gcp.ManagedProjectConfig{ImportProjectID: "difflab-io"},
					SkipArtifactRegistry: true,
					ClusterLogs:          &gcp.ClusterLogsConfig{},
				})
				if err != nil {
					return err
				}
				require.Nil(t, proj.Repository)
				proj.RepositoryID.ApplyT(func(v string) string { repoIDCh <- v; return v })
				proj.RepositoryURL.ApplyT(func(v string) string { repoURLCh <- v; return v })
				proj.GCPProject.ApplyT(func(v string) string { projIDCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "cloudvoyant-docker-registry", <-repoIDCh)
			require.Equal(t, "us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry", <-repoURLCh)
			require.Equal(t, "difflab-io", <-projIDCh)
			mocks.assertCount(t, "gcp:artifactregistry/repository:Repository", 0)
			mocks.assertCount(t, "gcp:projects/service:Service", 4)
			_, hasARAPI := mocks.findByName("gcp:projects/service:Service", "gcp-api-artifactregistry")
			require.False(t, hasARAPI)
			mocks.assertCount(t, "gcp:logging/projectSink:ProjectSink", 1)
		})
	})
}

// Private helpers ------------------------------------------------------------

type gcpMockRecord struct {
	typeToken      string
	name           string
	inputs         resource.PropertyMap
	protect        bool
	retainOnDelete bool
	importID       string
}

type gcpMocks struct {
	mu           sync.Mutex
	records      []gcpMockRecord
	stackOutputs resource.PropertyMap
}

func newGCPMocks() *gcpMocks { return &gcpMocks{} }

func newGCPMocksWithStackOutputs(outputs resource.PropertyMap) *gcpMocks {
	return &gcpMocks{stackOutputs: outputs}
}

func (m *gcpMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := a.Inputs.Copy()
	populateGCPMockOutputs(a, outs, m.stackOutputs)
	rec := gcpMockRecord{typeToken: a.TypeToken, name: a.Name, inputs: outs}
	if a.RegisterRPC != nil {
		rec.protect = a.RegisterRPC.GetProtect()
		rec.retainOnDelete = a.RegisterRPC.GetRetainOnDelete()
		rec.importID = a.RegisterRPC.GetImportId()
	}
	m.records = append(m.records, rec)
	return a.Name + "_id", outs, nil
}

func (*gcpMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	if a.Token == "gcp:organizations/getProject:getProject" {
		outs := a.Args.Copy()
		outs["number"] = resource.NewStringProperty("486452932134")
		return outs, nil
	}
	return a.Args, nil
}

func populateGCPMockOutputs(a pulumi.MockResourceArgs, outs, stackOutputs resource.PropertyMap) {
	if _, ok := outs["project"]; !ok {
		outs["project"] = resource.NewStringProperty("cloudvoyant-openbase")
	}
	if populateGCPProjectAndComputeMocks(a, outs) {
		return
	}
	populateGCPPlatformMocks(a, outs, stackOutputs)
}

func populateGCPProjectAndComputeMocks(a pulumi.MockResourceArgs, outs resource.PropertyMap) bool {
	switch a.TypeToken {
	case "gcp:organizations/project:Project":
		outs["number"] = resource.NewStringProperty("850911899305")
	case "gcp:logging/projectSink:ProjectSink":
		outs["writerIdentity"] = resource.NewStringProperty("serviceAccount:service-486452932134@gcp-sa-logging.iam.gserviceaccount.com")
	case "gcp:cloudrunv2/service:Service":
		outs["uri"] = resource.NewStringProperty("https://" + a.Name + ".a.run.app")
	case "gcp:storage/bucket:Bucket":
		outs["url"] = resource.NewStringProperty("gs://" + outs["name"].StringValue())
	case "gcp:compute/instanceTemplate:InstanceTemplate":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/cloudvoyant-openbase/global/instanceTemplates/" + a.Name)
	case "gcp:compute/instance:Instance":
		outs["networkInterfaces"] = resource.NewArrayProperty([]resource.PropertyValue{
			resource.NewObjectProperty(resource.PropertyMap{
				"networkIp": resource.NewStringProperty("10.128.0.10"),
				"accessConfigs": resource.NewArrayProperty([]resource.PropertyValue{
					resource.NewObjectProperty(resource.PropertyMap{
						"natIp": resource.NewStringProperty("34.120.0.10"),
					}),
				}),
			}),
		})
	default:
		return false
	}
	return true
}

func populateGCPPlatformMocks(a pulumi.MockResourceArgs, outs, stackOutputs resource.PropertyMap) {
	switch a.TypeToken {
	case "gcp:serviceaccount/account:Account":
		accountID := outs["accountId"].StringValue()
		outs["email"] = resource.NewStringProperty(accountID + "@cloudvoyant-openbase.iam.gserviceaccount.com")
		outs["name"] = resource.NewStringProperty("projects/cloudvoyant-openbase/serviceAccounts/" + accountID)
	case "gcp:iam/workloadIdentityPool:WorkloadIdentityPool":
		poolID := outs["workloadIdentityPoolId"].StringValue()
		outs["name"] = resource.NewStringProperty("projects/123456/locations/global/workloadIdentityPools/" + poolID)
	case "pulumi:pulumi:StackReference":
		if len(stackOutputs) > 0 {
			outs["outputs"] = resource.NewObjectProperty(stackOutputs)
			return
		}
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
			"gcpProject":    resource.NewStringProperty("cloudvoyant-openbase"),
			"gcpBaseDomain": resource.NewStringProperty("gcp.cloudvoyant.io"),
		})
	}
}

func (m *gcpMocks) assertCount(t *testing.T, typeToken string, want int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	got := 0
	for _, r := range m.records {
		if r.typeToken == typeToken {
			got++
		}
	}
	if got != want {
		t.Fatalf("resource count for %s = %d, want %d", typeToken, got, want)
	}
}

func (m *gcpMocks) findFirst(typeToken string) (gcpMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken {
			return r, true
		}
	}
	return gcpMockRecord{}, false
}

func (m *gcpMocks) findByName(typeToken, name string) (gcpMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken && r.name == name {
			return r, true
		}
	}
	return gcpMockRecord{}, false
}

func extractCloudRunEnvMap(rec gcpMockRecord) map[string]string {
	out := map[string]string{}
	tpl, ok := rec.inputs["template"]
	if !ok || !tpl.IsObject() {
		return out
	}
	containers := tpl.ObjectValue()["containers"]
	if !containers.IsArray() || len(containers.ArrayValue()) == 0 {
		return out
	}
	envs := containers.ArrayValue()[0].ObjectValue()["envs"]
	if !envs.IsArray() {
		return out
	}
	for _, item := range envs.ArrayValue() {
		obj := item.ObjectValue()
		if obj["name"].IsString() && obj["value"].IsString() {
			out[obj["name"].StringValue()] = obj["value"].StringValue()
		}
	}
	return out
}

func assertProjectNotNil(t *testing.T, s *gcp.Project) {
	t.Helper()
	if s.Repository == nil {
		t.Fatal("expected Artifact Registry Repository to be non-nil on gcp.Project")
	}
}

func requireGCPNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
