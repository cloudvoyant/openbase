package core_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

func TestLinksAndTags(t *testing.T) {
	t.Run("given linked core.CustomStateful and core.CustomStateless specs", func(t *testing.T) {
		t.Run("when registering a preview consumer linked to multiple stateful resources, then tags, GCP labels, attributes, and GrantAccess resolve without collisions", func(t *testing.T) {
			// Arrange.
			var stateMeta, appMeta core.ResourceMeta
			var gcpLabels pulumi.StringMap
			grantedCh := make(chan string, 2)
			attrCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				dbA, err := newLinkedTestStateful(ctx, "db-primary", grantedCh)
				if err != nil {
					return err
				}
				dbB, err := newLinkedTestStateful(ctx, "db-analytics", grantedCh)
				if err != nil {
					return err
				}
				stateMeta = dbA.OpenBaseMeta()
				gcpLabels = core.GCPLabels(stateMeta, map[string]string{"openbase.io/custom": "v1"})
				api, err := core.NewCustomStateless(ctx, "api", &core.CustomStatelessArgs{
					ProjectName: "orders",
					Environment: "preview-pr-7",
					Links:       []core.Resource{dbA, dbB},
				})
				if err != nil {
					return err
				}
				appMeta = api.OpenBaseMeta()
				dbA.Link().Attributes["host"].ApplyT(func(v string) string { attrCh <- v; return v })
				return nil
			}, pulumi.WithMocks("orders", "preview-pr-7", &noopMocks{}))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "pr-7", stateMeta.Tags[core.TagPreviewID])
			require.Equal(t, "true", stateMeta.Tags[core.TagStateful])
			require.Equal(t, "false", appMeta.Tags[core.TagStateful])
			require.NotNil(t, gcpLabels["openbase-preview-id"])
			require.Equal(t, "orders-preview-pr-7-api", <-grantedCh)
			require.Equal(t, "orders-preview-pr-7-api", <-grantedCh)
			require.Equal(t, "db.internal", <-attrCh)
		})

		t.Run("when linking duplicate kinds with caller overrides", func(t *testing.T) {
			// Arrange.
			primaryDBCh := make(chan string, 1)
			analyticsDBCh := make(chan string, 1)
			bucketCh := make(chan string, 1)
			overrideCh := make(chan string, 1)
			var plainKeys, secretKeys map[string]bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				dbA, err := newBindingTestStateful(ctx, "db", "neon-database", nil, map[string]string{
					"DATABASE_URL": "postgres://primary",
					"DIRECT_URL":   "postgres://primary-direct",
				})
				if err != nil {
					return err
				}
				dbB, err := newBindingTestStateful(ctx, "analytics", "neon-database", nil, map[string]string{
					"DATABASE_URL": "postgres://analytics",
				})
				if err != nil {
					return err
				}
				bkt, err := newBindingTestStateful(ctx, "artifacts", "gcp-bucket", map[string]string{
					"STORAGE_BUCKET": "orders-dev-artifacts",
				}, nil)
				if err != nil {
					return err
				}
				resolved, err := core.ResolveLinks(core.LinkGrantContext{
					Ctx:          ctx,
					ConsumerName: "orders-dev-web",
					Environment:  core.EnvDev,
				}, []core.Resource{dbA, dbB, bkt})
				if err != nil {
					return err
				}
				plain, secrets := core.MergeLinkBindings(
					resolved.Bindings,
					map[string]pulumi.StringInput{
						"STORAGE_BUCKET": pulumi.String("caller-bucket"),
						"DIRECT_URL":     pulumi.String("postgres://caller-plain-direct"),
					},
					map[string]pulumi.StringInput{
						"DATABASE_URL": pulumi.String("postgres://caller-secret"),
					},
				)
				plainKeys, secretKeys = mapKeySet(plain), mapKeySet(secrets)
				secrets["DATABASE_URL"].ApplyT(func(v string) string { primaryDBCh <- v; return v })
				secrets["ANALYTICS_DATABASE_URL"].ApplyT(func(v string) string { analyticsDBCh <- v; return v })
				plain["STORAGE_BUCKET"].ApplyT(func(v string) string { bucketCh <- v; return v })
				plain["DIRECT_URL"].ApplyT(func(v string) string { overrideCh <- v; return v })
				return nil
			}, pulumi.WithMocks("orders", "dev", &noopMocks{}))
			require.NoError(t, err)
			primaryDB := <-primaryDBCh
			analyticsDB := <-analyticsDBCh
			bucketVal := <-bucketCh
			directOverride := <-overrideCh

			t.Run("then duplicate kinds are disambiguated with normalized name prefixes", func(t *testing.T) {
				// Assert.
				require.Equal(t, "postgres://analytics", analyticsDB)
			})

			t.Run("then caller Env and Secrets overrides win and clear opposite-visibility entries", func(t *testing.T) {
				// Assert.
				require.Equal(t, "postgres://caller-secret", primaryDB)
				require.Equal(t, "caller-bucket", bucketVal)
				require.Equal(t, "postgres://caller-plain-direct", directOverride)
				require.True(t, plainKeys["DIRECT_URL"])
				require.False(t, secretKeys["DIRECT_URL"])
			})
		})

		t.Run("when two linked resources share the same name and emit the same binding key, then ResolveLinks fails with ErrDuplicateLinkBinding", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				r1, err := core.NewCustomStateless(ctx, "peer-a", &core.CustomStatelessArgs{
					Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
						return core.PeerServiceBindings("peer-a", pulumi.String("https://a1.local").ToStringOutput()), nil
					},
				})
				if err != nil {
					return err
				}
				_, err = core.ResolveLinks(core.LinkGrantContext{Ctx: ctx, Environment: core.EnvDev}, []core.Resource{r1, r1})
				return err
			}, pulumi.WithMocks("orders", "dev", &noopMocks{}))

			// Assert.
			require.ErrorIs(t, err, core.ErrDuplicateLinkBinding)
		})
	})

	t.Run("given core.Visibility parsing", func(t *testing.T) {
		t.Run("when empty, public, authenticated, internal, or private is passed, then ParseVisibility returns the normalized Visibility", func(t *testing.T) {
			// Arrange / Act / Assert.
			v, err := core.ParseVisibility("")
			require.NoError(t, err)
			require.Equal(t, core.VisibilityPublic, v)
			for _, want := range []core.Visibility{core.VisibilityPublic, core.VisibilityAuthenticated, core.VisibilityInternal, core.VisibilityPrivate} {
				got, parseErr := core.ParseVisibility(want)
				require.NoError(t, parseErr)
				require.Equal(t, want, got)
			}
		})

		t.Run("when an unsupported visibility is passed, then ParseVisibility returns ErrInvalidVisibility", func(t *testing.T) {
			// Arrange / Act.
			_, err := core.ParseVisibility("dmz")

			// Assert.
			require.ErrorIs(t, err, core.ErrInvalidVisibility)
		})
	})

	t.Run("given core.BranchConfig resolution across tiers", func(t *testing.T) {
		// Arrange.
		dbDefaults := core.BranchDefaults{StageFromProd: true, PreviewFromDev: true}
		bucketDefaults := core.BranchDefaults{StageFromProd: false, PreviewFromDev: true}

		t.Run("when BranchConfig is nil on stage and preview", func(t *testing.T) {
			// Act.
			stageDB := core.ResolveBranchConfig(nil, core.EnvStage, "orders", nil, dbDefaults)
			prevDB := core.ResolveBranchConfig(nil, core.Environment("preview-pr-1"), "orders", nil, dbDefaults)
			stageBkt := core.ResolveBranchConfig(nil, core.EnvStage, "orders", nil, bucketDefaults)
			prevBkt := core.ResolveBranchConfig(nil, core.Environment("preview-pr-1"), "orders", nil, bucketDefaults)

			t.Run("then database defaults branch stage from prod and preview from dev", func(t *testing.T) {
				// Assert.
				require.Equal(t, "prod", stageDB.From)
				require.Equal(t, "dev", prevDB.From)
			})

			t.Run("then storage defaults leave stage empty and branch preview from dev", func(t *testing.T) {
				// Assert.
				require.Empty(t, stageBkt.From)
				require.Equal(t, "dev", prevBkt.From)
			})
		})

		t.Run("when BranchConfig sets Disabled, StageFrom, PreviewFrom, or SeedLimits", func(t *testing.T) {
			// Act.
			disabled := core.ResolveBranchConfig(nil, core.Environment("preview-pr-5"), "orders", &core.BranchConfig{
				Disabled: true,
			}, dbDefaults)
			stageSeeded := core.ResolveBranchConfig(nil, core.EnvStage, "orders", &core.BranchConfig{
				StageFrom:   "prod",
				PreviewFrom: "dev",
				Seed:        &core.SeedLimits{MaxObjects: 250, MaxBytes: 128 << 20},
			}, bucketDefaults)

			t.Run("then Disabled clears From and disables seeding", func(t *testing.T) {
				// Assert.
				require.True(t, disabled.Disabled)
				require.True(t, disabled.SeedDisabled)
				require.Empty(t, disabled.From)
			})

			t.Run("then StageFrom and SeedLimits override tier defaults", func(t *testing.T) {
				// Assert.
				require.Equal(t, "prod", stageSeeded.From)
				require.Equal(t, 250, stageSeeded.MaxObjects)
				require.Equal(t, int64(128<<20), stageSeeded.MaxBytes)
			})
		})

		t.Run("when CustomStateful configures BranchConfig vs Disabled", func(t *testing.T) {
			// Arrange.
			var branchedSrc, disabledSrc string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				a, err := core.NewCustomStateful(ctx, "ledger", &core.CustomStatefulArgs{
					ProjectName: "orders",
					Environment: "preview-pr-9",
					Branch:      &core.BranchConfig{PreviewFrom: "dev"},
				})
				if err != nil {
					return err
				}
				b, err := core.NewCustomStateful(ctx, "empty-ledger", &core.CustomStatefulArgs{
					ProjectName: "orders",
					Environment: "preview-pr-9",
					Branch:      &core.BranchConfig{Disabled: true},
				})
				if err != nil {
					return err
				}
				branchedSrc = a.BranchSource()
				disabledSrc = b.BranchSource()
				return nil
			}, pulumi.WithMocks("orders", "preview-pr-9", &noopMocks{}))
			require.NoError(t, err)

			t.Run("then PreviewFrom sets BranchSource to dev", func(t *testing.T) {
				// Assert.
				require.Equal(t, "dev", branchedSrc)
			})

			t.Run("then Disabled leaves BranchSource empty", func(t *testing.T) {
				// Assert.
				require.Empty(t, disabledSrc)
			})
		})
	})

	t.Run("given parent stacks exporting openbaseManifest and legacy flat outputs", func(t *testing.T) {
		// Arrange.
		mocks := &parentManifestMocks{}

		t.Run("when calling ResolveParentAttr across both stack formats", func(t *testing.T) {
			// Act.
			analyticsCh := make(chan string, 1)
			legacyCh := make(chan string, 1)
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				multiSR, err := pulumi.NewStackReference(ctx, "multi-ref", &pulumi.StackReferenceArgs{
					Name: pulumi.String("cloudvoyant/orders/dev"),
				})
				if err != nil {
					return err
				}
				legacySR, err := pulumi.NewStackReference(ctx, "legacy-ref", &pulumi.StackReferenceArgs{
					Name: pulumi.String("cloudvoyant/legacy/dev"),
				})
				if err != nil {
					return err
				}
				core.ResolveParentAttr(multiSR, "neon-database", "analytics", "branchId", "branchId").ApplyT(func(v string) string {
					analyticsCh <- v
					return v
				})
				core.ResolveParentAttr(legacySR, "neon-database", "db", "branchId", "branchId").ApplyT(func(v string) string {
					legacyCh <- v
					return v
				})
				return nil
			}, pulumi.WithMocks("orders", "preview-pr-42", mocks))
			require.NoError(t, err)
			analyticsBranch := <-analyticsCh
			legacyBranch := <-legacyCh

			t.Run("then a multi-resource stack returns the matching openbaseManifest entry", func(t *testing.T) {
				// Assert.
				require.Equal(t, "br-analytics-dev", analyticsBranch)
			})

			t.Run("then a legacy stack falls back to the flat stack output", func(t *testing.T) {
				// Assert.
				require.Equal(t, "br-legacy-flat", legacyBranch)
			})
		})
	})
}

