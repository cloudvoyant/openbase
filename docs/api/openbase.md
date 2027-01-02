---
title: OpenBase Portable Components
order: 1
---

# OpenBase (`libs/components/openbase`)

Portable, cloud-agnostic OpenBase Pulumi components for managed workload clusters, services, and isolated agent sandbox pools.

```go
import "github.com/cloudvoyant/openbase/libs/components/openbase"
```

## `NewManagedCluster`

```go
func NewManagedCluster(ctx *pulumi.Context, name string, args *ManagedClusterArgs, opts ...pulumi.ResourceOption) (*ManagedCluster, error)
```

Bootstraps OpenBase cluster add-ons and Gateway policies onto a provisioned `core.ClusterTarget` (such as a `*gcp.GKECluster` or `openbase.Kubeconfig(...)`). On Kubernetes targets, `NewManagedCluster` installs pinned Apache-2.0 Envoy Gateway (`v1.10.1`) and `cert-manager` (`v1.22.0`) via Helm releases (`helm/v3.NewRelease`) with chart values, configures `GatewayClass` (`eg`), `ClusterIssuer` (`letsencrypt-dns`), Knative Serving (`net-gateway-api` with `ClusterIP` local gateway), `agent-sandbox`, `PublicGateway`, and wildcard TLS automatically.

| Field (`ManagedClusterArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug used in canonical naming and labels. |
| `Default` | `bool` | No | Marks this cluster as the default placement target when multiple clusters exist (at most one `Default: true` allowed per stack). |
| `Target` | `core.ClusterTarget` | Yes | Provisioned backing cluster target (for example a `*gcp.GKECluster` from `gcp.NewGKECluster` or `openbase.Kubeconfig(...)`). |
| `BaseDomain` | `string` | No | Wildcard base domain served by `PublicGateway` (for example `"based.cloudvoyant.io"`). |
| `InternalAuth` | `*AuthConfig` | No | Cluster-default Envoy Gateway auth (`OIDC`, `JWT`, `Bypass`, `PublicPaths`). When `OIDC.RedirectURL` is configured, `NewManagedCluster` also provisions the shared callback `HTTPRoute`, `SecurityPolicy`, and `Secret` in `GatewayNamespace` with aligned `oidc.cookieNames.suffix` (default `"openbase"`). |
| `Gateway` | `*GatewayConfig` | No | Optional Gateway API class, namespace, `InternalGateway`, `ExtraDomains`, or TLS overrides. |
| `Resources` | `*ResourceLimits` | No | Default container CPU/memory requests and limits for application workloads. |
| `AddonResources` | `*AddonResourcesConfig` | No | Optional CPU/memory request and limit overrides for Envoy Gateway (`Controller`, `Proxy`) and Knative Serving (`Activator`, `Autoscaler`, `Controller`, `Webhook`, `NetGatewayController`, `NetGatewayWebhook`) add-ons (defaults to right-sized requests with generous burst limits). |
| `AllowedProjects` | `[]string` | No | Restricts which OpenBase projects may deploy onto this cluster (empty allows all projects). |
| `ACMEEmail` | `string` | No | Let's Encrypt registration email for `ClusterIssuer` (defaults to `ops@<baseDomain>`). |
| `SkipAddons` | `bool` | No | Disables installing cluster controllers (useful for pre-bootstrapped BYO clusters). |
| `ExtraLabels` | `map[string]string` | No | Additional labels applied to cluster-owned Kubernetes resources. |

`ManagedCluster` directly exposes `Provider`, `GatewayNamespaceResource`, `PublicGateway`, `InternalGateway`, `WildcardCertificate`, `ExtraCertificates`, `OIDCCallbackSecret`, `OIDCCallbackHTTPRoute`, `OIDCCallbackSecurityPolicy`, `BypassPassword`, and `AddonResources`.

## `NewService`

```go
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error)
```

Provisions a portable application service with deterministic 3-step cluster placement and automatic keyless workload identity brokering on `Links`:

1. Explicit `ServiceArgs.Cluster` handle.
2. Explicit `ServiceArgs.ClusterName` resolved from memoized `DefaultPlatform(ctx)`.
3. Platform sole cluster or unique `Default: true` cluster (fails fast with `core.ErrAmbiguousResource` or `core.ErrMultipleDefaultClusters` when ambiguous).

`Service` directly exposes `Provider`, `Namespace`, `NamespaceResource`, `LimitRange`, `ServiceAccount`, `Secret`, `KnativeService`, `Deployment`, `K8sService`, `HTTPRoute`, and SecurityPolicy handles.

## `NewSandboxPool`

```go
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error)
```

Provisions an isolated `kubernetes-sigs/agent-sandbox` pool using the same 3-step cluster placement resolution as `NewService`. `SandboxPool` directly exposes `Provider`, `Namespace`, `NamespaceResource`, `LimitRange`, `ResourceQuota`, `ServiceAccount`, `Role`, `RoleBinding`, `NetworkPolicy`, and `SandboxTemplate`.

| Field (`SandboxPoolArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `Cluster` / `ClusterName` | `ManagedClusterInput` / `string` | No | Optional target cluster override (defaults to platform's sole or `Default: true` cluster). |
| `BaseImage` | `pulumi.StringInput` | Yes | Container image used in `SandboxTemplate` (prefer Debian Slim / glibc images when running `mise install` inside sandboxes). |
| `Command` / `ContainerArgs` | `[]string` | No | Optional container entrypoint and arguments. |
| `Env` | `map[string]pulumi.StringInput` | No | Non-secret environment variables injected into the `SandboxTemplate` container (for example `MISE_YES: "1"` and `MISE_TRUSTED_CONFIG_PATHS: "/workspace"`). |
| `RuntimeClassName` | `string` | No | Sandbox isolation runtime (`"gvisor"`, `"kata"`, or `""`). |
| `NodeSelector` / `Tolerations` | `map[string]string` / `[]Toleration` | No | Node pool scheduling constraints (for example tainted Spot gVisor pools). |
| `MaxSandboxes` | `int` | No | `ResourceQuota` pod limit inside the isolated sandbox Namespace (defaults to `10`). |
| `IdleTTLSecs` | `int` | No | Idle hibernation/cleanup TTL annotation recorded on `SandboxTemplate` (defaults to `900`). |
| `Resources` | `*ResourceLimits` | No | Optional sandbox pod CPU, memory, and ephemeral-storage requests and limits (defaults to `250m`/`512Mi` requests and `2`/`4Gi` limits for toolchain bootstrapping; supports `EphemeralStorageRequest` and `EphemeralStorageLimit`). |
| `EgressAllowCIDRs` | `[]string` | No | Allowed external egress CIDRs (defaults to `0.0.0.0/0` excluding `169.254.0.0/16` and RFC1918/CGNAT ranges; always excludes `169.254.169.254/32`). |

## Lookup Helpers

- `openbase.LookupPlatform(ctx, stackRef...)` — Memoized per-`*pulumi.Context` platform stack reference (defaults to `<org>/openbase/platform`, overridable via `openbase:platformStack` or `OPENBASE_PLATFORM_STACK`).
- `openbase.LookupShared(ctx, stackRef...)` — Memoized per-`*pulumi.Context` shared stack reference (`<org>/<project>-shared/shared`).
- `openbase.LookupEnv(ctx, project, opts...)` — Tier-matched cross-project environment stack lookup (`WithEnv`, `WithStackRef`).
- `openbase.LookupManagedCluster(scope, name...)`, `openbase.LookupService(env, name)`, `openbase.LookupSandboxPool(env, name)`.
