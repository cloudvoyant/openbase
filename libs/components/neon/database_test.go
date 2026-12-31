package neon_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/neon"
)

// Public API -----------------------------------------------------------------

func TestNeonDatabase(t *testing.T) {
	t.Run("given separate neon.Account (platform), neon.Project (shared), and neon.Database (env) stacks", func(t *testing.T) {
		t.Run("when registering Account on platform, Project on shared, and root Database on prod, then each stack creates its scoped resources and exposes pooled and direct URLs", func(t *testing.T) {
			// Arrange.
			platMocks := newNeonMocks()
			sharedMocks := newNeonMocks()
			prodMocks := newNeonMocks()
			pooledCh := make(chan string, 1)
			directCh := make(chan string, 1)

			// Act.
			errPlat := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := neon.NewAccount(ctx, "neon", &neon.AccountArgs{
					OrgID:           "org-test",
					DefaultRegionID: "aws-us-east-1",
				})
				return err
			}, pulumi.WithMocks("platform", "platform", platMocks))

			errShared := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := openbase.LookupPlatform(ctx)
				if err != nil {
					return err
				}
				_, err = neon.NewProject(ctx, "neon", &neon.ProjectArgs{
					Account: neon.LookupAccount(plat, "neon"),
				})
				return err
			}, pulumi.WithMocks("storefront-shared", "shared", sharedMocks))

			errProd := pulumi.RunErr(func(ctx *pulumi.Context) error {
				shared, err := openbase.LookupShared(ctx)
				if err != nil {
					return err
				}
				db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
					Project: neon.LookupProject(shared, "neon"),
				})
				if err != nil {
					return err
				}
				db.DatabaseURL.ApplyT(func(v string) string { pooledCh <- v; return v })
				db.DirectURL.ApplyT(func(v string) string { directCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "prod", prodMocks))

			// Assert.
			requireNeonNoErr(t, errPlat)
			requireNeonNoErr(t, errShared)
			requireNeonNoErr(t, errProd)
			sharedMocks.assertCount(t, "neon:index/project:Project", 1)
			prodMocks.assertCount(t, "neon:index/branch:Branch", 1)
			prodMocks.assertCount(t, "neon:index/endpoint:Endpoint", 1)
			prodMocks.assertCount(t, "neon:index/role:Role", 1)
			prodMocks.assertCount(t, "neon:index/database:Database", 1)
			if pooled := <-pooledCh; !strings.Contains(pooled, "-pooler.neon.tech") {
				t.Fatalf("expected pooled host in DATABASE_URL, got %q", pooled)
			}
			if direct := <-directCh; strings.Contains(direct, "-pooler") {
				t.Fatalf("expected unpooled host in DIRECT_URL, got %q", direct)
			}
		})

		t.Run("when branching a preview Database from dev, then it inherits parent Role/Database without recreating them", func(t *testing.T) {
			// Arrange.
			mocks := newNeonMocks()
			urlCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
					ProjectID: pulumi.String("proj-123"),
					Branch: &core.BranchConfig{
						From:   "dev",
						Source: pulumi.String("br-dev-123"),
					},
				})
				if err != nil {
					return err
				}
				db.DatabaseURL.ApplyT(func(v string) string { urlCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-12", mocks))

			// Assert.
			requireNeonNoErr(t, err)
			mocks.assertCount(t, "neon:index/branch:Branch", 1)
			mocks.assertCount(t, "neon:index/endpoint:Endpoint", 1)
			mocks.assertCount(t, "neon:index/role:Role", 0)
			mocks.assertCount(t, "neon:index/database:Database", 0)
			if got := <-urlCh; !strings.Contains(got, "mock-neon-role-password") {
				t.Fatalf("expected role password in preview URL, got %q", got)
			}
		})

		t.Run("when Branch.Disabled is true on preview", func(t *testing.T) {
			// Arrange.
			mocks := newNeonMocks()
			dbURLCh := make(chan string, 1)
			directURLCh := make(chan string, 1)
			var branchSrc string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
					ProjectID: pulumi.String("proj-123"),
					Branch:    &core.BranchConfig{Disabled: true},
				})
				if err != nil {
					return err
				}
				branchSrc = db.BranchSource()
				res, err := core.ResolveLinks(core.LinkGrantContext{
					Ctx:         ctx,
					Environment: core.Environment("preview-pr-7"),
				}, []core.Resource{db})
				if err != nil {
					return err
				}
				res.Bindings.Secrets["DATABASE_URL"].ApplyT(func(v string) string { dbURLCh <- v; return v })
				res.Bindings.Secrets["DIRECT_URL"].ApplyT(func(v string) string { directURLCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-7", mocks))
			requireNeonNoErr(t, err)
			dbURL := <-dbURLCh
			directURL := <-directURLCh

			t.Run("then BranchSource is empty and no parent StackReference is opened", func(t *testing.T) {
				// Assert.
				if branchSrc != "" {
					t.Fatalf("expected empty BranchSource when Disabled, got %q", branchSrc)
				}
				mocks.assertCount(t, "pulumi:pulumi:StackReference", 0)
			})

			t.Run("then it provisions a standalone root Role and Database", func(t *testing.T) {
				// Assert.
				mocks.assertCount(t, "neon:index/role:Role", 1)
				mocks.assertCount(t, "neon:index/database:Database", 1)
			})

			t.Run("then Links emit pooled DATABASE_URL and direct DIRECT_URL secret bindings", func(t *testing.T) {
				// Assert.
				if !strings.Contains(dbURL, "-pooler.neon.tech") {
					t.Fatalf("expected pooled DATABASE_URL binding, got %q", dbURL)
				}
				if strings.Contains(directURL, "-pooler") {
					t.Fatalf("expected direct DIRECT_URL binding, got %q", directURL)
				}
			})
		})

		t.Run("when branching a secondary database from a multi-DB dev stack, then parent branchId resolves by matching manifest name", func(t *testing.T) {
			// Arrange.
			mocks := newNeonMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := neon.NewDatabase(ctx, "analytics", &neon.DatabaseArgs{
					ProjectID: pulumi.String("proj-123"),
					Branch:    &core.BranchConfig{PreviewFrom: "dev"},
				})
				return err
			}, pulumi.WithMocks("storefront", "preview-pr-8", mocks))

			// Assert.
			requireNeonNoErr(t, err)
			if got := mocks.lastParentBranchID; got != "br-analytics-dev" {
				t.Fatalf("parentId = %q, want br-analytics-dev", got)
			}
		})

		t.Run("when Project and ProjectID are omitted, then NewDatabase resolves DefaultShared automatically and fails with ErrProjectIDRequired if shared has no neon project", func(t *testing.T) {
			// Arrange / Act.
			errAuto := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, e := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{})
				return e
			}, pulumi.WithMocks("storefront", "dev", newNeonMocks()))

			errMissing := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, e := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{})
				return e
			}, pulumi.WithMocks("storefront", "dev", &emptyStackRefNeonMocks{}))

			// Assert.
			requireNeonNoErr(t, errAuto)
			if !errors.Is(errMissing, neon.ErrProjectIDRequired) {
				t.Fatalf("expected ErrProjectIDRequired when shared stack has no neonProjectId, got %v", errMissing)
			}
		})
	})

	t.Run("given neon.NewProject display name defaults and override", func(t *testing.T) {
		// Arrange.
		orgID := "org-test"

		t.Run("when NeonProjectName is omitted, then the Neon project defaults to <project>", func(t *testing.T) {
			// Arrange.
			defaultMocks := newNeonMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := neon.NewProject(ctx, "db", &neon.ProjectArgs{OrgID: orgID})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", defaultMocks))

			// Assert.
			requireNeonNoErr(t, err)
			if got := defaultMocks.lastProjectName; got != "difflab-io" {
				t.Fatalf("default neon project name = %q, want difflab-io", got)
			}
		})

		t.Run("when NeonProjectName is set explicitly, then the Neon project uses the override", func(t *testing.T) {
			// Arrange.
			overrideMocks := newNeonMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := neon.NewProject(ctx, "db", &neon.ProjectArgs{
					OrgID:           orgID,
					NeonProjectName: "difflab-custom-cluster",
				})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", overrideMocks))

			// Assert.
			requireNeonNoErr(t, err)
			if got := overrideMocks.lastProjectName; got != "difflab-custom-cluster" {
				t.Fatalf("override neon project name = %q, want difflab-custom-cluster", got)
			}
		})
	})
}

