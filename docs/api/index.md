---
title: API Reference
order: 6
---

# API Reference

Complete Go API reference for OpenBase (`github.com/cloudvoyant/openbase/libs/components`).

## Packages

- [Core & Root (`libs/components`, `libs/components/core`)](#root-package-libscomponents) — Cross-stack lookups, resource interfaces, custom escape-hatch constructors, links, and seed config.
- [GCP (`libs/components/gcp`)](./gcp.md) — `Account`, `Project`, `CloudLoadBalancer`, `CloudRunService`, `Bucket`, `FederatedIdentity`, `WIFBroker`.
- [Vercel (`libs/components/vercel`)](./vercel.md) — `Account`, `Project`, `WebApp`, `CDNConfig`, `BlobStore`.
- [Neon (`libs/components/neon`)](./neon.md) — `Account`, `Project`, `Database`.
- [Kinde (`libs/components/kinde`)](./kinde.md) — `Account`, `Project`, `OidcApp`, `EnvironmentCredentials`.
- [Synthetic (`libs/components/synthetic`)](./synthetic.md) — Deterministic offline `Service` and `Storage` test doubles.

---

## Root Package (`libs/components`)

```go
import openbase "github.com/cloudvoyant/openbase/libs/components"
```

### `LookupPlatform`

```go
func LookupPlatform(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error)
```

Creates a Pulumi `StackReference` to an organization platform stack. Defaults to `<org>/platform/platform` (`ctx.Organization()` or `"organization"`). Pass an optional `stackRef` to override.

### `LookupShared`

```go
func LookupShared(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error)
```

Creates a Pulumi `StackReference` to a repository's shared stack. Defaults to `<org>/<project>-shared/shared`. Pass an optional `stackRef` to override.

### `SupportedEnvironments`

```go
func SupportedEnvironments() []string
```

Returns `["shared", "dev", "stage", "prod", "preview-<slug>"]`.

---

## Core Package (`libs/components/core`)

```go
import "github.com/cloudvoyant/openbase/libs/components/core"
```

### Resource Interfaces

| Interface | Methods | Purpose |
| --- | --- | --- |
| `AccountResource` | `OpenBaseAccount() AccountInfo`, `Link() LinkDescriptor` | Organization-level account foundations (`infra/platform`). |
| `Resource` | `OpenBaseMeta() ResourceMeta`, `Link() LinkDescriptor` | Base contract for all project and environment resources. |
| `StatelessResource` | Embeds `Resource` | Compute, routing, and OIDC resources without persistent state. |
| `StatefulResource` | Embeds `Resource`, `BranchSource() string` | Persistent data stores with protection and `BranchFrom` lifecycles. |
| `IdentityBroker` | `BrokerProvider() string`, `ResolvePrincipal(ctx, meta, sub) (PrincipalGrant, error)` | Translates external OIDC workload subjects into federated cloud principals. |

### `NewCustomStateless`

```go
func NewCustomStateless(ctx *pulumi.Context, name string, args *CustomStatelessArgs, opts ...pulumi.ResourceOption) (*CustomStateless, error)
```

| Field (`CustomStatelessArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()` in canonical naming and `openbase.io/*` tags. |
| `Repo` | `string` | No | Source repository slug recorded in resource tags. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`shared`, `dev`, `stage`, `prod`, `preview-<slug>`). |
| `Kind` | `string` | No | Resource kind stored in `openbaseManifest` (defaults to `"custom-stateless"`). |
| `Links` | `[]Resource` | No | Upstream OpenBase resources linked to this component. |
| `Attributes` | `map[string]pulumi.StringInput` | No | Custom key/value outputs exported into `openbaseManifest`. |
| `GrantAccess` | `func(LinkGrantContext) error` | No | Callback invoked by `ResolveLinks` when another resource links to this component. |

### `NewCustomStateful`

```go
func NewCustomStateful(ctx *pulumi.Context, name string, args *CustomStatefulArgs, opts ...pulumi.ResourceOption) (*CustomStateful, error)
```

| Field (`CustomStatefulArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()` in canonical naming and tags. |
| `Repo` | `string` | No | Source repository slug recorded in resource tags. |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `Kind` | `string` | No | Resource kind stored in `openbaseManifest` (defaults to `"custom-stateful"`). |
| `BranchFrom` | `string` | No | Parent environment stack to branch from (`"prod"` on `stage`, `"dev"` on `preview-*`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection / backup policy. |
| `Links` | `[]Resource` | No | Upstream OpenBase resources linked to this component. |
| `Attributes` | `map[string]pulumi.StringInput` | No | Custom key/value outputs exported into `openbaseManifest`. |
| `GrantAccess` | `func(LinkGrantContext) error` | No | Callback invoked by `ResolveLinks` to grant consumer access. |

### `SeedConfig`

Shared configuration struct used by `gcp.BucketArgs.Seed` and `vercel.BlobStoreArgs.Seed` to control eager `BranchFrom` seeding on preview/stage creation:

| Field (`SeedConfig`) | Type | Description |
| --- | --- | --- |
| `Disabled` | `bool` | Disables eager object seeding even when `BranchFrom` is set. |
| `Source` | `pulumi.StringInput` | Explicit source bucket name or token override instead of reading the parent stack output. |
| `MaxObjects` | `int` | Maximum number of objects to copy during initial seed. |
| `MaxBytes` | `int64` | Maximum total bytes to copy during initial seed. |
