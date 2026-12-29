---
title: Kubernetes
order: 7
---

# Kubernetes API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/k8s"
```

Vendor-neutral CNCF/Apache-2.0 Kubernetes primitives (`Cluster`, `Service`, `SandboxPool`) built on `pulumi-kubernetes/sdk/v4` and `pulumi-random/sdk/v4`.

---

## Constants & Errors

```go
const (
	VisibilityPublic        = core.VisibilityPublic
	VisibilityAuthenticated = core.VisibilityAuthenticated
	VisibilityInternal      = core.VisibilityInternal
	VisibilityPrivate       = core.VisibilityPrivate

	ProtocolHTTP = "http"
	ProtocolH2C  = "h2c"

	DefaultGatewayClassName      = "eg"
	DefaultGatewayNamespace      = "openbase-gateway"
	DefaultBypassHeaderName      = "x-openbase-protection-bypass"
	DefaultCPURequest            = "100m"
	DefaultMemoryRequest         = "256Mi"
	DefaultCPULimit              = "1"
	DefaultMemoryLimit           = "1Gi"
	DefaultSandboxMaxCount       = 10
	DefaultSandboxIdleTTLSecs    = 900
	DefaultSandboxServiceAccount = "sandbox-runner"
)

var (
	ErrClusterRequired         = errors.New("k8s: cluster is required")
	ErrProjectNotAllowed       = errors.New("k8s: project is not allowed on this cluster")
	ErrImageRequired           = errors.New("k8s: container image is required")
	ErrInvalidProtocol         = errors.New("k8s: invalid protocol (expected http or h2c)")
	ErrAuthRequired            = errors.New("k8s: authenticated visibility requires ServiceArgs.Auth")
	ErrInternalAuthRequired    = errors.New("k8s: internal visibility requires Auth or Cluster.InternalAuth")
	ErrCrossClusterPrivateLink = errors.New("k8s: cannot link private service across different clusters")
)
```

---

## `NewCluster` / `LookupCluster`

```go
func NewCluster(ctx *pulumi.Context, name string, args *ClusterArgs, opts ...pulumi.ResourceOption) (*Cluster, error)
func LookupCluster(plat *core.ScopeRef, name ...string) *ClusterRef
```

Provisions an organization-level `core.AccountResource` (`openbase:k8s:Cluster`, kind `"k8s-cluster"`) in `infra/platform`. When multiple clusters exist in `openbaseManifest` and `LookupCluster` omits `name`, resolving outputs fails with `core.ErrAmbiguousResource`.

### `ClusterArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug used in canonical naming and labels. |
| `Kubeconfig` | `pulumi.StringInput` | No | Raw kubeconfig YAML for the Pulumi Kubernetes provider. |
| `Context` | `string` | No | Optional kubeconfig context name. |
| `BaseDomain` | `pulumi.StringInput` | No | Wildcard base domain routed through `PublicGateway`. |
| `InternalAuth` | `*AuthConfig` | No | Cluster-default Envoy Gateway `SecurityPolicy` configuration for `internal` and protected `preview-*` routes. |
| `Gateway` | `*GatewayConfig` | No | Optional Gateway API overrides (`ClassName` defaulting to `"eg"`, `Namespace` defaulting to `"openbase-gateway"`, `InternalClassName`, `InternalBaseDomain`, `TLSSecretName`, `TLSClusterIssuer`, `ExtraDomains` for vanity apex/wildcard domains such as `"difflab.io"` and `"*.difflab.io"`). |
| `Resources` | `*ResourceLimits` | No | Optional org-wide pod and stack `LimitRange` CPU/memory defaults (`"100m"`/`"256Mi"` requests, `"1"`/`"1Gi"` limits). |
| `AllowedProjects` | `[]string` | No | Optional allowlist restricting which OpenBase projects may deploy onto this cluster (empty allows all projects by default). |
| `InstallAddons` | `bool` | No | Applies pinned Apache-2.0 Envoy Gateway, `cert-manager` (when `Gateway.TLSClusterIssuer` is set), Knative Serving, and `agent-sandbox` manifests via Pulumi. |
| `ExtraLabels` | `map[string]string` | No | Extra Kubernetes labels applied to cluster resources. |

