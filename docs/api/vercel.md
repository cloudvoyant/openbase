---
title: Vercel
order: 3
---

# Vercel API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/vercel"
```

---

## `NewAccount` / `LookupAccount`

```go
func NewAccount(ctx *pulumi.Context, name string, args *AccountArgs, opts ...pulumi.ResourceOption) (*Account, error)
func LookupAccount(plat *core.ScopeRef, name string) *AccountRef
```

Registers team-level Vercel configuration in `infra/platform` and implements `core.OIDCProviderSource` for GCP Workload Identity Federation.

### `AccountArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug. |
| `TeamID` | `string` | Yes | Vercel Team ID (`team_...`). |
| `TeamSlug` | `string` | Yes | Vercel Team URL slug (used for team OIDC issuer URLs). |
| `OIDCIssuerMode` | `string` | No | `"team"` (default) or `"global"` OIDC issuer mode. |
| `BaseDomain` | `string` | No | Base wildcard domain for Vercel deployments (e.g., `"vercel.acme.io"`). |

Outputs: `TeamID`, `TeamSlug`, `BaseDomain`.

---

## `NewProject` / `LookupProject`

```go
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error)
func LookupProject(shared *core.ScopeRef, name string) *ProjectRef
```

Provisions an application's shared Vercel Project, optional `staging` / `dev` `CustomEnvironment`s, domains, protection bypass secret, and preview seed env vars in `infra/shared`.

### `ProjectArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)`. |
| `VercelProjectName` | `string` | No | Explicit Vercel project name override. |
| `TeamID` / `TeamSlug` | `string` | No | Explicit team overrides when `Account` is omitted. |
| `Framework` | `string` | No | Vercel framework preset (e.g., `"nextjs"`, `"sveltekit"`). |
| `RootDirectory` | `string` | No | Monorepo app subdirectory. |
| `BaseDomain` | `string` | No | Base domain override. |
| `DevDomain` / `StageDomain` / `ProdDomain` | `string` | No | Explicit per-environment primary domains. |
| `ExtraDevDomains` / `ExtraStageDomains` / `ExtraProdDomains` | `[]string` | No | Additional custom domains per environment. |
| `EnableDevEnvironment` | `bool` | No | Creates a dedicated `dev` Vercel CustomEnvironment when `true`. |
| `SkipStageEnvironment` | `bool` | No | Skips creating the `staging` Vercel CustomEnvironment when `true`. |
| `DeploymentProtection` | `string` | No | Vercel deployment protection mode. |
| `ProtectionBypassToken` | `string` | No | Optional explicit bypass secret value. |
| `PreviewEnv` / `PreviewSecrets` | `map[string]pulumi.StringInput` | No | Shared preview environment variables seeded on the Vercel Project. |

### `Project` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `ProjectID` | `pulumi.StringOutput` | Vercel Project ID (`prj_...`). |
| `VercelProjectName` | `pulumi.StringOutput` | Vercel Project name. |
| `TeamID` / `TeamSlug` | `pulumi.StringOutput` | Resolved Vercel team identifiers. |
| `DevCustomEnvironmentID` / `StageCustomEnvironmentID` | `pulumi.StringOutput` | CustomEnvironment IDs when enabled. |
| `ProtectionBypassSecret` | `pulumi.StringOutput` | Provisioned deployment protection bypass secret. |
| `DevDomainName` / `StageDomainName` / `ProdDomainName` | `pulumi.StringOutput` | Resolved environment domain names. |

---

## `NewWebApp`

```go
func NewWebApp(ctx *pulumi.Context, name string, args *WebAppArgs, opts ...pulumi.ResourceOption) (*WebApp, error)
```

Deploys a per-environment Vercel application satisfying `core.ServiceResource` with 3-tier `core.Visibility`, scoped environment variables, custom/preview aliases, optional CDN/image optimization, and unified `Links` IAM/OIDC + runtime env/secret bindings.

