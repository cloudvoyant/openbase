package core_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

func TestScopeUnit(t *testing.T) {
	t.Run("given per-ctx memoized DefaultPlatform and DefaultShared", func(t *testing.T) {
		t.Run("when called multiple times in the same pulumi.Run", func(t *testing.T) {
			// Arrange.
			mocks := &scopeUnitMocks{manifest: singleClusterManifest("gcp-shared", false)}
			var p1, p2, s1, s2 *core.ScopeRef

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				var err error
				p1, err = core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				p2, err = core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				s1, err = core.DefaultShared(ctx)
				if err != nil {
					return err
				}
				s2, err = core.DefaultShared(ctx)
				return err
			}, pulumi.WithMocks("difflab-io", "dev", mocks))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			t.Run("then only one platform and one shared StackReference are created and reused", func(t *testing.T) {
				// Assert.
				if p1 != p2 || s1 != s2 {
					t.Fatalf("expected identical cached ScopeRef pointers across repeated calls")
				}
				if p1.StackName() != "organization/openbase/platform" {
					t.Fatalf("DefaultPlatform stack = %q, want organization/openbase/platform", p1.StackName())
				}
				if s1.StackName() != "organization/difflab-io-shared/shared" {
					t.Fatalf("DefaultShared stack = %q, want organization/difflab-io-shared/shared", s1.StackName())
				}
				if mocks.stackRefCount != 2 {
					t.Fatalf("StackReference count = %d, want 2", mocks.stackRefCount)
				}
			})
		})

		t.Run("when OPENBASE_PLATFORM_STACK overrides the default coordinate, then DefaultPlatform uses the override", func(t *testing.T) {
			// Arrange.
			t.Setenv(core.PlatformStackEnvVar, "organization/platform/platform")
			mocks := &scopeUnitMocks{manifest: singleClusterManifest("gcp-shared", false)}
			var got string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				got = plat.StackName()
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != "organization/platform/platform" {
				t.Fatalf("DefaultPlatform stack = %q, want organization/platform/platform", got)
			}
		})
	})

	t.Run("given multiple clusters in openbaseManifest", func(t *testing.T) {
		t.Run("when exactly one cluster is marked Default: true, then unnamed lookup resolves that cluster", func(t *testing.T) {
			// Arrange.
			mocks := &scopeUnitMocks{manifest: multiClusterManifest(true, false)}
			ch := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, nil, "clusterId", "").ApplyT(func(v string) string {
					ch <- v
					return v
				})
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := <-ch; got != "cloudvoyant-gcp-shared" {
				t.Fatalf("resolved clusterId = %q, want cloudvoyant-gcp-shared", got)
			}
		})

		t.Run("when no cluster is marked Default: true, then unnamed lookup fails with ErrAmbiguousResource", func(t *testing.T) {
			// Arrange.
			mocks := &scopeUnitMocks{manifest: multiClusterManifest(false, false)}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				ctx.Export("cid", plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, nil, "clusterId", ""))
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			if !errors.Is(err, core.ErrAmbiguousResource) {
				t.Fatalf("expected ErrAmbiguousResource, got %v", err)
			}
		})

		t.Run("when two clusters are marked Default: true, then unnamed lookup fails with ErrMultipleDefaultClusters", func(t *testing.T) {
			// Arrange.
			mocks := &scopeUnitMocks{manifest: multiClusterManifest(true, true)}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				ctx.Export("cid", plat.ManifestKindsAttr([]string{"openbase-cluster", "k8s-cluster"}, nil, "clusterId", ""))
				return nil
			}, pulumi.WithMocks("difflab-io", "dev", mocks))

			// Assert.
			if !errors.Is(err, core.ErrMultipleDefaultClusters) {
				t.Fatalf("expected ErrMultipleDefaultClusters, got %v", err)
			}
		})
	})

	t.Run("given cluster registration and cross-tier conflict checks", func(t *testing.T) {
		t.Run("when registering duplicate names or multiple defaults in one stack", func(t *testing.T) {
			// Act.
			errDup := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if err := core.RecordClusterRegistration(ctx, "gcp-shared", true); err != nil {
					return err
				}
				return core.RecordClusterRegistration(ctx, "gcp-shared", false)
			}, pulumi.WithMocks("openbase", "platform", &scopeUnitMocks{}))

			errMultiDef := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if err := core.RecordClusterRegistration(ctx, "gcp-shared", true); err != nil {
					return err
				}
				return core.RecordClusterRegistration(ctx, "aws-prod", true)
			}, pulumi.WithMocks("openbase", "platform", &scopeUnitMocks{}))

			t.Run("then duplicate cluster name fails with ErrDuplicateClusterName", func(t *testing.T) {
				// Assert.
				if !errors.Is(errDup, core.ErrDuplicateClusterName) {
					t.Fatalf("expected ErrDuplicateClusterName, got %v", errDup)
				}
			})

			t.Run("then second Default: true fails with ErrMultipleDefaultClusters", func(t *testing.T) {
				// Assert.
				if !errors.Is(errMultiDef, core.ErrMultipleDefaultClusters) {
					t.Fatalf("expected ErrMultipleDefaultClusters, got %v", errMultiDef)
				}
			})
		})

		t.Run("when a dedicated shared cluster uses the same name as a platform cluster, then CheckCrossTierClusterConflict fails with ErrDuplicateClusterName", func(t *testing.T) {
			// Arrange.
			mocks := &scopeUnitMocks{manifest: singleClusterManifest("gcp-shared", true)}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				plat, err := core.DefaultPlatform(ctx)
				if err != nil {
					return err
				}
				checked := core.CheckCrossTierClusterConflict(plat, "gcp-shared", pulumi.String("ok").ToStringOutput())
				ctx.Export("checked", checked)
				return nil
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			if !errors.Is(err, core.ErrDuplicateClusterName) {
				t.Fatalf("expected ErrDuplicateClusterName on cross-tier collision, got %v", err)
			}
		})
	})
}

