---
title: 'Kubernetes-native Pulumi components, agent sandbox pools, and GKE cluster primitive'
status: proposed
deciders: 'OpenBase maintainers'
date: '2026-12-26'
---

# Kubernetes-native Pulumi components, agent sandbox pools, and GKE cluster primitive

## Context and Problem Statement

OpenBase (`github.com/cloudvoyant/openbase`) provides typed Go Pulumi components enforcing `AccountResource`, `StatelessResource`, and `StatefulResource` contracts across GCP, Vercel, Neon, and Kinde. Today, deploying web applications and remote coding-agent sandboxes requires cloud-specific compute components (`vercel.WebApp`, `gcp.CloudRunService`, and `gcp.VMTemplate`).

```mermaid
flowchart LR
  subgraph Current["Current OpenBase Compute Surface"]
    VApp["vercel.WebApp (Vercel serverless only)"]
    CR["gcp.CloudRunService (GCP only)"]
    GCE["gcp.VMTemplate (GCE VMs only)"]
    Neon["neon.Database"]
    GCS["gcp.Bucket"]
  end

  VApp --> Neon
  VApp --> GCS
  CR --> GCE
```

This surface leaves three gaps for cloud-agnostic self-hosted enterprise software and multi-cloud SaaS:

1. Teams cannot deploy OpenBase applications onto arbitrary Kubernetes clusters (EKS, AKS, GKE, k3s, or local `kind`) with the same branching-friendly environment model (`dev`, `stage`, `prod`, `preview-<slug>`).
2. Teams need higher-level, provider-scoped OpenBase application primitives on Kubernetes (matching the ergonomics of `gcp.CloudRunService` and `vercel.WebApp`) instead of assembling raw 1:1 Kubernetes objects (`Namespace`, `Secret`, `ServiceAccount`, `HTTPRoute`, `NetworkPolicy`) in every application stack.
3. OpenBase lacks a standard GCP Kubernetes cluster component (`gcp.NewGKECluster`) that exports a reusable cluster reference from `infra/platform` with Workload Identity Federation and isolated gVisor sandbox node pools.

If we do nothing, OpenBase applications remain tied to Vercel and GCE, forcing product teams to hand-author Helm charts or raw Kubernetes YAML outside OpenBase's contract system.

## Decision Drivers

- Keep Kubernetes deployment Pulumi-forward with one typed Go source of truth for Cloudvoyant SaaS and OpenBase users (OSS self-hosters consume clean OCI containers and `docker-compose.yml` directly without needing Helm charts or Kustomize pipelines).
- Use 100% commercially permissive open-source licenses (`Apache-2.0`, `MIT`, `BSD-2/3-Clause`, `ISC`, or `PostgreSQL`); reject `AGPL`, `GPL`, `SSPL`, and `BSL` components (such as MinIO, Garage, and Terraform BSL).
- Adopt best-in-class CNCF and Kubernetes SIG primitives instead of building custom Kubernetes controllers, database operators, or Knative control planes.
- Build every new `libs/components/k8s` component on the unified `BranchFrom`, `shared`/`env`, `Links`, and `Service`/`Visibility` contracts (`DIFF-344`), operating at a high-level intent abstraction rather than 1:1 Kubernetes resource wrappers.
- Preserve existing Pulumi state on live stacks (`cloudvoyant/platform` and `cloudvoyant/difflab-io`) via `pulumi.Aliases(...)` whenever component refactors change type tokens, child names, or parents.
- Support both multi-tenant SaaS clusters (such as GKE Standard with Workload Identity and Neon Postgres) and enterprise bring-your-own clusters (external Postgres, S3/GCS/R2, and OIDC).

## Considered Options

### Axis 1: Kubernetes Packaging, App Serving, and Sandbox Primitives

```mermaid
flowchart TD
  A1["OpenBase K8s Strategy"] --> O1A["Option 1A (Chosen): High-level OpenBase k8s (Cluster, Service, SandboxPool)\non Envoy Gateway + Knative Serving + agent-sandbox"]
  A1 --> O1B["Option 1B: 1:1 K8s Wrappers + Plain Deployments Only + CNPG + Helm Charts"]
  A1 --> O1C["Option 1C: Crossplane Compositions or Custom K8s Operators"]
```

| Dimension | Option 1A (Chosen) | Option 1B (1:1 K8s + CNPG + Helm) | Option 1C (Crossplane / Operators) |
| --- | --- | --- | --- |
| App serving | `k8s.NewService` (high-level OpenBase Service backed by Knative Serving `ksvc`, `Visibility: public \| internal \| private`, `minScale: 1` dev/prod, `minScale: 0` `preview-*`, handling web apps, HTTP APIs, WebSockets, SSE, and gRPC via Envoy Gateway + `SecurityPolicy`, with optional plain `Deployment` fallback) | Plain `Deployment` + raw 1:1 K8s wrappers (always-on previews burn idle nodes) + CNPG + Helm | Custom CRD reconciler |
| Agent sandboxes | `k8s.NewSandboxPool` (`kubernetes-sigs/agent-sandbox` + gVisor/Kata + Namespace + RBAC + NetworkPolicy) | Custom Pod/PVC/hibernation controller | Custom CRD reconciler |
| Enterprise OSS install | Clean 12-factor OCI containers + `docker-compose.yml` (outside OpenBase) | Separate hand-maintained Helm charts | Mandatory management cluster |
| Databases and storage | Deferred (`based pg` / `based storage`); use existing `neon.Database` and `gcp.Bucket` or external BYO credentials | CloudNativePG operator and in-cluster S3 in every cluster | Crossplane DB/storage XRDs |
| License hygiene | 100% Apache-2.0 / MIT / BSD / PostgreSQL | Apache-2.0, higher operator burden | Apache-2.0, heavy CRD footprint |

