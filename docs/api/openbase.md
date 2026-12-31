---
title: OpenBase Portable Components
order: 1
---

# OpenBase (`libs/components/openbase`)

Portable, cloud-agnostic OpenBase Pulumi components for workload clusters, shared project placement, services, and isolated agent sandbox pools.

```go
import "github.com/cloudvoyant/openbase/libs/components/openbase"
```

## `NewCluster`

```go
func NewCluster(ctx *pulumi.Context, name string, args *ClusterArgs, opts ...pulumi.ResourceOption) (*Cluster, error)
```

Provisions a workload cluster backed by a pluggable `core.ClusterDriver` (`gcp.GKE(...)`, `openbase.Kubeconfig(...)`, or custom drivers). On Kubernetes drivers, `NewCluster` installs pinned Apache-2.0 Envoy Gateway (`v1.10.1`) and `cert-manager` (`v1.22.0`) via Helm releases (`helm/v3.NewRelease`) with chart values, configures `GatewayClass` (`eg`), `ClusterIssuer` (`letsencrypt-dns`), Knative Serving (`net-gateway-api` with `ClusterIP` local gateway), `agent-sandbox`, `PublicGateway`, and wildcard TLS automatically.

| Field (`ClusterArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug used in canonical naming and labels. |
| `Default` | `bool` | No | Marks this cluster as the default placement target when multiple clusters exist (at most one `Default: true` allowed per stack). |
| `Driver` | `core.ClusterDriver` | Yes | Backing cluster driver (for example `gcp.GKE(gcpAcc, ...)` or `openbase.Kubeconfig(...)`). |
| `BaseDomain` | `string` | No | Wildcard base domain served by `PublicGateway` (for example `"based.cloudvoyant.io"`). |
| `InternalAuth` | `*InternalAuthConfig` | No | Cluster-default Envoy Gateway auth (`OIDCSecret` from `gcp.Secret`, explicit `OIDC`, `JWT`, `Bypass`, `PublicPaths`). Derives `RedirectURL` (`https://auth.<baseDomain>/oauth2/callback`) and `CookieDomain` (`<baseDomain>`) automatically. |
| `Gateway` | `*k8s.GatewayConfig` | No | Optional Gateway API class, namespace, `InternalGateway`, `ExtraDomains`, or TLS overrides. |
| `Resources` | `*k8s.ResourceLimits` | No | Default container CPU/memory requests and limits. |
| `AllowedProjects` | `[]string` | No | Restricts which OpenBase projects may deploy onto this cluster (empty allows all projects). |
| `ACMEEmail` | `string` | No | Let's Encrypt registration email for `ClusterIssuer` (defaults to `ops@<baseDomain>`). |
| `SkipAddons` | `bool` | No | Disables installing cluster controllers (useful for pre-bootstrapped BYO clusters). |
| `ProtectInfra` | `*bool` | No | Applies `pulumi.Protect(true)` to underlying cloud cluster infrastructure (defaults to `true`). |
| `LegacyK8sAlias` | `string` | No | Preserves pre-existing top-level `openbase:k8s:Cluster` resources (for example `"k8s"`) and live `PublicGateway` IPs during migration. |

### Escape Hatch

Call `cluster.K8s()` to access the underlying `*k8s.Cluster` (`Provider`, `PublicGateway`, `WildcardCertificate`) on Kubernetes-backed drivers.

## `NewProject`

```go
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error)
```

Pins per-application OpenBase placement defaults in `infra/shared` (for example `DefaultCluster: "aws-prod"`). Enforces `core.RequireSharedStack(ctx)`.

## `NewService`

```go
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error)
```

Provisions a portable application service with deterministic 4-step cluster placement and automatic keyless workload identity brokering on `Links`:

1. Explicit `ServiceArgs.Cluster` handle.
2. Explicit `ServiceArgs.ClusterName` resolved from memoized `DefaultPlatform(ctx)`.
3. Per-project `openbase.Project.DefaultCluster` resolved from memoized `DefaultShared(ctx)`.
4. Platform sole cluster or unique `Default: true` cluster (fails fast with `core.ErrAmbiguousResource` or `core.ErrMultipleDefaultClusters` when ambiguous).

Call `svc.K8s()` for the underlying `*k8s.Service` escape hatch (`Provider`, `KnativeService`, `HTTPRoute`, `Namespace`).

## `NewSandboxPool`

```go
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error)
```

Provisions an isolated `kubernetes-sigs/agent-sandbox` pool using the same 4-step cluster placement resolution as `NewService`. Call `pool.K8s()` for the underlying `*k8s.SandboxPool` escape hatch.

## Lookup Helpers

- `openbase.LookupPlatform(ctx, stackRef...)` — Memoized per-`*pulumi.Context` platform stack reference (defaults to `<org>/openbase/platform`, overridable via `openbase:platformStack` or `OPENBASE_PLATFORM_STACK`).
- `openbase.LookupShared(ctx, stackRef...)` — Memoized per-`*pulumi.Context` shared stack reference (`<org>/<project>-shared/shared`).
- `openbase.LookupEnv(ctx, project, opts...)` — Tier-matched cross-project environment stack lookup (`WithEnv`, `WithStackRef`).
- `openbase.LookupCluster(scope, name...)`, `openbase.LookupProject(shared, name...)`, `openbase.LookupService(env, name)`, `openbase.LookupSandboxPool(env, name)`.