// Private helpers ------------------------------------------------------------

type neonMocks struct {
	mu                 sync.Mutex
	counts             map[string]int
	lastProjectName    string
	lastParentBranchID string
}

func newNeonMocks() *neonMocks {
	return &neonMocks{counts: map[string]int{}}
}

func (m *neonMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[a.TypeToken]++
	outs := a.Inputs.Copy()
	switch a.TypeToken {
	case "neon:index/project:Project":
		if n, ok := a.Inputs["name"]; ok && n.IsString() {
			m.lastProjectName = n.StringValue()
		}
		outs["branch"] = resource.NewObjectProperty(resource.PropertyMap{
			"id": resource.NewStringProperty("br-main"),
		})
		outs["regionId"] = resource.NewStringProperty("aws-us-east-1")
	case "neon:index/branch:Branch":
		if p, ok := a.Inputs["parentId"]; ok && p.IsString() {
			m.lastParentBranchID = p.StringValue()
		}
	case "neon:index/endpoint:Endpoint":
		outs["host"] = resource.NewStringProperty("ep-test.neon.tech")
		outs["hostPooler"] = resource.NewStringProperty("ep-test-pooler.neon.tech")
	case "pulumi:pulumi:StackReference":
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
			"neonOrgId":           resource.NewStringProperty("org-test"),
			"neonDefaultRegionId": resource.NewStringProperty("aws-us-east-1"),
			"neonProjectId":       resource.NewStringProperty("proj-from-ref"),
			"neonDefaultBranchId": resource.NewStringProperty("br-main-ref"),
			"branchId":            resource.NewStringProperty("br-primary-dev"),
			core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
				"resources": resource.NewObjectProperty(resource.PropertyMap{
					"analytics": resource.NewObjectProperty(resource.PropertyMap{
						"kind": resource.NewStringProperty("neon-database"),
						"attributes": resource.NewObjectProperty(resource.PropertyMap{
							"branchId": resource.NewStringProperty("br-analytics-dev"),
						}),
					}),
				}),
			}),
		})
	}
	return a.Name + "_id", outs, nil
}

func (*neonMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}

func (m *neonMocks) assertCount(t *testing.T, typeToken string, want int) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	if got := m.counts[typeToken]; got != want {
		t.Fatalf("resource count for %s = %d, want %d", typeToken, got, want)
	}
}

func requireNeonNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

type emptyStackRefNeonMocks struct{}

func (*emptyStackRefNeonMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	outs := a.Inputs.Copy()
	if a.TypeToken == "pulumi:pulumi:StackReference" {
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{})
	}
	return a.Name + "_id", outs, nil
}

func (*emptyStackRefNeonMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}
