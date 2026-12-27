---
title: Defining Stateful Resources
order: 6
---

# Defining Stateful Resources

Stateful resources hold persistent application or user data. Every OpenBase stateful component implements `core.StatefulResource`, enforcing **tier-aware lifecycle protection** (`prod` and `stage` protected, `preview-<slug>` cleanly destroyable) and **unified cross-environment branching** via `Branch *core.BranchConfig`.

## Built-in stateful components

| Component | Package | Default on `stage` | Default on `preview-*` | Disable branching |
| --- | --- | --- | --- | --- |
| `neon.NewDatabase` | `libs/components/neon` | CoW branch from `prod` (protected) | CoW branch from `dev` | `Branch: &core.BranchConfig{Disabled: true}` |
| `gcp.NewBucket` | `libs/components/gcp` | Empty bucket (protected, versioned) | Eager seed from `dev` (bounded by `Seed`) | `Branch: &core.BranchConfig{Disabled: true}` |
| `vercel.NewBlobStore` | `libs/components/vercel` | Empty store (protected) | Eager seed from `dev` (bounded by `Seed`) | `Branch: &core.BranchConfig{Disabled: true}` |
| `synthetic.NewStorage` | `libs/components/synthetic` | Opt-in via `Branch` | Opt-in via `Branch` | `Branch: &core.BranchConfig{Disabled: true}` |
| `core.NewCustomStateful` | `libs/components/core` | Opt-in via `Branch` | Opt-in via `Branch` | `Branch: &core.BranchConfig{Disabled: true}` |

## Unified `core.BranchConfig` patterns

Consumer `infra/env/main.go` programs always call `NewDatabase`, `NewBucket`, or `NewBlobStore` directly—never a separate branch constructor. Omit `Branch` for tier defaults, or configure `core.BranchConfig` declaratively without `if ctx.Stack()` conditionals:

```go
// 1. Default (zero config — 95% of apps):
//    neon.Database: stage <- prod (CoW), preview-* <- dev (CoW)
//    gcp.Bucket: preview-* <- dev (AfterCreate seed), dev/stage/prod start empty
db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
	Project: neon.LookupProject(shared, "db"),
	APIKey:  neonAPIKey,
})
artifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
})

// 2. Disable preview branching (always start empty):
emptyArtifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch:  &core.BranchConfig{Disabled: true},
})

// 3. Bound preview eager seeding (no-op on dev/stage/prod):
boundedArtifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch: &core.BranchConfig{
		Seed: &core.SeedLimits{MaxObjects: 500, MaxBytes: 250 << 20},
	},
})

// 4. Opt into seeding stage from prod declaratively:
stageSeeded, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch: &core.BranchConfig{
		StageFrom:   "prod",
		PreviewFrom: "dev",
		Seed:        &core.SeedLimits{MaxObjects: 500, MaxBytes: 250 << 20},
	},
})
```

### Multi-resource parent resolution

When branching is active, OpenBase opens a Pulumi `StackReference` to `<org>/<project>/<parent>` (overridable via `Branch.StackRef`) and resolves the parent identifier (`branchId`, `bucketName`, or `blobReadWriteToken`) from the matching component name in `openbaseManifest`, falling back to flat stack outputs on older stacks. Multi-database and multi-bucket stacks branch each resource from its matching parent automatically.

> **Deprecated compatibility shims:** Flat `BranchFrom`, `BranchStackRef`, `ParentBranchID`, and `Seed *core.SeedConfig` remain accepted during migration so existing stacks upgrade with zero breaking diffs.

## Wrapping a custom stateful resource

To integrate a custom data store (for example, Upstash Redis, Firestore, or an S3 bucket) into OpenBase's lifecycle, branching, and `Links` binding system, wrap it with `core.NewCustomStateful`:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func registerCache(ctx *pulumi.Context, env string) (*core.CustomStateful, error) {
	backup := env == "prod" || env == "stage"
	redisURL := pulumi.Sprintf("rediss://cache-%s.acme.io:6379", env)
	return core.NewCustomStateful(ctx, "session-cache", &core.CustomStatefulArgs{
		ProjectName: "storefront",
		Repo:        "acme/storefront",
		Environment: env,
		Kind:        "redis",
		Branch:      &core.BranchConfig{PreviewFrom: "dev"},
		Backup:      &backup,
		Attributes: map[string]pulumi.StringInput{
			"url": redisURL,
		},
		GrantAccess: func(grant core.LinkGrantContext) error {
			// Grant read/write access to linked consumers
			return nil
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Secrets: map[string]pulumi.StringOutput{"REDIS_URL": redisURL},
			}, nil
		},
	})
}
```

## Contract requirements for custom stateful components

When authoring a reusable Go stateful component package:

1. Embed `pulumi.ResourceState` and `core.StatefulMeta` and assert `var _ core.StatefulResource = (*MyStore)(nil)`.
2. Normalize `Branch *core.BranchConfig` with `core.ResolveBranchConfig(...)` and call `core.InitStateful(...)` so invalid branch parents fail fast during `pulumi preview`.
3. Honor `meta.Protected` (`true` on `prod` and `stage`) by setting `pulumi.Protect(true)` or provider-native deletion protection, and enable clean teardown on `preview-<slug>`.
4. Resolve parent state via `core.ResolveParentAttr(...)` when branching and publish `Bindings` on `LinkDescriptor` so linked services receive standard env/secret variables automatically.
