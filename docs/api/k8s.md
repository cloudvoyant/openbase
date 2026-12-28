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
	VisibilityPublic   = core.VisibilityPublic
	VisibilityInternal = core.VisibilityInternal
	VisibilityPrivate  = core.VisibilityPrivate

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
	ErrImageRequired           = errors.New("k8s: container image is required")
	ErrInvalidProtocol         = errors.New("k8s: invalid protocol (expected http or h2c)")
	ErrInternalAuthRequired    = errors.New("k8s: internal visibility requires EdgeAuth or Cluster.InternalAuth")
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
| `ClusterID` | `string` | No | Stable cluster ID exported in `openbaseManifest` for cluster-aware `Links` routing (defaults to canonical name). |
| `GatewayClassName` | `string` | No | Gateway API `GatewayClass` for `PublicGateway` (defaults to `"eg"`). |
| `GatewayNamespace` | `string` | No | Namespace hosting OpenBase Gateways and wildcard TLS secrets (defaults to `"openbase-gateway"`). |
| `InternalGatewayClassName` | `string` | No | Optional separate `GatewayClass` for a network-private `InternalGateway`. |
| `BaseDomain` | `pulumi.StringInput` | No | Wildcard base domain routed through `PublicGateway`. |
| `InternalBaseDomain` | `pulumi.StringInput` | No | Optional separate internal wildcard base domain (defaults to `BaseDomain`). |
| `TLSSecretName` | `pulumi.StringInput` | No | Pre-existing TLS Secret name in `GatewayNamespace`. |
| `TLSClusterIssuer` | `string` | No | `cert-manager` `ClusterIssuer` name used to mint a wildcard `Certificate` when `TLSSecretName` is omitted. |
| `EnableCertManager` | `*bool` | No | Controls `cert-manager` installation when `InstallAddons` is `true` (defaults to `TLSClusterIssuer != ""`). |
| `InternalAuth` | `*EdgeAuthConfig` | No | Cluster-default Envoy Gateway `SecurityPolicy` configuration for `internal` and protected `preview-*` routes. |
| `DefaultCPURequest` / `DefaultMemoryRequest` | `string` | No | Org-wide pod resource request defaults (`"100m"` / `"256Mi"`). |
| `DefaultCPULimit` / `DefaultMemoryLimit` | `string` | No | Org-wide stack `LimitRange` defaults (`"1"` / `"1Gi"`). |
| `EnableKnative` / `EnableAgentSandbox` | `*bool` | No | Records cluster Knative Serving and `agent-sandbox` availability (both default to `true`). |
| `InstallAddons` | `bool` | No | Applies pinned Apache-2.0 Envoy Gateway, `cert-manager`, Knative Serving, and `agent-sandbox` manifests via Pulumi. |
| `WorkloadIdentityPool` / `GCPProjectNumber` | `pulumi.StringInput` | No | Optional GKE Workload Identity coordinates for direct keyless GCP `Links`. |
| `ExtraLabels` | `map[string]string` | No | Extra Kubernetes labels applied to cluster resources. |

### `EdgeAuthConfig`