### `AuthConfig`

| Field | Type | Description |
| --- | --- | --- |
| `OIDC` | `*OIDCAuthConfig` | Browser OAuth2/OIDC login (`IssuerURL`, `ClientID`, `ClientSecret`, optional fixed `RedirectURL`, optional shared parent `CookieDomain`). |
| `JWT` | `*JWTAuthConfig` | Bearer JWT validation via remote JWKS (`IssuerURL`, optional `JWKSURI` defaulting to `<IssuerURL>/.well-known/jwks.json`, `Audiences`). Works natively on HTTP/1.1 and gRPC (`h2c`). |
| `Bypass` | `*BypassAuthConfig` | API-key header bypass for CI/smoke tests (`HeaderName` defaulting to `"x-openbase-protection-bypass"`, optional `Secret` auto-generated on `Cluster` when omitted). |
| `PublicPaths` | `[]string` | Path prefixes (such as `"/healthz"`, `"/grpc.health.v1.Health/"`, `"/api/webhooks/"`) exempted from Gateway auth. |

---

## `NewService` / `LookupService`

```go
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error)
func LookupService(envScope *core.ScopeRef, name string) *ServiceRef
```

Provisions a `core.ServiceResource` (`openbase:k8s:Service`, kind `"k8s-service"`) directly on a `ClusterInput` with one memoized stack-root `Namespace`, `LimitRange`, and baseline RBAC. `LookupService` returns a `*ServiceRef` implementing `core.Resource` for cross-project `openbase.LookupEnv` + `Links`.

