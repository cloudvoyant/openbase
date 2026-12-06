---
title: Defining Stateful Resources
order: 6
---

# Defining Stateful Resources

Stateful resources hold persistent application or user data. Every OpenBase stateful component implements `core.StatefulResource`, which enforces two non-negotiable rules: **well-defined lifecycles** (deletion protection on `prod` and `stage`, clean teardown on `preview-<slug>`) and **branching support** (`BranchFrom`).

## Built-in stateful components

| Component | Package | Branching mechanism |
| --- | --- | --- |
| `neon.NewDatabase` | `libs/components/neon` | Instant copy-on-write Neon PostgreSQL branch (`prod → stage`, `dev → preview-<slug>`) |
| `gcp.NewBucket` | `libs/components/gcp` | Isolated GCS bucket with server-side eager object seeding on preview creation |
| `vercel.NewBlobStore` | `libs/components/vercel` | Isolated Vercel Blob store with prefix/seeding conventions for preview branches |

## Branching and protection rules

OpenBase validates `BranchFrom` during `pulumi preview`:

- `prod`: Primary stateful root (`BranchFrom: ""`), deletion-protected.
- `stage`: Branches from `prod` (`BranchFrom: "prod"`), deletion-protected.
- `dev`: Independent development root (`BranchFrom: ""`).
- `preview-<slug>`: Branches from `dev` (`BranchFrom: "dev"`), force-destroyable so `pulumi destroy` cleans up cleanly when a PR closes.

## Wrapping a custom stateful resource

To integrate a custom data store (for example, Upstash Redis, Firestore, or an S3 bucket) into OpenBase's lifecycle and manifest system, wrap it with `core.NewCustomStateful`:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func registerCache(ctx *pulumi.Context, env, branchFrom string) (*core.CustomStateful, error) {
	backup := env == "prod" || env == "stage"
	return core.NewCustomStateful(ctx, "session-cache", &core.CustomStatefulArgs{
		ProjectName: "storefront",
		Repo:        "acme/storefront",
		Environment: env,
		Kind:        "redis",
		BranchFrom:  branchFrom,
		Backup:      &backup,
		Attributes: map[string]pulumi.StringInput{
			"url": pulumi.Sprintf("rediss://cache-%s.acme.io:6379", env),
		},
		GrantAccess: func(grant core.LinkGrantContext) error {
			// Grant read/write access to linked consumers
			return nil
		},
	})
}
```

## Contract requirements for custom stateful components

When authoring a reusable Go stateful component package:

1. Embed `pulumi.ResourceState` and `core.StatefulMeta` and assert `var _ core.StatefulResource = (*MyStore)(nil)`.
2. Call `core.InitStateful(...)` to validate `Environment` and `BranchFrom` rules up front during `pulumi preview`.
3. Honor `meta.Protected` (`true` on `prod` and `stage`) by setting Pulumi `pulumi.Protect(true)` or provider-native deletion protection, and enable clean teardown on `preview-<slug>`.
4. Implement data isolation and optional seeding when `BranchFrom != ""` so preview environments never mutate `dev` or `prod` state.