### `WebAppArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)`. |
| `VercelProjectID` | `pulumi.StringInput` | No | Direct Vercel Project ID when `Project` is omitted. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`dev`, `stage`, `prod`, `preview-<slug>`). |
| `Visibility` | `core.Visibility` | No | 3-tier service exposure (`core.VisibilityPublic`, `core.VisibilityInternal`, or `core.VisibilityPrivate`; defaults to `public`). |
| `SourceDir` | `string` | Yes | Local path to application source directory to deploy. |
| `PathPrefix` | `string` | No | Optional monorepo path prefix for uploaded files. |
| `Links` | `[]core.Resource` | No | Linked upstream OpenBase resources wired for IAM/OIDC and default runtime env/secret bindings via `ResolveLinks`. |
| `Brokers` | `[]core.IdentityBroker` | No | Identity brokers (e.g., `gcp.WIFBroker`) for cross-cloud OIDC IAM grants. |
| `Env` | `map[string]pulumi.StringInput` | No | Plain-text runtime environment variables (override matching `Links` bindings). |
| `Secrets` | `map[string]pulumi.StringInput` | No | Sensitive encrypted runtime environment variables (override matching `Links` bindings). |
| `DevDomain` / `StageDomain` / `ProdDomain` / `PreviewAlias` | `string` | No | Explicit alias/domain overrides. |
| `ExtraDomains` | `[]string` | No | Additional alias hostnames attached to this deployment. |
| `CDN` | `*CDNConfig` | No | Edge Network caching and `/_vercel/image` optimization config. |
| `APIToken` | `pulumi.StringInput` | No | Optional Vercel API token override (falls back to `vercel:apiToken`, `VERCEL_API_TOKEN`, `VERCEL_TOKEN`). |
| `Revision` | `string` | No | Revision identifier exported as `OB_REVISION`. |

### `CDNConfig`

| Field | Type | Description |
| --- | --- | --- |
| `EnableImageOptimization` | `bool` | Merges Vercel `images` config into deployed `vercel.json`. |
| `ImageSizes` | `[]int` | Allowed `/_vercel/image` widths (default `[640, 828, 1200, 1920, 3840]`). |
| `ImageFormats` | `[]string` | Output MIME types (default `["image/avif", "image/webp"]`). |
| `MinimumCacheTTL` | `int` | Minimum edge cache TTL in seconds (default `3600`). |
| `RemoteImageHosts` | `[]string` | Additional allowed remote image hostnames (linked `BlobStore` hosts are added automatically). |
| `CacheControl` | `string` | `CDN-Cache-Control` header value for static/media assets. |
| `CacheSource` | `string` | Regex source pattern for cached static/media assets. |

### `WebApp` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `URL` | `pulumi.StringOutput` | Primary HTTPS deployment/alias URL. |
| `URLs` | `pulumi.StringArrayOutput` | All aliased HTTPS URLs. |
| `AliasHost` | `pulumi.StringOutput` | Primary alias hostname. |
| `DeploymentID` | `pulumi.StringOutput` | Vercel Deployment ID. |

---

## `NewBlobStore`

```go
func NewBlobStore(ctx *pulumi.Context, name string, args *BlobStoreArgs, opts ...pulumi.ResourceOption) (*BlobStore, error)
```

Provisions a `core.StatefulResource` per-environment Vercel Blob store with automatic `BLOB_READ_WRITE_TOKEN` resolution, unified `core.BranchConfig` eager seeding (`preview-* <- dev` by default), and `BLOB_BASE_URL` / `BLOB_READ_WRITE_TOKEN` link bindings.

### `BlobStoreArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)`. |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `Branch` | `*core.BranchConfig` | No | Unified branching and eager seed config (`From`, `StageFrom`, `PreviewFrom`, `Disabled`, `StackRef`, `Source`, `Seed`). |
| `BranchFrom` | `string` | No | Deprecated flat parent environment override (use `Branch`). |
| `BranchStackRef` | `string` | No | Deprecated flat parent `StackReference` override (use `Branch.StackRef`). |
| `Seed` | `*core.SeedConfig` | No | Deprecated eager blob seeding config (use `Branch` and `Branch.Seed`). |
| `Access` | `string` | No | Blob access level (`"public"` or `"private"`). |
| `Region` | `string` | No | Vercel Blob region. |
| `APIToken` | `pulumi.StringInput` | No | Optional Vercel API token for resolving `BLOB_READ_WRITE_TOKEN`. |
| `BlobReadWriteToken` | `pulumi.StringInput` | No | Optional explicit store token override. |

Outputs: `StoreID`, `BlobBaseURL`, `BlobReadWriteToken`, `SeedSourceToken`.