#### Option 1A: High-Level OpenBase `libs/components/k8s` (`Cluster`, `Service`, `SandboxPool`) on Envoy Gateway, Knative Serving, and `agent-sandbox` (Chosen)

Implement `libs/components/k8s` on `pulumi-kubernetes` (`Apache-2.0`) as three high-level, provider-scoped OpenBase primitives instead of 1:1 Kubernetes wrappers: `k8s.NewCluster` (platform cluster reference plus shared Envoy Gateway, `cert-manager`, Knative Serving via `net-gateway-api`, `agent-sandbox` controller, vendor-neutral `PublicGateway` and optional `InternalGateway` slots, cluster `InternalAuth` `SecurityPolicy`, and org-wide environment policies), `k8s.NewService` (one unified OpenBase `Service` for web apps, HTTP APIs, WebSockets, SSE, and gRPC with `Visibility: public | internal | private`, defaulting to Knative Serving `ksvc` with `minScale: 1` for `dev`/`stage`/`prod`, `minScale: 0` for `$0` idle `preview-*` stacks, `3600s` streaming/WebSocket timeout matching Cloud Run, Envoy Gateway `SecurityPolicy` edge auth on `internal` and `preview-*` routes, and an optional plain `Deployment` fallback for non-Knative clusters), and `k8s.NewSandboxPool` (`kubernetes-sigs/agent-sandbox` `SandboxTemplate`, isolated Namespace, RBAC, and egress-restricted `NetworkPolicy`). App `infra/env` stacks never construct a separate environment wrapper: `k8s.NewService` and `k8s.NewSandboxPool` accept `Cluster` directly, infer the environment from `ctx.Stack()` (matching `gcp`, `vercel`, `neon`, and `kinde`), and automatically provision one memoized stack-root Kubernetes Namespace (`<project>-<env>`) with canonical labels, `LimitRange`, baseline RBAC, and Gateway binding. Because OSS self-hosters and enterprise K8s teams consume standard OCI containers and `docker-compose.yml` directly (matching Supabase's model), OpenBase does not carry Helm templates or Kustomize publishing pipelines.

##### Pros

- Keeps application stacks small and uniform: every web app, API, WebSocket hub, or gRPC/ConnectRPC backend uses one `k8s.NewService` primitive with first-class 3-tier `Visibility` (`public` via Envoy Gateway, `internal` via Envoy Gateway `SecurityPolicy` / optional `InternalGateway` with separate staff/CI auth, and `private` via Knative `cluster-local` + `NetworkPolicy`), matching `gcp.CloudRunService` and `synthetic.Service`.
- Hides raw 1:1 Kubernetes boilerplate (`Namespace`, `Gateway`, `Secret`, `ServiceAccount`, Workload Identity annotations, `HTTPRoute`, `NetworkPolicy`) inside platform and environment boundaries while still exposing the underlying provider and Namespace as an escape hatch.
- Runs `difflab-web`, `difflab-sandbox-api`, and other application services uniformly on `k8s.NewService` across every SaaS environment (`minScale: 1` on `dev`/`stage`/`prod`, `minScale: 0` on `preview-*` for `$0` idle agent previews).
- Delegates sandbox Pod lifecycle, persistent volumes, hibernation, warm pools, and garbage collection to upstream Kubernetes SIG Apps (`kubernetes-sigs/agent-sandbox`).
- Keeps OSS self-hosting simple (containers + `docker-compose.yml`) without imposing Knative or OpenBase on external enterprise clusters.

##### Cons

- OpenBase platform clusters (such as `cloudvoyant/platform` GKE) bootstrap Envoy Gateway, Knative Serving (`net-gateway-api`), and `kubernetes-sigs/agent-sandbox` once at the cluster tier.
- Scale-to-zero `preview-*` services incur ~1 to 3 seconds of cold-start latency on first HTTP request after idling.

#### Option 1B: 1:1 K8s Wrappers + Plain Deployments Only + CloudNativePG + Hand-Authored Helm Charts

##### Pros

- Zero Knative CRDs in platform clusters; familiar `helm install` UX.

##### Cons

- Dozens of concurrent agent PR previews stay always-on and burn idle cluster nodes, while 1:1 K8s wrappers, CloudNativePG operators, and hand-authored Helm templates add heavy maintenance burden.

#### Option 1C: Crossplane or Custom Kubernetes Operators

##### Pros

- Continuous in-cluster drift reconciliation through Kubernetes CRDs.

##### Cons

- Large CRD footprint and reconciler engineering overhead; loses lightweight CLI dry-run previews (`pulumi preview`) without a live management cluster.

### Axis 2: Stateful Kubernetes Databases and Object Storage

#### Option 2A: Keep `libs/components/k8s` Stateless-Only Now; Reuse `neon.Database`, `gcp.Bucket`, or External BYO Credentials (Chosen)

Keep `libs/components/k8s` strictly focused on high-level cluster foundations, services, and sandboxes (`Cluster`, `Service`, `SandboxPool`). Hosted SaaS continues using OpenBase's existing `neon.Database` (copy-on-write preview DB branching) and `gcp.Bucket` (GCS via Workload Identity), while enterprise K8s deployments pass their existing managed Postgres `DATABASE_URL` and S3/GCS/R2 configuration into `k8s.Service`. Local `kind` and Docker Compose E2E suites run plain test-fixture Postgres and Apache-2.0 **VersityGW** containers inside their own test harnesses rather than exposing dev-only DB/storage components in OpenBase's public library API.

##### Pros

- Keeps OpenBase's K8s public API razor-thin and avoids maintaining in-cluster DB or storage operators before they are needed.
- Preserves Neon's instant copy-on-write preview branching and zero-ops migrations in SaaS.
- Leaves in-cluster K8s Postgres (`based pg`) and K8s storage (`based storage`) cleanly scoped to future dedicated releases without AGPLv3 MinIO or Garage lock-in.

##### Cons

- Air-gapped enterprise clusters without an external managed Postgres or S3 endpoint must provision Postgres/S3 outside OpenBase until `based pg` and `based storage` ship.

#### Option 2B: Add In-Cluster K8s Postgres (CNPG) and Object Storage (VersityGW / SeaweedFS) Components Now

##### Pros

- Turnkey in-cluster database and object storage inside `libs/components/k8s`.

##### Cons

- Adds stateful operator lifecycle, backup, and preview-branching complexity with zero migration advantage over Neon in SaaS and low demand from enterprise buyers who already run RDS, Cloud SQL, or S3.

### Axis 3: Managed GCP Kubernetes Cluster Primitive (`gcp.NewGKECluster`)

#### Option 3A: Dedicated Custom VPC + Zonal GKE Standard Cluster + Scale-to-Zero gVisor Pool + Workload Identity (Chosen)

Implement `gcp.NewGKECluster` provisioning a dedicated custom GCP VPC + subnet ($0/mo, Private Google Access, isolated secondary Pod/Service CIDR ranges) and a zonal GKE Standard cluster (eligible for GCP's free zonal control plane) with Workload Identity Federation, a small autoscaling general app node pool, a tainted scale-to-zero Spot gVisor sandbox node pool (`minNodeCount: 0`, `sandboxType: gvisor`), and optional keyless Cloud DNS ACME challenge zone wiring for `cert-manager`. Export the exact `k8s.Cluster` contract from `infra/platform`.

##### Pros

- Full compatibility with Envoy Gateway CRDs, `kubernetes-sigs/agent-sandbox`, gVisor sandboxes, and future CI container builds without Autopilot admission blocks.
- Zero idle sandbox compute cost (`minNodeCount: 0`) and zero control-plane management fee on the zonal cluster.
- Eliminates static GCS service-account private keys through Workload Identity Federation.

##### Cons

- Requires declarative node-pool sizing in Pulumi (encapsulated once inside `gcp.NewGKECluster`).

#### Option 3B: GKE Autopilot

##### Pros

- No node pools to size; built-in pay-per-pod gVisor.

##### Cons

- Autopilot admission webhooks restrict privileged/build containers, conflict with out-of-tree Gateway API CRDs, and enforce strict CPU-to-memory ratios across sidecars.

## Decision Outcome

Chosen options: 1A, 2A, and 3A. OpenBase adds three high-level, 100% commercially permissive `libs/components/k8s` primitives (`Cluster`, `Service`, `SandboxPool`) and `gcp.NewGKECluster` built on top of the unified `BranchFrom`, `shared`/`env`, `Links`, and `Service`/`Visibility` contracts (`DIFF-344`).

### 1. Three-Tier Stack Topology

```mermaid
flowchart LR
  subgraph Tier1["Tier 1: infra/platform"]
    GCPAcc["gcp.Account"] --> GKE["gcp.NewGKECluster\nCustom VPC + App pool + Spot gVisor pool (min=0)\nWorkload Identity + GKE Cost Allocation"]
    GKE --> Boot["k8s.Cluster Platform Add-Ons\nEnvoy Gateway (Public + Internal Gateways, SecurityPolicy) + cert-manager + Knative Serving + agent-sandbox\nOwns org-wide environment policies"]
    BYO["OR: k8s.NewCluster\n(Any kubeconfig cluster + GatewayClass)"]
  end

  subgraph Tier2["Tier 2: infra/shared"]
    Shared["Neon Projects + Artifact Registry + OIDC Apps"]
  end

  subgraph Tier3["Tier 3: infra/env (dev, stage, prod, preview-*)"]
    Svc["k8s.NewService\nUnified HTTP/WS/SSE/gRPC Service (Visibility: public | internal | private)\nAuto-provisions stack Namespace + LimitRange + RBAC\nKnative ksvc (minScale=1 dev/prod, minScale=0 preview-*)\nEdge SecurityPolicy + Auto-bound via Links"]
    Pool["k8s.NewSandboxPool\nIsolated Sandbox Namespace + SandboxTemplate + RBAC + NetworkPolicy + gVisor"]
  end

  Boot -->|"openbase.LookupPlatform(ctx)"| Svc
  Boot -->|"openbase.LookupPlatform(ctx)"| Pool
  BYO --> Svc
  Shared -->|"openbase.LookupShared(ctx)"| Svc
```

### 2. Component Inventory and Contracts

| Component | Package | OpenBase Interface | Responsibility |
| --- | --- | --- | --- |
| `k8s.NewCluster` | `libs/components/k8s` | `AccountResource` | Wraps a kubeconfig or cloud cluster reference, bootstraps or binds shared cluster add-ons (Envoy Gateway, `cert-manager`, Knative Serving, `agent-sandbox`), exposes vendor-neutral `PublicGateway`, optional `InternalGateway`, `InternalAuth` `SecurityPolicy`, and org-wide environment tier policies, and exports standardized cluster metadata. |
| `gcp.NewGKECluster` | `libs/components/gcp` | `AccountResource` | Provisions a dedicated custom GCP VPC + subnet and zonal GKE Standard cluster (app pool, scale-to-zero Spot gVisor pool, Workload Identity, GKE Cost Allocation, optional keyless ACME Cloud DNS zone) and exports `k8s.Cluster`. |
| `k8s.NewService` | `libs/components/k8s` | `StatelessResource` | Unified OpenBase application Service for web apps, HTTP APIs, WebSockets, SSE, and gRPC/ConnectRPC. Takes `Cluster` directly (inferring the environment from `ctx.Stack()` and auto-provisioning one memoized stack-root Kubernetes Namespace with canonical labels, `LimitRange`, and baseline RBAC), defaults to Knative Serving `ksvc` (`minScale: 1` for `dev`/`stage`/`prod`, `minScale: 0` for `$0` idle `preview-*`, `3600s` request/streaming timeout), supports 3-tier `Visibility` (`public` via `PublicGateway` with automatic `preview-*` edge protection, `internal` via `InternalGateway` / mandatory Envoy `SecurityPolicy` with separate staff OIDC + `apiKeyAuth`/`jwt` bypass, and `private` via `cluster-local` + ingress `NetworkPolicy`), optional plain `Deployment` fallback when Knative is disabled, and automatic `Links` wiring. |
| `k8s.NewSandboxPool` | `libs/components/k8s` | `StatelessResource` | Takes `Cluster` directly, infers the environment from `ctx.Stack()`, and creates an isolated sandbox Namespace, least-privilege ServiceAccount and RBAC, egress-restricted `NetworkPolicy`, `ResourceQuota`, and `kubernetes-sigs/agent-sandbox` `SandboxTemplate` (`runtimeClassName: gvisor` or `kata`). |

Future high-level additions on the same pattern remain deferred until needed: `k8s.NewStaticSite` (uploads `SourceDir` to GCS/VersityGW and emits an Envoy `HTTPRoute` + `SecurityPolicy` routed to a single shared lightweight nginx/static-origin pod on `k8s.Cluster` — zero Docker builds and zero per-site/per-preview pods), `k8s.NewWorker` for non-HTTP background consumers, `k8s.NewCronJob` for scheduled batch jobs, `k8s.NewDatabase` for `based pg`, `k8s.NewBucket` for `based storage`, and `k8s.NewQueue` for NATS JetStream.

### 3. Public Go Interfaces

```go
package k8s

const (
	// VisibilityPublic exposes the service externally through PublicGateway (app owns customer auth; preview-* auto-protected unless disabled).
	VisibilityPublic = "public"
	// VisibilityInternal exposes the service through InternalGateway (or shared Gateway) strictly behind an Envoy Gateway SecurityPolicy (staff OIDC + bypass/JWT); fails closed if unconfigured.
	VisibilityInternal = "internal"
	// VisibilityPrivate keeps the service strictly cluster-local (Knative cluster-local + ingress NetworkPolicy, zero HTTPRoute).
	VisibilityPrivate = "private"
)

type EdgeAuthConfig struct {
	OIDCIssuerURL     pulumi.StringInput // Internal/staff OIDC issuer (separate from customer app Kinde OIDC)
	OIDCClientID      pulumi.StringInput
	OIDCClientSecret  pulumi.StringInput
	JWTIssuerURL      pulumi.StringInput // Optional M2M / CI Bearer JWT issuer (JWKS)
	JWTAudiences      []string
	BypassHeaderName  string             // Defaults to "x-openbase-protection-bypass" (validated via Envoy apiKeyAuth Secret)
	BypassSecret      pulumi.StringInput // Optional override; auto-generated and exported as protectionBypassSecret when omitted
	PublicPaths       []string           // Optional path prefixes bypassing edge OIDC (e.g. "/healthz", "/api/webhooks/")
}

type ClusterArgs struct {
	Kubeconfig               pulumi.StringInput
	Context                  string
	GatewayClassName         string // Defaults to Envoy Gateway; accepts BYO cluster GatewayClass.
	InternalGatewayClassName string // Optional separate GatewayClass for network-private InternalGateway (BYO VPN/mesh/internal LB).
	BaseDomain               pulumi.StringInput
	InternalBaseDomain       pulumi.StringInput // Optional separate internal wildcard base domain (defaults to BaseDomain).
	TLSSecretName            pulumi.StringInput // Optional pre-existing TLS Secret; otherwise issued via cert-manager ClusterIssuer.
	TLSClusterIssuer         string             // Optional cert-manager ClusterIssuer name (e.g. keyless Cloud DNS DNS-01 or HTTP-01).
	EnableCertManager        *bool              // Defaults to true when TLSClusterIssuer is managed by OpenBase.
	InternalAuth             *EdgeAuthConfig    // Default Envoy Gateway SecurityPolicy for VisibilityInternal and protected previews.
	DefaultCPURequest        string             // Platform default pod CPU request / LimitRange (e.g. "100m")
	DefaultMemoryRequest     string             // Platform default pod memory request / LimitRange (e.g. "256Mi")
	EnableKnative            *bool              // Defaults to true on managed OpenBase clusters.
	EnableAgentSandbox       *bool              // Defaults to true when running sandbox pools.
}

type ServiceArgs struct {
	Cluster                    ClusterInput // *Cluster or *ClusterRef from k8s.LookupCluster(plat, "k8s")
	ProjectName                string       // Optional override; inferred from ctx.Project()
	Environment                string       // Optional override; inferred from ctx.Stack() (dev, stage, prod, preview-*)
	Image                      pulumi.StringInput
	Port                       int
	Protocol                   string // "http" (default, covers HTTP/1.1, SSE, and WebSockets) or "h2c" (gRPC/ConnectRPC HTTP/2)
	Visibility                 string // VisibilityPublic (default), VisibilityInternal, or VisibilityPrivate
	EdgeAuth                   *EdgeAuthConfig // Optional override for VisibilityInternal or protected public previews
	ProtectPreviews            *bool  // Defaults to true for VisibilityPublic on preview-* stacks (matches Vercel Deployment Protection)
	Hostname                   pulumi.StringInput // Optional override; defaults to core.EnvironmentDomain on Public/Internal Gateway
	MinScale                   *int // Defaults to 1 for dev/stage/prod and 0 for preview-*
	MaxScale                   int
	IdleScaleDownSecs          int // Scale-to-zero grace window for minScale=0 services; defaults to 300 (5m)
	CPURequest                 string // Explicit pod CPU request for GKE Cost Allocation (defaults to Cluster policy)
	MemoryRequest              string // Explicit pod memory request for GKE Cost Allocation (defaults to Cluster policy)
	TimeoutSecs                int // Defaults to 3600 (matches Cloud Run for long-lived streams/WebSockets)
	TerminationGracePeriodSecs int // Graceful drain on rolling updates
	DisableKnative             bool // Escape hatch: render apps/v1 Deployment + v1 Service + optional HTTPRoute
	HealthPath                 string // Defaults to "/healthz"
	ReadyPath                  string // Defaults to "/readyz"
	ServiceAccount             pulumi.StringInput
	AllowedProjects            []string        // Peer OpenBase project names permitted to reach this service cross-namespace via label-based NetworkPolicy
	Links                      []core.Resource // Auto-binds neon.Database, gcp.Bucket, peer k8s.Service / k8s.ServiceRef, or external PG/S3 secrets
	Env                        map[string]pulumi.StringInput
	Secrets                    map[string]pulumi.StringInput
}

// LookupService resolves a k8s.Service exported in another project's environment stack
// (via openbase.LookupEnv(ctx, "<project>", opts...)) and satisfies core.Resource for Links wiring.
func LookupService(envScope *core.ScopeRef, name string) *ServiceRef

type SandboxPoolArgs struct {
	Cluster          ClusterInput // *Cluster or *ClusterRef from k8s.LookupCluster(plat, "k8s")
	ProjectName      string       // Optional override; inferred from ctx.Project()
	Environment      string       // Optional override; inferred from ctx.Stack()
	RuntimeClassName string       // "gvisor", "kata", or ""
	NodeSelector     map[string]string
	Tolerations      []Toleration
	BaseImage        pulumi.StringInput
	MaxSandboxes     int
	IdleTTLSecs      int // Idle hibernation/cleanup TTL so sandboxes cannot stay pinned indefinitely
	EgressAllowCIDRs []string
}
```

```go
package gcp

type GKEClusterArgs struct {
	Account              *Account
	Zone                 string // Zonal cluster qualifies for free GCP control-plane tier.
	NetworkName          string // Optional existing VPC name; provisions a dedicated $0/mo custom VPC + subnet with Private Google Access when omitted.
	SubnetCIDR           string // Defaults to "10.20.0.0/20" (with secondary Pod/Service ranges).
	EnablePrivateNodes   bool   // Optional private nodes (requires Cloud NAT or private registry for egress; defaults to false).
	ACMEDNSZoneName      string // Optional isolated Cloud DNS zone (e.g. acme.gcp.cloudvoyant.io) bound to cert-manager SA via Workload Identity (zero static DNS tokens).
	AppNodeMachineType   string // e.g. "e2-standard-2" (or "e2-medium" for compact E2E sandboxes)
	AppMinNodes          int
	AppMaxNodes          int
	AppUseSpot           bool   // Optional Spot VMs on app pool (recommended true for E2E fixtures)
	NodeDiskType         string // Defaults to "pd-standard" (avoids GKE's 100GB pd-balanced default)
	NodeDiskSizeGB       int    // Defaults to 50 (30 for E2E fixtures)
	SandboxMachineType   string // e.g. "e2-standard-4" (or "e2-standard-2" for E2E fixtures)
	SandboxMaxNodes      int    // MinNodes is fixed at 0 (scale-to-zero gVisor pool).
	SandboxUseSpot       *bool  // Defaults to true (~60-70% compute savings on ephemeral sandboxes)
	EnableGVisorPool     bool
	EnableCostAllocation *bool // Defaults to true (GKE Cost Allocation -> BigQuery/Cloud Billing)
	ExtraLabels          map[string]string
}
```

### 4. Security, Isolation, State Safety, and `Links` Invariants

- Every resource created under `libs/components/k8s` enforces OpenBase canonical naming, environment tags, and `prod`/`stage` deletion protection consistent with `libs/components/core`.
- Any refactor to existing OpenBase components (`DIFF-344` and follow-ups) must attach `pulumi.Aliases([]pulumi.Alias{...})` when type tokens, child resource names, or parent relationships change, preserving live `platform` and `difflab-io` Pulumi state without destructive replacements.
- OpenBase core (`core.SupportedEnvironments`) and `k8s.Cluster` in `infra/platform` own available environment tiers (`dev`, `stage`, `prod`, `preview-<slug>`) and cluster-wide defaults (`LimitRange`, scaling floors, preview edge protection). App `infra/env` stacks never call a separate `k8s.NewEnvironment` constructor: the first `k8s.NewService` (or `k8s.NewSandboxPool`) in a stack automatically registers one memoized stack-root Kubernetes `Namespace` (`<project>-<env>`) with canonical labels, `LimitRange`, and baseline RBAC so adding/removing individual services never disturbs the Namespace while `pulumi destroy` on `preview-*` deletes it cleanly. Every `k8s.Service` and `k8s.SandboxPool` exports its underlying `Provider` and `Namespace` name as an escape hatch for raw `pulumi-kubernetes` resources.
- `k8s.NewService` enforces 3-tier `Visibility` using 100% vendor-neutral CNCF Gateway API and Envoy Gateway primitives (zero third-party VPN/mesh vendor dependencies inside OpenBase):
  - `public`: attaches to `PublicGateway` with TLS and publishes both public and cluster-local URLs via `Links`. On `preview-*` stacks (when `ProtectPreviews` is enabled, the default), automatically attaches the cluster's `InternalAuth` Envoy Gateway `SecurityPolicy` matching Vercel Deployment Protection.
  - `internal`: attaches to `InternalGateway` (defaulting to the shared Gateway when no separate internal `GatewayClass` is supplied) and **mandates** an Envoy Gateway `SecurityPolicy` (failing closed if neither `EdgeAuth` nor cluster `InternalAuth` is configured). Renders two ordered `HTTPRoute` rules on the same host: Rule 1 matches programmatic local/CI E2E traffic via `x-openbase-protection-bypass` (`apiKeyAuth` validated against a K8s Secret, exported as `protectionBypassSecret`) or `Authorization: Bearer <jwt>` (`jwt` against JWKS); Rule 2 enforces browser `oidc` against an internal/staff IdP separate from customer Kinde OIDC; optional `PublicPaths` carve out webhook/health endpoints. Operators who want network-dark internal routing can bind `InternalGateway` to an internal-only `GatewayClass` and attach their own VPN/mesh/IAP layer in `infra/platform` without modifying OpenBase or application stacks.
  - `private`: sets `networking.knative.dev/visibility: cluster-local`, omits any `HTTPRoute` on either Gateway, restricts pod ingress via `NetworkPolicy`, and publishes cluster-local DNS (`http://<name>.<namespace>.svc.cluster.local`) via `Links`.
- **Keyless wildcard TLS (`cert-manager`, Apache-2.0):** Wildcard certificates (such as `*.gcp.cloudvoyant.io`) avoid long-lived static DNS API tokens and never grant `cert-manager` write access to primary production DNS zones. Instead, `gcp.NewGKECluster` / `cloudvoyant/platform` provisions an isolated GCP Cloud DNS challenge zone (e.g. `acme.gcp.cloudvoyant.io`, `$0.20/mo`) bound keylessly to `cert-manager`'s Kubernetes `ServiceAccount` via GKE Workload Identity (`ambientCredentials: true`), with a single static `_acme-challenge` `CNAME` in the primary DNS provider delegating ACME TXT challenges into that isolated zone. Non-wildcard custom domains (e.g. `difflab.io`) use HTTP-01 through Envoy Gateway with zero DNS credentials.
- `k8s.NewSandboxPool` attaches default-deny ingress and restricted egress `NetworkPolicy` rules blocking cloud metadata IPs (`169.254.169.254`) and unauthorized internal cluster namespaces.
- `k8s.NewService` consumes linked `neon.Database`, `gcp.Bucket` (via Workload Identity ServiceAccount annotation), peer `k8s.Service` handles (same stack or cross-project via `openbase.LookupEnv(ctx, "<project>", opts...)` + `k8s.LookupService`), or operator-supplied external credentials automatically through OpenBase `Links`, eliminating manual IAM key decoding in product stacks. Cross-project `openbase.LookupEnv` maps `prod -> prod`, `stage -> stage`, `dev -> dev`, and `preview-* -> dev` by default (with `openbase.WithEnv(...)` override for coordinated cross-repo PR testing), while `AllowedProjects` generates a label-based Kubernetes `NetworkPolicy` (`namespaceSelector` matching `openbase-project` and environment tier) so peer namespaces communicate over cluster-local DNS without cross-stack mutations.
- **Multi-cluster scaling and cluster-aware `Links`:** `infra/platform` supports multiple named `k8s.NewCluster` aliases (`k8s-nonprod`, `k8s-prod`, or per-project clusters in separate GCP billing projects), resolved explicitly via `k8s.LookupCluster(plat, "<alias>")` (failing fast with `core.ErrAmbiguousResource` if multiple clusters exist and no alias is passed), or dedicated project-owned clusters created directly in `infra/shared`. Each `k8s.Service` records its owning `clusterId` in `openbaseManifest`: when linked services share the same `clusterId`, `Links` injects cluster-local DNS (`$0` egress); when they run on different clusters, `Links` automatically switches to the target service's HTTPS Gateway URL (and rejects cross-cluster links to `VisibilityPrivate` services during `pulumi preview`).
- Third-party cluster controllers (Envoy Gateway, `cert-manager`, Knative Serving with `net-gateway-api`, and `kubernetes-sigs/agent-sandbox`) are installed once through `k8s.Cluster` platform bootstrap helpers (`k8s/yaml` or `helm/v4.Chart` rendered into Pulumi state) rather than hand-authored Helm charts.

### 5. Cost Controls, Billing Attribution, Live E2E Cadence, and Orphan Prevention

- **Node and disk cost defaults (`gcp.NewGKECluster`):** Default node boot disks to `50 GB pd-standard` (instead of GKE's default `100 GB pd-balanced`), default the scale-to-zero gVisor sandbox pool to Spot VMs (`SandboxUseSpot: true`, `minNodeCount: 0`), require explicit `AppMaxNodes`/`SandboxMaxNodes` caps, and restrict default GKE telemetry to system/workload essentials (disabling Managed Service for Prometheus unless opted in).
- **Per-project billing attribution on the shared cluster:** Enable GKE Cost Allocation (`costManagementConfig.enabled: true`) by default on `gcp.NewGKECluster`. Because GCP bills a single shared cluster to its host GCP project (`devops-466002`), the auto-provisioned stack Namespace plus `k8s.NewService` and `k8s.NewSandboxPool` stamp OpenBase canonical labels (`openbase-project`, `openbase-environment`, `openbase-repo`, `openbase-preview-id`) onto Namespaces and Pods and enforce explicit default CPU/memory `requests` (plus namespace `LimitRange`) so Cloud Billing / BigQuery attributes shared-cluster spend accurately per OpenBase project and environment instead of collapsing into `goog-k8s-unallocated`.
- **Cloud Billing budget alerts:** `cloudvoyant/platform` (`devops-466002`) and the OpenBase sandbox (`cloudvoyant-openbase`) pair cluster provisioning with monthly GCP Cloud Billing budget alerts (50% / 80% / 100% thresholds).
- **Live cloud E2E with minimal-cost fixtures:** Fast offline `WithMocks` tests and local `kind` checks run on every commit, while **live cloud E2E against `cloudvoyant-openbase` (`mise run e2e:live`, never `devops-466002`) is mandatory before merging K8s/GKE PRs, before tagging releases, and via manual/scheduled CI workflows** so live behavior never drifts. Live GKE E2E fixtures hoist a single shared zonal cluster per test run using the smallest viable Spot instances (`e2-medium`/`e2-standard-2`, `AppUseSpot: true`, `SandboxUseSpot: true`, `AppMaxNodes: 1`, `SandboxMaxNodes: 1`, `30 GB pd-standard` disks).
- **Aggressive teardown and zero-orphan reaper:**
  - Extend `LiveStackHarness` destroy timeouts for GKE stacks to 20 minutes and enforce strict teardown order: destroy K8s `Service`/`Gateway`/`PVC` and application `Namespace` stacks first and wait for GCP Forwarding Rules and Persistent Disks to deprovision *before* destroying the GKE cluster stack.
  - Assert post-destroy cloud absence (`OnCleanupVerify`) for GKE clusters, node pools, forwarding rules, static IPs, firewall rules, and persistent disks matching the test run label.
  - Stamp `openbase-e2e=true` and `openbase-expires-at=<unix-epoch>` (e.g., 90 minutes) on all E2E GCP resources and provide `mise run e2e:sweep` plus a scheduled hourly GitHub Actions reaper targeting `cloudvoyant-openbase` so even `SIGKILL`ed runs or CI timeouts cannot leave orphan clusters, Load Balancers, or disks behind.

### Positive Consequences

- Product repositories deploy identically to SaaS GKE, enterprise EKS/AKS/GKE/bare-metal Kubernetes, and local `kind` clusters from one typed Go OpenBase layer with minimal stack boilerplate.
- High-level `k8s.Service` unifies web apps, HTTP APIs, WebSockets, SSE, and gRPC/ConnectRPC under one vendor-neutral `public` / `internal` / `private` primitive matching OpenBase's existing `Service` ergonomics.
- All bundled Kubernetes tools and controllers carry permissive Apache-2.0 licenses.

### Negative Consequences

- Adds `pulumi-kubernetes` SDK dependency and `WithMocks` test surface to `cloudvoyant/openbase`.
- Platform clusters running Knative Serving (`EnableKnative: true`, the default on `cloudvoyant/platform`) bootstrap Knative Serving (`net-gateway-api`) alongside Envoy Gateway and `agent-sandbox` once at the platform tier.

### Open Unknowns

- Exact `us-east1` zone letter (for example `us-east1-b`) and whether `cloudvoyant/platform` (`devops-466002`) starts with `1× e2-standard-2` (with `dev` scaled to 0) or `1× e2-standard-4` / `2× e2-standard-2` (with `dev` and `prod` always warm).

## Decision History

- `2026-12-25`: Clarified cost controls, GKE Cost Allocation (`costManagementConfig.enabled: true` + canonical OpenBase labels + explicit pod resource `requests`), Cloud Billing budget alerts, live GKE E2E verification on `cloudvoyant-openbase` using smallest Spot instances and `30 GB pd-standard` disks, and aggressive orphan prevention (20m destroy timeout, ordered K8s-before-cluster teardown, post-destroy `gcloud` assertions, TTL labels, and `mise run e2e:sweep` + scheduled reaper). Status remains `proposed`.
- `2026-12-26`: Added dedicated `$0/mo` custom GCP VPC + subnet with Private Google Access to `gcp.NewGKECluster`; expanded `k8s.Service` `Visibility` to vendor-neutral 3-tier `public | internal | private` with `PublicGateway` / optional `InternalGateway` and dual-rule Envoy Gateway `SecurityPolicy` (separate staff OIDC + `x-openbase-protection-bypass` `apiKeyAuth`/`jwt` for local/CI E2E, auto-protecting `preview-*` routes, zero third-party VPN/mesh coupling in OpenBase); and specified keyless `cert-manager` wildcard TLS via GKE Workload Identity + `_acme-challenge` CNAME delegation to an isolated Cloud DNS zone (`$0.20/mo`) plus HTTP-01 for fixed custom domains. Status remains `proposed`.
- `2026-12-26`: Removed `k8s.NewEnvironment` so `libs/components/k8s` exposes three primitives (`Cluster`, `Service`, `SandboxPool`) consistent with `gcp`, `vercel`, `neon`, and `kinde`. Platform `k8s.Cluster` and OpenBase core own environment tiers and per-tier defaults, while `k8s.NewService` and `k8s.NewSandboxPool` accept `Cluster` directly and auto-provision one memoized stack-root Kubernetes `Namespace` (`<project>-<env>`) + `LimitRange` + baseline RBAC from `ctx.Stack()`. Status remains `proposed`.
- `2026-12-26`: Added cross-project environment lookup (`openbase.LookupEnv` with `prod->prod`, `stage->stage`, `dev->dev`, `preview-*->dev` default + `WithEnv` override), `k8s.LookupService` returning a linkable `*k8s.ServiceRef`, and `AllowedProjects` label-based cross-namespace `NetworkPolicy` so separate SaaS repos (such as `premise-io` and `difflab-io`) connect cleanly across project boundaries. Status remains `proposed`.
- `2026-12-26`: Clarified multi-cluster graduation path via named `k8s.LookupCluster` aliases in `infra/platform` (or project-owned clusters in `infra/shared`) and cluster-aware `Links` resolution (same `clusterId` -> cluster-local DNS; different `clusterId` -> HTTPS Gateway URL, rejecting cross-cluster `VisibilityPrivate` links at `pulumi preview`). Status remains `proposed`.
- `2026-12-27`: Documented the follow-up `k8s.NewStaticSite` pattern (bucket-backed static uploads served through a single shared lightweight nginx/static-origin pod + Envoy Gateway `HTTPRoute`/`SecurityPolicy` with zero Docker builds and zero per-site pods) while keeping Waves 1–4 focused on the 3 core K8s primitives. Status remains `proposed`.
- `2026-12-28`: Updated hosted `difflab-io` blueprint examples to deploy `difflab-web`, `difflab-sandbox-api` (ConnectRPC), and `k8s.NewSandboxPool` together inside `cloudvoyant/difflab-io/infra/env/main.go` (after canceling the separate Premise sandbox batch `P-CLO-116` so Difflab stays self-contained in v1), keeping `openbase.LookupEnv`, `k8s.LookupService`, and `AllowedProjects` as general multi-repo OpenBase capabilities. Status remains `proposed`.

## References

- Solution architecture and Go stack blueprints (`platform`, `shared`, `env`): [solution-architecture.md](./solution-architecture.md)
- OpenBase interface unification: [DIFF-344](https://linear.app/cloudvoyant/issue/DIFF-344/unify-openbase-component-branching-sharedenv-resource-interfaces-and)
- Companion Difflab ADR: `difflab-io/difflab:adr/0009-premise-sandbox-delegation-and-persistence-split/ADR.md`
- Deferred stateful K8s projects: `based pg` (`P-DIFF-129`), `based storage` (`P-CLO-124`)
- Upstream K8s agent sandbox SIG Apps project: `kubernetes-sigs/agent-sandbox` (Apache-2.0)
- Envoy Gateway (Kubernetes Gateway API): `envoyproxy/gateway` (Apache-2.0)