### `ServiceArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Cluster` | `ClusterInput` | Yes | Target `*k8s.Cluster` or `*k8s.ClusterRef`. |
| `Image` | `pulumi.StringInput` | Yes | OCI container image reference. |
| `ProjectName` / `Repo` / `Environment` / `Kind` | `string` | No | Standard OpenBase metadata overrides (inferred from `ctx.Project()` / `ctx.Stack()`). |
| `Port` | `int` | No | Container listening port (defaults to `8080`). |
| `Protocol` | `string` | No | `"http"` (default; HTTP/1.1, SSE, WebSockets) or `"h2c"` (gRPC/ConnectRPC). |
| `Visibility` | `core.Visibility` | No | `VisibilityPublic` (default), `VisibilityAuthenticated`, `VisibilityInternal`, or `VisibilityPrivate`. |
| `Auth` | `*AuthConfig` | No | Gateway `SecurityPolicy` configuration (required for `VisibilityAuthenticated`, isolated from `Cluster.InternalAuth`; optionally overrides `Cluster.InternalAuth` on `VisibilityInternal` and `preview-*`). |
| `ProtectPreviews` | `*bool` | No | Auto-protects `preview-*` public services via Envoy `SecurityPolicy` (defaults to `true`). |
| `Hostname` | `pulumi.StringInput` | No | Custom primary external hostname override (such as `"difflab.io"`; defaults to `core.EnvironmentDomain`). |
| `ExtraHostnames` | `[]string` | No | Additional Gateway hostnames (such as `"www.difflab.io"`) attached to the same `HTTPRoute` alongside `Hostname`. |
| `Scale` | `*ScaleConfig` | No | Optional scaling & timeout overrides (`Min` defaulting to `1` persistent / `0` preview, `Max` defaulting to `10`, `IdleDownSecs` defaulting to `300`, `TimeoutSecs` defaulting to `3600`). |
| `Resources` | `*ResourceLimits` | No | Optional container CPU/memory requests and limits (defaults to Cluster policy). |
| `TerminationGracePeriodSecs` | `int` | No | Graceful pod drain seconds on plain `Deployment`. |
| `DisableKnative` | `bool` | No | Escape hatch: renders `apps/v1` `Deployment` + `v1` `Service` instead of Knative `ksvc`. |
| `HealthPath` / `ReadyPath` | `string` | No | Optional opt-in HTTP liveness/readiness probe paths (empty by default: no HTTP probes injected, letting Knative's built-in TCP readiness probe work out of the box). |
| `ServiceAccount` / `ServiceAccountAnnotations` | `pulumi.StringInput` / `map[string]pulumi.StringInput` | No | Existing K8s SA name or cloud-agnostic annotations attached to a dedicated ServiceAccount (such as Workload Identity or IRSA). |
| `IdentityFederations` | `[]core.IdentityBroker` | No | Optional cross-cloud workload identity federation adapters translating the Kubernetes ServiceAccount Subject into target-cloud IAM principals for `Links`. |
| `Links` | `[]core.Resource` | No | Linked databases, buckets, OIDC apps, sandbox pools, or peer `k8s.Service` / `k8s.ServiceRef` handles. |
| `Env` / `Secrets` | `map[string]pulumi.StringInput` | No | Explicit plain and Secret-mounted runtime env vars (override link defaults). |

### `Service` Outputs & Escape Hatches

| Field | Type | Description |
| --- | --- | --- |
| `Provider` | `*kubernetes.Provider` | Escape-hatch Kubernetes provider handle. |
| `Namespace` | `string` | Auto-provisioned stack-root Namespace name (`<project>-<env>`). |
| `URL` | `pulumi.StringOutput` | Primary URL (`ExternalURL` when exposed, else `InternalURL`). |
| `ExternalURL` | `pulumi.StringOutput` | Gateway HTTP/HTTPS URL (empty for `VisibilityPrivate`). |
| `InternalURL` | `pulumi.StringOutput` | Cluster-local DNS URL (`http://<name>.<namespace>.svc.cluster.local`). |
| `Hostname` | `pulumi.StringOutput` | Resolved Gateway hostname. |
| `ClusterID` | `pulumi.StringOutput` | Owning cluster ID recorded in `openbaseManifest`. |

---

## `NewSandboxPool`

```go
func NewSandboxPool(ctx *pulumi.Context, name string, args *SandboxPoolArgs, opts ...pulumi.ResourceOption) (*SandboxPool, error)
```

Provisions an isolated `core.StatelessResource` (`openbase:k8s:SandboxPool`, kind `"k8s-sandbox-pool"`) backed by `kubernetes-sigs/agent-sandbox`.

### `SandboxPoolArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Cluster` | `ClusterInput` | Yes | Target `*k8s.Cluster` or `*k8s.ClusterRef`. |
| `BaseImage` | `pulumi.StringInput` | Yes | Container image used in `SandboxTemplate`. |
| `RuntimeClassName` | `string` | No | Sandbox isolation runtime (`"gvisor"`, `"kata"`, or `""`). |
| `NodeSelector` / `Tolerations` | `map[string]string` / `[]Toleration` | No | Node pool scheduling constraints (for example tainted Spot gVisor pools). |
| `MaxSandboxes` | `int` | No | `ResourceQuota` pod limit inside the isolated sandbox Namespace (defaults to `10`). |
| `IdleTTLSecs` | `int` | No | Idle hibernation/cleanup TTL annotation recorded on `SandboxTemplate` (defaults to `900`). |
| `Resources` | `*ResourceLimits` | No | Optional sandbox pod CPU/memory requests and limits (defaults to Cluster policy). |
| `EgressAllowCIDRs` | `[]string` | No | Allowed external egress CIDRs (defaults to `0.0.0.0/0` excluding `169.254.0.0/16` and RFC1918/CGNAT ranges; always excludes `169.254.169.254/32`). |

### `SandboxPool` `Links` Bindings

Linking a `*k8s.SandboxPool` into a service exports `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, and `SANDBOX_MAX_COUNT`.