| Field | Type | Description |
| --- | --- | --- |
| `OIDCIssuerURL` | `pulumi.StringInput` | Internal/staff OIDC issuer URL (separate from customer app OIDC). |
| `OIDCClientID` | `pulumi.StringInput` | Staff OIDC client ID. |
| `OIDCClientSecret` | `pulumi.StringInput` | Staff OIDC client secret stored in a Kubernetes `Secret` (`client-secret`). |
| `OIDCRedirectURL` | `pulumi.StringInput` | Optional fixed OAuth2 callback URL (e.g. `"https://auth.gcp.cloudvoyant.io/oauth2/callback"`) overriding `<externalUrl>/oauth2/callback` for IdPs such as Google Workspace that disallow wildcard redirect URIs. |
| `OIDCCookieDomain` | `pulumi.StringInput` | Optional shared parent cookie domain (e.g. `"gcp.cloudvoyant.io"`) set on Envoy Gateway `spec.oidc.cookieDomain` so a single fixed callback host authenticates all subdomains. |
| `JWTIssuerURL` | `pulumi.StringInput` | Optional M2M/CI Bearer JWT issuer URL. |
| `JWTJWKSURI` | `pulumi.StringInput` | Optional remote JWKS URI override (defaults to `<JWTIssuerURL>/.well-known/jwks.json`). |
| `JWTAudiences` | `[]string` | Accepted Bearer JWT audiences. |
| `BypassHeaderName` | `string` | Header name checked by Envoy `apiKeyAuth` (defaults to `"x-openbase-protection-bypass"`). |
| `BypassSecret` | `pulumi.StringInput` | Optional bypass secret; auto-generated via `pulumi-random` when omitted on `ClusterArgs.InternalAuth`. |
| `PublicPaths` | `[]string` | Path prefixes (such as `"/healthz"`, `"/api/webhooks/"`) exempted from edge auth. |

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
| `Visibility` | `core.Visibility` | No | `VisibilityPublic` (default), `VisibilityInternal`, or `VisibilityPrivate`. |
| `EdgeAuth` | `*EdgeAuthConfig` | No | Per-service overrides/extensions merged on top of `Cluster.InternalAuth`. |
| `ProtectPreviews` | `*bool` | No | Auto-protects `preview-*` public services via Envoy `SecurityPolicy` (defaults to `true`). |
| `Hostname` | `pulumi.StringInput` | No | Custom external hostname override (defaults to `core.EnvironmentDomain`). |
| `MinScale` / `MaxScale` | `*int` / `int` | No | Replica bounds (`MinScale` defaults to `1` on `dev`/`stage`/`prod`, `0` on `preview-*`; `MaxScale` defaults to `10`). |
| `IdleScaleDownSecs` | `int` | No | Knative scale-to-zero retention window when `MinScale == 0` (defaults to `300`). |
| `CPURequest` / `MemoryRequest` / `CPULimit` / `MemoryLimit` | `string` | No | Explicit container requests/limits for GKE Cost Allocation (defaults to Cluster policy). |
| `TimeoutSecs` / `TerminationGracePeriodSecs` | `int` | No | Request timeout (defaults to `3600`) and graceful drain seconds. |
| `DisableKnative` | `bool` | No | Escape hatch: renders `apps/v1` `Deployment` + `v1` `Service` instead of Knative `ksvc`. |
| `HealthPath` / `ReadyPath` | `string` | No | Liveness/readiness HTTP paths (default `"/healthz"`, `"/readyz"`; `"-"` disables). |
| `ServiceAccount` / `GCPServiceAccount` | `pulumi.StringInput` | No | Existing K8s SA name or GCP Workload Identity SA email (`iam.gke.io/gcp-service-account`). |
| `AllowedProjects` | `[]string` | No | Peer OpenBase project names granted cross-namespace ingress via label-based `NetworkPolicy`. |
| `Links` | `[]core.Resource` | No | Linked databases, buckets, OIDC apps, sandbox pools, or peer `k8s.Service` / `k8s.ServiceRef` handles. |
| `Env` / `Secrets` | `map[string]pulumi.StringInput` | No | Explicit plain and Secret-mounted runtime env vars (override link defaults). |

### `Service` Outputs & Escape Hatches

| Field | Type | Description |
| --- | --- | --- |
| `Provider` | `*kubernetes.Provider` | Escape-hatch Kubernetes provider handle. |
| `Namespace` | `string` | Auto-provisioned stack-root Namespace name (`<project>-<env>`). |
| `URL` | `pulumi.StringOutput` | Primary URL (`ExternalURL` when exposed, else `InternalURL`). |
| `ExternalURL` | `pulumi.StringOutput` | Gateway HTTP/HTTPS URL (empty for `VisibilityPrivate`). |
| `InternalURL` | `pulumi.StringOutput` | Cluster-local DNS URL (direct ClusterIP service when `AllowedProjects` or `VisibilityPrivate` is active). |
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
| `CPURequest` / `MemoryRequest` / `CPULimit` / `MemoryLimit` | `string` | No | Sandbox pod requests/limits (defaults to Cluster policy). |
| `EgressAllowCIDRs` | `[]string` | No | Allowed external egress CIDRs (defaults to `0.0.0.0/0` excluding `169.254.0.0/16` and RFC1918/CGNAT ranges; always excludes `169.254.169.254/32`). |

### `SandboxPool` `Links` Bindings

Linking a `*k8s.SandboxPool` into a service exports `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, and `SANDBOX_MAX_COUNT`.
