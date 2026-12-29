---
title: Synthetic
order: 6
---

# Synthetic API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/synthetic"
```

Deterministic offline `core.StatelessResource` and `core.StatefulResource` doubles for fast `pulumi.WithMocks` unit and integration tests without cloud provider dependencies.

---

## `NewService`

```go
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error)
```

### `ServiceArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()`. |
| `Repo` | `string` | No | Repository slug for tags. |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `Kind` | `string` | No | Resource kind (defaults to `"synthetic-service"`). |
| `Links` | `[]core.Resource` | No | Upstream resources linked via `ResolveLinks`. |
| `Env` | `map[string]pulumi.StringInput` | No | Plain-text env map echoed into `ResolvedEnv`. |
| `Secrets` | `map[string]pulumi.StringInput` | No | Secret map echoed into `ResolvedSecs`. |
| `Endpoint` | `string` | No | Explicit synthetic URL override. |

Outputs: `URL`, `ResolvedEnv`, `ResolvedSecs`, `Granted` (`[]string` of granted producer canonical names).

---

## `NewStorage`

```go
func NewStorage(ctx *pulumi.Context, name string, args *StorageArgs, opts ...pulumi.ResourceOption) (*Storage, error)
```

### `StorageArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()`. |
| `Repo` | `string` | No | Repository slug for tags. |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `Kind` | `string` | No | Resource kind (defaults to `"synthetic-storage"`). |
| `Branch` | `*core.BranchConfig` | No | Cross-environment branching configuration (`From`, `StageFrom`, `PreviewFrom`, `Disabled`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection. |
| `Links` | `[]core.Resource` | No | Upstream resources linked via `ResolveLinks`. |

Outputs: `BucketName`, `FallbackBucketName`, `GrantedConsumers` (`[]string` of linked consumer canonical names).
