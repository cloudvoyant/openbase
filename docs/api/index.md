---
title: API Reference
order: 6
---

# API Reference

Complete Go API reference for OpenBase (`github.com/cloudvoyant/openbase/libs/components`).

## Packages

- [OpenBase Portable Components (`libs/components/openbase`)](./openbase.md) — `ManagedCluster`, `Kubeconfig`, `Project`, `Service`, `SandboxPool`, and memoized stack lookups (`LookupPlatform`, `LookupShared`, `LookupEnv`).
- [Core & Root (`libs/components`, `libs/components/core`)](#root-package-libscomponents) — Memoized cross-stack lookups (`DefaultPlatform`, `DefaultShared`, `LookupPlatform`, `LookupShared`, `LookupEnv`), `ClusterTarget`, resource interfaces (`ServiceResource`), 4-tier `Visibility`, `BranchConfig`, and `LinkBindings`.
- [GCP (`libs/components/gcp`)](./gcp.md) — `Account` (with `Budgets`), `GKECluster`, `Secret`, `Project`, `CloudLoadBalancer`, `CloudRunService`, `Bucket`, `FederatedIdentity`, `WIFBroker`.
- [Vercel (`libs/components/vercel`)](./vercel.md) — `Account`, `Project`, `WebApp`, `CDNConfig`, `BlobStore`.
- [Neon (`libs/components/neon`)](./neon.md) — `Account`, `Project`, `Database`.
- [Kinde (`libs/components/kinde`)](./kinde.md) — `Account`, `Project`, `OidcApp`, `EnvironmentCredentials`.
- [Kubernetes (`libs/components/k8s`)](./k8s.md) — `Cluster`, `LookupCluster`, `Service`, `LookupService`, `SandboxPool`, `LookupSandboxPool`, `AuthConfig`, `GatewayConfig`, `ResourceLimits`, `ScaleConfig`, `Toleration`.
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

Creates (or returns the per-`*pulumi.Context` memoized) Pulumi `StackReference` to an organization platform stack. Defaults to `<org>/openbase/platform` (`ctx.Organization()` or `"organization"`), overridable via `openbase:platformStack`, `OPENBASE_PLATFORM_STACK`, or an explicit `stackRef` argument.

### `LookupShared`

```go
func LookupShared(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error)
```

Creates a Pulumi `StackReference` to a repository's shared stack. Defaults to `<org>/<project>-shared/shared`. Pass an optional `stackRef` to override.

### `LookupEnv`

```go
type LookupOption func(*lookupConfig)
func WithEnv(env string) LookupOption
func WithStackRef(stackRef string) LookupOption
func LookupEnv(ctx *pulumi.Context, project string, opts ...LookupOption) (*core.ScopeRef, error)
```

Creates a `core.ScopeRef` targeting another OpenBase project's environment stack on the shared Pulumi backend. Default tier mapping: `prod -> prod`, `stage -> stage`, `dev -> dev`, `preview-* -> dev`. Pass `openbase.WithEnv(...)` for coordinated cross-repo preview overrides or `openbase.WithStackRef(...)` for an explicit `<org>/<project>/<stack>` coordinate.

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
| `ServiceResource` | Embeds `StatelessResource`, `ServiceURL() pulumi.StringOutput`, `ServiceVisibility() Visibility` | Compute services exposing a URL and 4-tier `Visibility` (`public`, `authenticated`, `internal`, `private`). |
| `StatefulResource` | Embeds `Resource`, `BranchSource() string` | Persistent data stores with protection and `BranchConfig` lifecycles. |
| `IdentityBroker` | `BrokerProvider() string`, `ResolvePrincipal(ctx, meta, sub) (PrincipalGrant, error)` | Translates external OIDC workload subjects into federated cloud principals. |

### `Visibility`

```go
type Visibility string

const (
	VisibilityPublic        Visibility = "public"
	VisibilityAuthenticated Visibility = "authenticated"
	VisibilityInternal      Visibility = "internal"
	VisibilityPrivate       Visibility = "private"
)

func ParseVisibility(raw Visibility) (Visibility, error)
```

Validates the 4-tier compute exposure contract across `k8s.Service`, `gcp.CloudRunService`, `vercel.WebApp`, and `synthetic.Service` (empty defaults to `VisibilityPublic`; invalid values return `ErrInvalidVisibility`).

### `LinkBindings` & `ResolveLinks`

```go
type LinkBindings struct {
	Env     map[string]pulumi.StringOutput
	Secrets map[string]pulumi.StringOutput
}

type LinkResolution struct {
	Principals map[string]pulumi.StringOutput
	Bindings   LinkBindings
}

func ResolveLinks(grantCtx LinkGrantContext, links []Resource) (LinkResolution, error)
func MergeLinkBindings(bindings LinkBindings, callerEnv, callerSecrets map[string]pulumi.StringInput) (plain, secrets map[string]pulumi.StringOutput)
func PeerServiceBindings(name string, url pulumi.StringOutput) LinkBindings
```

`ResolveLinks` resolves federated principals, executes `GrantAccess`, and merges default `Bindings` emitted by linked resources (disambiguating duplicate kinds with `<UPPER_NAME>_` prefixes and rejecting same-name key collisions with `ErrDuplicateLinkBinding`). `MergeLinkBindings` overlays caller `Env` and `Secrets` so caller values always win.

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
| `Bindings` | `func(LinkGrantContext) (LinkBindings, error)` | No | Callback returning default runtime `Env` and `Secrets` bindings for linked consumers. |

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
| `Branch` | `*BranchConfig` | No | Cross-environment branching configuration (`From`, `StageFrom`, `PreviewFrom`, `Disabled`, `StackRef`, `Source`, `Seed`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection / backup policy. |
| `Links` | `[]Resource` | No | Upstream OpenBase resources linked to this component. |
| `Attributes` | `map[string]pulumi.StringInput` | No | Custom key/value outputs exported into `openbaseManifest`. |
| `GrantAccess` | `func(LinkGrantContext) error` | No | Callback invoked by `ResolveLinks` to grant consumer access. |
| `Bindings` | `func(LinkGrantContext) (LinkBindings, error)` | No | Callback returning default runtime `Env` and `Secrets` bindings for linked consumers. |

### `BranchConfig` & `SeedLimits`

Unified cross-environment data lineage struct shared by `neon.DatabaseArgs.Branch`, `gcp.BucketArgs.Branch`, `vercel.BlobStoreArgs.Branch`, `synthetic.StorageArgs.Branch`, and `core.CustomStatefulArgs.Branch`:

| Field (`BranchConfig`) | Type | Description |
| --- | --- | --- |
| `From` | `string` | Direct parent environment override (`"dev"`, `"stage"`, or `"prod"` distinct from target). |
| `StageFrom` | `string` | Declarative parent environment when stack is `stage` (defaults to `"prod"` on DBs, `""` on object stores). |
| `PreviewFrom` | `string` | Declarative parent environment when stack is `preview-*` (defaults to `"dev"`). |
| `Disabled` | `bool` | Explicitly disables tier-default branching and eager seeding to create an empty standalone store or root branch. |
| `StackRef` | `string` | Explicit parent Pulumi `StackReference` override (`"<org>/<project>/<parent>"`). |
| `Source` | `pulumi.StringInput` | Explicit raw upstream native identifier override (Neon branch ID, GCS bucket name, or Blob RW token). |
| `Seed` | `*SeedLimits` | Optional eager copy caps (`MaxObjects`, `MaxBytes`) for non-CoW storage resources. |

> **Deprecated:** `core.SeedConfig` remains available temporarily on `gcp.BucketArgs.Seed` for `difflab-io` compatibility (removal tracked in `DIFF-451`).