// Private helpers ------------------------------------------------------------

type scopeUnitMocks struct {
	mu            sync.Mutex
	stackRefCount int
	manifest      resource.PropertyValue
}

func (m *scopeUnitMocks) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := args.Inputs.Copy()
	if args.TypeToken == "pulumi:pulumi:StackReference" {
		m.stackRefCount++
		outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
			core.ManifestOutputKey: m.manifest,
		})
	}
	return args.Name + "-id", outs, nil
}

func (*scopeUnitMocks) Call(args pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return args.Args, nil
}

func singleClusterManifest(name string, isDefault bool) resource.PropertyValue {
	defStr := "false"
	if isDefault {
		defStr = "true"
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		"org": resource.NewStringProperty("cloudvoyant"),
		"resources": resource.NewObjectProperty(resource.PropertyMap{
			resource.PropertyKey(name): resource.NewObjectProperty(resource.PropertyMap{
				"kind": resource.NewStringProperty("openbase-cluster"),
				"attributes": resource.NewObjectProperty(resource.PropertyMap{
					"clusterId": resource.NewStringProperty("cloudvoyant-" + name),
					"default":   resource.NewStringProperty(defStr),
				}),
			}),
		}),
	})
}

func multiClusterManifest(firstDefault, secondDefault bool) resource.PropertyValue {
	strBool := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		"org": resource.NewStringProperty("cloudvoyant"),
		"resources": resource.NewObjectProperty(resource.PropertyMap{
			"gcp-shared": resource.NewObjectProperty(resource.PropertyMap{
				"kind": resource.NewStringProperty("openbase-cluster"),
				"attributes": resource.NewObjectProperty(resource.PropertyMap{
					"clusterId": resource.NewStringProperty("cloudvoyant-gcp-shared"),
					"default":   resource.NewStringProperty(strBool(firstDefault)),
				}),
			}),
			"aws-prod": resource.NewObjectProperty(resource.PropertyMap{
				"kind": resource.NewStringProperty("openbase-cluster"),
				"attributes": resource.NewObjectProperty(resource.PropertyMap{
					"clusterId": resource.NewStringProperty("cloudvoyant-aws-prod"),
					"default":   resource.NewStringProperty(strBool(secondDefault)),
				}),
			}),
		}),
	})
}
