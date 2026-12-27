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
| `ProjectName` | `string` | No | Overrides `ctx.Project()` in canonical naming and default Neon project name. |
| `Repo` | `string` | No | Source repository slug. |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)`. |
| `NeonProjectName` | `string` | No | Explicit Neon project display name override (defaults to `<project>`; existing stacks keep their current name safely via `IgnoreChanges` when omitted). |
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
| `NeonProjectName` | `pulumi.StringOutput` | Provisioned Neon project display name. |
| `DefaultBranchID` | `pulumi.StringOutput` | Root Neon branch ID. |
| `RegionID` | `pulumi.StringOutput` | Provisioned Neon region ID. |

---

## `NewDatabase`

```go
func NewDatabase(ctx *pulumi.Context, name string, args *DatabaseArgs, opts ...pulumi.ResourceOption) (*Database, error)
```

Provisions a `core.StatefulResource` per-environment Neon PostgreSQL branch, read-write compute endpoint, role, and database. Supports instant copy-on-write branching (`prod → stage`, `dev → preview-<slug>`) via `Branch *core.BranchConfig` and emits `DATABASE_URL` and `DIRECT_URL` secret link bindings.

### `DatabaseArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)`. |
| `ProjectID` | `pulumi.StringInput` | No | Direct Neon project ID when `Project` is omitted. |
| `DefaultBranchID` | `pulumi.StringInput` | No | Direct root branch ID when `Project` is omitted. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`dev`, `stage`, `prod`, `preview-<slug>`). |
| `Branch` | `*core.BranchConfig` | No | Unified branching configuration (defaults to CoW `stage <- prod` and `preview-* <- dev`; pass `Disabled: true` to create a standalone root branch). |
| `BranchFrom` | `string` | No | Deprecated flat parent environment override (use `Branch`). |
| `ParentBranchID` | `pulumi.StringInput` | No | Deprecated explicit parent branch ID override (use `Branch.Source`). |
| `BranchStackRef` | `string` | No | Deprecated explicit parent `StackReference` override (use `Branch.StackRef`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection on the Neon branch. |
| `DatabaseName` | `string` | No | PostgreSQL database name on root branches (defaults to `"openbase"`). |
| `RoleName` | `string` | No | PostgreSQL role name on root branches (defaults to `"openbase_app"`). |
| `SuspendSeconds` | `*int` | No | Compute auto-suspend timeout in seconds (defaults to `300` on `dev`/`preview-*`, `0` / always-on on `prod`/`stage`). |
| `APIKey` / `APIBaseURL` | `pulumi.StringInput` / `string` | No | Neon API key (used to reveal branch role passwords) and endpoint override. |

### `Database` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `BranchID` | `pulumi.StringOutput` | Provisioned Neon branch ID. |
| `Host` | `pulumi.StringOutput` | Direct unpooled Neon compute hostname. |
| `PoolerHost` | `pulumi.StringOutput` | Pooled PgBouncer hostname (`-pooler`). |
| `DatabaseURL` | `pulumi.StringOutput` | Secret-wrapped pooled PostgreSQL connection URI (`sslmode=require`). |
| `DirectURL` | `pulumi.StringOutput` | Secret-wrapped direct unpooled PostgreSQL connection URI for migrations. |
