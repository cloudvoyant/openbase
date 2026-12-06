---
title: Neon
order: 4
---

# Neon API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/neon"
```

---

## `NewAccount` / `LookupAccount`

```go
func NewAccount(ctx *pulumi.Context, name string, args *AccountArgs, opts ...pulumi.ResourceOption) (*Account, error)
func LookupAccount(plat *core.ScopeRef, name string) *AccountRef
```

Registers organization-level Neon defaults and optional org API keys in `infra/platform`.

### `AccountArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug. |
| `OrgID` | `string` | Yes | Neon Organization ID (`org-...`). |
| `DefaultRegionID` | `string` | No | Default Neon cloud region (e.g., `"aws-us-east-2"`). |
| `APIKey` | `pulumi.StringInput` | No | Explicit Neon API key (falls back to `NEON_API_KEY`). |
| `APIBaseURL` | `string` | No | Optional Neon API base URL override (used in tests). |
| `CreateOrgAPIKey` | `bool` | No | Provisions a managed Neon `OrgApiKey` resource when `true`. |
| `OrgAPIKeyName` | `string` | No | Display name for the provisioned org API key. |

Outputs: `OrgID`, `DefaultRegionID`, `OrgAPIKey`.

---

## `NewProject` / `LookupProject`

```go
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error)
func LookupProject(shared *core.ScopeRef, name string) *ProjectRef
```

Provisions an application's shared Neon Project cluster (`core.StatefulResource`) in `infra/shared`.

### `ProjectArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()` in canonical naming. |
| `Repo` | `string` | No | Source repository slug. |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)`. |
| `OrgID` | `string` | No | Explicit Neon org ID override. |
| `RegionID` | `string` | No | Neon cluster region override. |
| `PostgresVersion` | `int` | No | Major PostgreSQL version (e.g., `16`, `17`). |
| `HistoryRetentionSeconds` | `int` | No | Point-in-time recovery (PITR) history retention window in seconds. |
| `ImportProjectID` | `string` | No | Existing Neon Project ID to import instead of creating new. |
| `APIKey` / `APIBaseURL` | `pulumi.StringInput` / `string` | No | Explicit Neon API credentials/endpoint overrides. |

### `Project` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `ProjectID` | `pulumi.StringOutput` | Provisioned Neon Project ID. |
| `DefaultBranchID` | `pulumi.StringOutput` | Root Neon branch ID. |
| `RegionID` | `pulumi.StringOutput` | Provisioned Neon region ID. |

---

## `NewDatabase`

```go
func NewDatabase(ctx *pulumi.Context, name string, args *DatabaseArgs, opts ...pulumi.ResourceOption) (*Database, error)
```

Provisions a `core.StatefulResource` per-environment Neon PostgreSQL branch, read-write compute endpoint, role, and database. Supports instant copy-on-write branching (`prod → stage`, `dev → preview-<slug>`).

### `DatabaseArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)`. |
| `ProjectID` | `pulumi.StringInput` | No | Direct Neon project ID when `Project` is omitted. |
| `DefaultBranchID` | `pulumi.StringInput` | No | Direct root branch ID when `Project` is omitted. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`dev`, `stage`, `prod`, `preview-<slug>`). |
| `BranchFrom` | `string` | No | Parent environment stack to branch from (defaults to `"prod"` on `stage` and `"dev"` on `preview-*`). |
| `ParentBranchID` | `pulumi.StringInput` | No | Explicit parent branch ID override. |
| `BranchStackRef` | `string` | No | Explicit parent `StackReference` override. |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection on the Neon branch. |
| `DatabaseName` | `string` | No | PostgreSQL database name on root branches (defaults to `"openbase"`). |
| `RoleName` | `string` | No | PostgreSQL role name on root branches (defaults to `"openbase_app"`). |
| `SuspendSeconds` | `*int` | No | Compute auto-suspend timeout in seconds (defaults to `300` on `dev`/`preview-*`, `0` / always-on on `prod`/`stage`). |
| `APIKey` / `APIBaseURL` | `pulumi.StringInput` / `string` | No | Neon API key (used to reveal branch role passwords) and endpoint override. |

### `Database` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `BranchID` | `pulumi.StringOutput` | Provisioned Neon branch ID. |
| `EndpointHost` | `pulumi.StringOutput` | Neon compute endpoint hostname. |
| `DatabaseName` | `pulumi.StringOutput` | PostgreSQL database name. |
| `RoleName` | `pulumi.StringOutput` | PostgreSQL role name. |
| `Password` | `pulumi.StringOutput` | Secret-wrapped PostgreSQL role password. |
| `ConnectionString` | `pulumi.StringOutput` | Secret-wrapped pooled/direct `postgres://` connection URI. |