// Private helpers ------------------------------------------------------------

func newLinkedTestStateful(ctx *pulumi.Context, name string, grantedCh chan<- string) (*core.CustomStateful, error) {
	return core.NewCustomStateful(ctx, name, &core.CustomStatefulArgs{
		ProjectName: "orders",
		Repo:        "cloudvoyant/orders",
		Environment: "preview-pr-7",
		Kind:        "postgres",
		Branch:      &core.BranchConfig{From: "dev"},
		Attributes:  map[string]pulumi.StringInput{"host": pulumi.String("db.internal")},
		GrantAccess: func(g core.LinkGrantContext) error {
			grantedCh <- g.ConsumerName
			return nil
		},
	})
}

func newBindingTestStateful(ctx *pulumi.Context, name, kind string, envVals, secretVals map[string]string) (*core.CustomStateful, error) {
	return core.NewCustomStateful(ctx, name, &core.CustomStatefulArgs{
		ProjectName: "orders",
		Environment: "dev",
		Kind:        kind,
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			envOut := map[string]pulumi.StringOutput{}
			for k, v := range envVals {
				envOut[k] = pulumi.String(v).ToStringOutput()
			}
			secOut := map[string]pulumi.StringOutput{}
			for k, v := range secretVals {
				secOut[k] = pulumi.String(v).ToStringOutput()
			}
			return core.LinkBindings{Env: envOut, Secrets: secOut}, nil
		},
	})
}

func mapKeySet(m map[string]pulumi.StringOutput) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

type parentManifestMocks struct{}

func (*parentManifestMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	outs := a.Inputs.Copy()
	if a.TypeToken == "pulumi:pulumi:StackReference" {
		if a.Inputs["name"].StringValue() == "cloudvoyant/orders/dev" {
			outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
				"branchId": resource.NewStringProperty("br-primary-dev"),
				core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
					"resources": resource.NewObjectProperty(resource.PropertyMap{
						"db": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("neon-database"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"branchId": resource.NewStringProperty("br-primary-dev"),
							}),
						}),
						"analytics": resource.NewObjectProperty(resource.PropertyMap{
							"kind": resource.NewStringProperty("neon-database"),
							"attributes": resource.NewObjectProperty(resource.PropertyMap{
								"branchId": resource.NewStringProperty("br-analytics-dev"),
							}),
						}),
					}),
				}),
			})
		} else {
			outs["outputs"] = resource.NewObjectProperty(resource.PropertyMap{
				"branchId": resource.NewStringProperty("br-legacy-flat"),
			})
		}
	}
	return a.Name + "_id", outs, nil
}

func (*parentManifestMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}
