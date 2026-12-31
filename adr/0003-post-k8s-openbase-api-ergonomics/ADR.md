---
title: 'Rethink OpenBase platform, compute, and cross-provider Links API ergonomics post-Kubernetes'
status: accepted
deciders: 'Siddharth Kapoor, OpenBase maintainers'
date: '2026-12-31'
---

# Rethink OpenBase platform, compute, and cross-provider Links API ergonomics post-Kubernetes

## Context and Problem Statement

OpenBase `v0.9.0` shipped `libs/components/k8s` (`k8s.NewCluster`, `k8s.NewService`, `k8s.NewSandboxPool`) and `gcp.NewGKECluster` per [ADR 0001](../0001-kubernetes-primitives-and-gke-cluster/ADR.md) and [ADR 0002](../0002-unified-component-contracts-branchfrom-links-visibility/ADR.md). Provisioning the first production cluster in `cloudvoyant/platform` (`CLO-295`, PR #3) exposed five ergonomic and operational issues before any application repository (`cloudvoyant/difflab-io`, `DIFF-448`) has migrated onto the new API:

1. **Platform boilerplate and leaky Kubernetes plumbing:** `cloudvoyant/platform/infra/platform` had to hand-compose `gcp.NewAccount`, `gcp.NewGKECluster`, `k8s.NewCluster`, a custom `budgets.go` (~100 lines), and a custom `k8s_bootstrap.go` (~260 lines of raw `apiextensions.NewCustomResource` and `ConfigMapPatch` resources for Envoy Gateway `GatewayClass`, `extensionApis.enableBackend`, Knative `net-gateway-api` `ClusterIP` local gateway, `cert-manager` Workload Identity SA annotation, and `ClusterIssuer`). Consumer platform repos should declare high-level intent, not raw Kubernetes controller wiring.
2. **Repetitive `LookupPlatform` / `LookupShared` / `LookupProject` boilerplate:** Every `infra/shared` and `infra/env` stack manually calls `openbase.LookupPlatform(ctx)` and `openbase.LookupShared(ctx)` and threads `Account`, `Project`, and `Cluster` references into every resource — even though 95% of stacks read the same single convention `platform` and `shared` stacks.
3. **Kubernetes leaks into every application stack:** Today, `infra/env/main.go` must import `libs/components/k8s`, resolve `Cluster: k8s.LookupCluster(plat, "k8s")`, and manually attach `IdentityFederations: []core.IdentityBroker{gcp.LookupGKECluster(plat, "platform-gke").IdentityBroker()}` on every service that touches GCP. Application authors should not need to know whether a service runs on GKE, EKS, local `kind`, or another cluster orchestrator.
4. **Inconsistent cross-provider identity brokering:** Linking a compute workload to cloud resources currently uses three different patterns across OpenBase: `gcp.CloudRunService` uses a native GCP ServiceAccount implicitly, `vercel.WebApp` uses `Brokers: []core.IdentityBroker{...}`, and `k8s.Service` uses `IdentityFederations: []core.IdentityBroker{...}`.
5. **Add-on state bloat and multi-pass apply friction:** Applying 6 upstream YAML manifests via Pulumi `yaml/v2.ConfigFile` inside `k8s.NewCluster` grew `platform.json` on the GCS DIY backend to ~36 MiB (~72 MiB per checkpoint write), caused first-boot Knative webhook ordering failures requiring 3 apply passes, and triggered Server-Side Apply field conflicts on `ConfigMapPatch` requiring `PULUMI_SKIP_CHECKPOINTS=true` and `PULUMI_K8S_ENABLE_PATCH_FORCE=true`.

If we migrate `cloudvoyant/difflab-io` and future products onto `k8s.NewService` before resolving these boundaries, we will lock unnecessary boilerplate and Kubernetes-specific imports into downstream repositories.

## Decision Drivers

- **Zero boilerplate in the 95% case:** `infra/platform`, `infra/shared`, and `infra/env` should omit manual `LookupPlatform`, `LookupShared`, `LookupProject`, `LookupCluster`, raw Kubernetes CRDs, and manual `IdentityBroker` plumbing whenever default convention stacks and single/default accounts apply.
- **Deterministic multi-cluster and multi-cloud placement:** When `infra/platform` registers multiple clusters (for example GCP GKE + AWS EKS, or `nonprod` + `prod`), cluster selection must be unambiguous and fail fast (`core.ErrAmbiguousResource`) rather than silently landing a service on the wrong cluster.
- **Seamless cross-provider `Links`:** Linking any compute workload (`openbase.Service`, `vercel.WebApp`, `gcp.CloudRunService`) to `gcp.Bucket`, `neon.Database`, `kinde.OidcApp`, `vercel.BlobStore`, or another service should wire IAM/Workload Identity, network routing, and runtime `Env`/`Secrets` bindings automatically via `Links: []core.Resource{...}`.
- **Clear package boundaries:** Keep `libs/openbase` (CLI/runtime client library) 100% free of Pulumi SDK dependencies and keep `libs/components/gcp` 100% pure `pulumi-gcp`, while giving portable cluster workloads (`openbase.NewCluster`, `openbase.NewService`, `openbase.NewSandboxPool`, future `openbase.NewPostgres` and `openbase.NewStorage`) one clean IaC package at `libs/components/openbase`.
- **Fast, deterministic single-pass applies:** Platform state files should stay compact (avoiding multi-megabyte expanded CRD state bloat) and apply reliably without SSA field-manager conflicts or manual multi-pass retries.
- **Zero-downtime migration for live stacks:** Any refactor to `cloudvoyant/platform` must preserve existing live GKE, VPC, BigQuery, and account Pulumi URNs via `pulumi.Aliases(...)` so live `devops-466002` infrastructure is never recreated.

## Agreed Baseline: Implicit Per-`ctx` Memoized `platform` and `shared` Lookups

Mirrors how Pulumi's own default providers (`gcp`, `aws`, `kubernetes`, `vercel`) lazily create and cache one default provider resource (such as `pulumi:providers:gcp::default_9_0_0`) per stack run unless the caller passes an explicit `pulumi.Provider(...)` override.

- **How it works:** `libs/components/core` maintains a `sync.Mutex`-guarded map keyed by `*pulumi.Context` (`map[*pulumi.Context]map[string]*core.ScopeRef`). When any component (`gcp.NewProject`, `neon.NewDatabase`, `gcp.NewBucket`, `kinde.NewOidcApp`, `openbase.NewService`, etc.) is called without an explicit `Account`, `Project`, or `Cluster` handle, OpenBase lazily resolves `core.DefaultPlatform(ctx)` and/or `core.DefaultShared(ctx)` **once**, registering `"openbase-platform-ref"` / `"openbase-shared-ref"` and returning the cached `*core.ScopeRef` to every subsequent component in the same `pulumi.Run`.
- **Default platform stack address:** Standardizes on **`<org>/openbase/platform`** (`organization/openbase/platform` on DIY GCS/S3 backends; migrated via a one-time state rename from `stacks/platform/platform.json` to `stacks/openbase/platform.json` and `name: openbase` in `cloudvoyant/platform/infra/platform/Pulumi.yaml`). Overridable via Pulumi config `openbase:platformStack` or env `OPENBASE_PLATFORM_STACK`.
- **Zero duplicate URNs & parallel-test safe:** Each `pulumi.RunErr(..., pulumi.WithMocks(...))` allocates a fresh `*pulumi.Context`, so parallel tests never share state. Keeping logical names `"openbase-platform-ref"` and `"openbase-shared-ref"` avoids URN churn on existing stacks.
- **Explicit overrides mix safely:** `LookupPlatform(ctx)` and `LookupShared(ctx)` hit the exact same memo table, and `LookupEnv(ctx, "other-project")` remains the explicit cross-repo lookup API.
- **Disambiguation rule for multiple accounts/projects/clusters:**
  - If `platform` or `shared` exports **1** matching resource of a kind (95% of repos), it resolves automatically.
  - If **>1** matching resource exists, resolution uses the single entry marked `Default: true` (at most one allowed) or a short string selector (for example `Cluster: "aws-prod"`, `Account: "gcp-eu"`, `Project: "analytics"`). Otherwise **`pulumi preview` fails fast with `core.ErrAmbiguousResource`** listing the available names.

## Considered Options

### Axis 1: Compute & Platform Abstraction Across All Three Layers (`platform`, `shared`, `env`)

```mermaid
flowchart TD
  subgraph Tier1["Tier 1: infra/platform (organization/openbase/platform, once per org)"]
    T1["Cloud accounts (Vercel, GCP + Budgets, AWS, Neon, Kinde)\nPeer openbase.NewCluster declarations (GKE / EKS / BYO / future Nomad or Swarm)\nHelm-managed add-ons + TLS + OIDC"]
  end
  subgraph Tier2["Tier 2: infra/shared (once per product repo)"]
    T2["Per-product cloud project + Docker Registry + K8s log sink\nNeon project + Kinde project + Optional Vercel project\nOptional openbase.NewProject (DefaultCluster pin) or dedicated openbase.NewCluster"]
  end
  subgraph Tier3["Tier 3: infra/env (dev, stage, prod, preview-*)"]
    T3["openbase.NewService & openbase.NewSandboxPool + Stateful branches/buckets\nAuto memoized DefaultPlatform/DefaultShared + Auto Namespace/RBAC + Cross-provider Links"]
  end

  T1 -.->|"auto memoized DefaultPlatform(ctx)"| T2
  T1 -.->|"auto memoized DefaultPlatform(ctx)"| T3
  T2 -.->|"auto memoized DefaultShared(ctx)"| T3
```

#### Layer-by-Layer Comparison Summary

| Option | `infra/platform` | `infra/shared` (memoized `platform`) | `infra/env` (memoized `platform` + `shared`) | Multi-Cloud / Multi-Cluster Placement Rule |
| --- | --- | --- | --- | --- |
| **Option 1: Explicit `openbase.NewCluster` + `openbase.NewService` (Chosen)** | Cloud accounts (`vercel`, `gcp` + `Budgets`, `aws`, `neon`, `kinde`) stay pure cloud-account primitives; each cluster is declared explicitly via `openbase.NewCluster` (`gcp.GKE(...)`, `aws.EKS(...)`, `openbase.Kubeconfig(...)`, or future Nomad/Docker Swarm drivers). | `gcp.NewProject`, `neon.NewProject`, `kinde.NewProject`, optional `vercel.NewProject`, plus optional `openbase.NewProject` (pins `DefaultCluster`) or dedicated `openbase.NewCluster` on graduation. | `neon.NewDatabase`, `gcp.NewBucket`, `kinde.NewOidcApp`, optional `vercel.NewWebApp`, **`openbase.NewService`**, **`openbase.NewSandboxPool`**. | Explicit `Cluster` on service -> else project-level `DefaultCluster`/dedicated `Cluster` in `shared` -> else sole/`Default: true` platform cluster -> else **fail fast (`core.ErrAmbiguousResource`)**. |
| **Option 2: Provider-Scoped Everything (`gcp.NewAccount` Clusters + `gcp.NewService`)** | `gcp.NewAccount` (with `Budgets` + `Clusters` map) and/or `aws.NewAccount` (with `Clusters` map), plus `vercel`, `neon`, `kinde`. | `gcp.NewProject` (sets `DefaultCluster: "shared"` or provisions a dedicated `Cluster: &gcp.GKEConfig{...}` in the product's own GCP project), `neon.NewProject`, `kinde.NewProject`, optional `vercel.NewProject`. | `neon.NewDatabase`, `gcp.NewBucket`, `kinde.NewOidcApp`, optional `vercel.NewWebApp`, **`gcp.NewService`** / **`gcp.NewSandboxPool`** (and **`aws.NewService`** for AWS). | Package chooses cloud (`gcp` vs `aws`); within a cloud: explicit `Cluster` on service -> else `gcp.NewProject`'s `DefaultCluster` or dedicated `Cluster` in `shared` -> else sole/`Default: true` cluster on `Account` -> else **fail fast (`core.ErrAmbiguousResource`)**. |
| **Option 3: Embedded Account Clusters (`gcp.NewAccount` Clusters) + `openbase.NewService`** | `gcp.NewAccount` (with `Budgets` + `Clusters`) and/or `aws.NewAccount` (`Clusters`) register named `openbase-cluster` entries implicitly; `openbase.NewCluster` is only needed for BYO/non-cloud clusters. | `gcp.NewProject` (sets `DefaultCluster: "gcp-shared"` or graduates to a dedicated `Cluster: &gcp.GKEConfig{...}` with zero `infra/env` changes), `neon.NewProject`, `kinde.NewProject`, optional `vercel.NewProject`. | `neon.NewDatabase`, `gcp.NewBucket`, `kinde.NewOidcApp`, optional `vercel.NewWebApp` / `gcp.NewCloudRunService`, **`openbase.NewService`** (with `.K8s()` escape hatch), **`openbase.NewSandboxPool`**. | Explicit `Cluster` on service -> else project-level `DefaultCluster`/dedicated `Cluster` exported by `gcp.NewProject` (or `aws.NewProject`) in `shared` -> else sole/`Default: true` platform cluster -> else **fail fast (`core.ErrAmbiguousResource`)**. |

> **Key difference between Option 1 and Option 3:** Both give `infra/env` the exact same portable `openbase.NewService` / `openbase.NewSandboxPool` API. They differ only in **where clusters are declared** (`platform`/`shared`):
> - **Option 1** keeps `gcp.NewAccount` / `gcp.NewProject` pure GCP (never importing `pulumi-kubernetes` or Helm into `libs/components/gcp`) and declares every cluster uniformly via `openbase.NewCluster(...)`.
> - **Option 3** embeds `Clusters` directly inside `gcp.NewAccount` and `DefaultCluster`/`Cluster` inside `gcp.NewProject` so `infra/platform` stays 4 calls and `infra/shared` needs no extra `openbase.NewProject` call (at the cost of coupling `libs/components/gcp` to Kubernetes add-on lifecycle and `Protect(true)` propagation).

---

#### Option 1: Completely Abstract Kubernetes Behind `libs/components/openbase` (`openbase.NewCluster` + `openbase.NewService`) (Chosen)

Introduce `libs/components/openbase` (`package openbase`) as the portable IaC cluster and workload package (distinct from `libs/openbase`, which remains the Pulumi-free CLI/runtime client library). Cloud accounts stay pure cloud primitives (`gcp.NewAccount`, `aws.NewAccount` — never pulling `pulumi-kubernetes` into `libs/components/gcp`), while `openbase.NewCluster` owns each cluster + Helm-managed controller bootstrap via a pluggable `core.ClusterDriver` (`gcp.GKE(...)`, `aws.EKS(...)`, `openbase.Kubeconfig(...)`, and extensible in principle to non-Kubernetes cluster orchestrators such as HashiCorp Nomad or Docker Swarm, failing fast on driver-unsupported capabilities like gVisor `SandboxPool`). For Kubernetes-backed clusters, `openbase.Cluster` exposes `cluster.K8s()` and `openbase.Service` exposes `svc.K8s()` as direct operator/workload escape hatches.

**How cluster placement and conflict checks work when GCP and AWS both have clusters:**
1. Explicit `Cluster: "aws-prod"` (or `ClusterRef: ...` for a dedicated `shared` cluster) on the service/sandbox pool wins first.
2. Else project-level default pinned in `infra/shared` (`openbase.NewProject(..., &openbase.ProjectArgs{DefaultCluster: "gcp-shared"})` or a dedicated `openbase.NewCluster` in `infra/shared` on graduation — requiring zero changes in `infra/env`).
3. Else the sole cluster in `platform`, or the single cluster marked `Default: true` (at most one cluster may set `Default: true`).
4. Else **`pulumi preview` fails fast with `core.ErrAmbiguousResource`** listing available clusters (`"gcp-shared"`, `"aws-prod"`).
5. **Fail-fast conflict invariants (never silently shadow):**
   - Duplicate cluster names in the same stack fail fast via duplicate Pulumi URN and manifest key validation.
   - More than one cluster marked `Default: true` in the same stack fails fast at `pulumi preview`.
   - A dedicated cluster in `infra/shared` using the same name as a cluster in `infra/platform` fails fast with `ErrDuplicateClusterName` / `core.ErrAmbiguousResource` instead of silently shadowing, so `Cluster: "<name>"` in `infra/env` can never resolve to the wrong cluster.

**`infra/platform/main.go` (Option 1 — stack `organization/openbase/platform`):**
```go
vercelAcc, _ := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{Org: org, TeamID: teamID, TeamSlug: org}, pulumi.Protect(true))
gcpAcc, _ := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
	Org:        org,
	GCPProject: pulumi.String("devops-466002"),
	OrgID:      "835144495",
	Billing:    &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1", ImportExportDatasetID: "devops-466002:billing_export"},
	Budgets:    []gcp.BudgetSpec{{ProjectID: "devops-466002", MonthlyUSD: 150}, {ProjectID: "difflab-io", MonthlyUSD: 100}, {ProjectID: "cloudvoyant-openbase", MonthlyUSD: 50}},
	Links:      []core.OIDCProviderSource{vercelAcc, core.GitHubActionsOIDC(org)},
}, pulumi.Protect(true))
awsAcc, _ := aws.NewAccount(ctx, "aws", &aws.AccountArgs{Org: org, Region: "us-east-1"}, pulumi.Protect(true)) // illustrative multi-cloud account
_, _ = neon.NewAccount(ctx, "neon", &neon.AccountArgs{Org: org, DefaultRegionID: "aws-us-east-2"}, pulumi.Protect(true))
_, _ = kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{Org: org, Environments: kindeEnvs}, pulumi.Protect(true))

// Primary shared GCP cluster (protects VPC/GKE internally while keeping Helm add-on releases upgradeable).
cluster, _ := openbase.NewCluster(ctx, "gcp-shared", &openbase.ClusterArgs{
	Org:          org,
	Default:      true,
	Driver:       gcp.GKE(gcpAcc, &gcp.GKEConfig{Zone: "us-east1-b", AppMaxNodes: 3, SandboxMaxNodes: 4}),
	BaseDomain:   pulumi.String("based.cloudvoyant.io"),
	InternalAuth: &openbase.AuthConfig{OIDCSecret: gcp.Secret(gcpAcc, "platform-internal-oidc")},
})
_ = cluster.K8s() // Optional operator escape hatch (non-nil on K8s drivers): *kubernetes.Provider, Kubeconfig, GatewayNamespace.

// Optional second cluster on AWS EKS (or BYO K8s / future Nomad / Docker Swarm driver).
_, _ = openbase.NewCluster(ctx, "aws-prod", &openbase.ClusterArgs{
	Org:          org,
	Driver:       aws.EKS(awsAcc, &aws.EKSConfig{Region: "us-east-1", MaxNodes: 6}),
	BaseDomain:   pulumi.String("aws.based.cloudvoyant.io"),
	InternalAuth: &openbase.AuthConfig{OIDCSecret: gcp.Secret(gcpAcc, "platform-internal-oidc")},
})
```

*Created under the hood at `platform`:* Cloud accounts, WIF/OIDC providers, KMS, BigQuery billing export import, 3 billing budgets, plus per `openbase.NewCluster`: dedicated VPC + subnet, managed cluster (GKE/EKS) + node pools (protected internally), isolated ACME DNS zone + keyless WIF/IRSA IAM, Helm releases (`helm/v4.Release`) for Envoy Gateway (`extensionApis.enableBackend: true`, `GatewayClass` `eg`), `cert-manager` (with WIF SA annotation + `ClusterIssuer`), `agent-sandbox`, Knative Serving + `ClusterIP` local gateway, `PublicGateway`, wildcard TLS cert, and `openbaseManifest` `openbase-cluster` + `IdentityBroker` entries (`publicGatewayIp`, `acmeDnsNameServers`).

**`infra/shared/main.go` (Option 1 — project-level cluster pin/graduation, zero `LookupPlatform` boilerplate):**
```go
// Each NewProject auto-resolves its account from memoized DefaultPlatform(ctx).
_, _ = gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{ManageGCPProject: true, ImportProjectID: "difflab-io", RouteK8sLogs: true}, pulumi.Protect(true))
_, _ = neon.NewProject(ctx, "db", nil, pulumi.Protect(true))
_, _ = kinde.NewProject(ctx, "auth", &kinde.ProjectArgs{BaseDomain: "based.cloudvoyant.io", ProdDomain: "difflab.io", CallbackPath: "/api/auth/callback/oidc"}, pulumi.Protect(true))
// Optional: vercel.NewProject(ctx, "web", nil, pulumi.Protect(true))

// Optional: pin a platform cluster once for this whole repo (or graduate to a dedicated product-owned openbase.NewCluster here — zero changes in infra/env):
// _, _ = openbase.NewProject(ctx, "compute", &openbase.ProjectArgs{DefaultCluster: "gcp-shared"})
```

*Created under the hood at `shared`:* One memoized `"openbase-platform-ref"` `StackReference` (`organization/openbase/platform`), per-product GCP project + Artifact Registry + `$0/mo` cross-project K8s pod log sink, Neon project, Kinde NonProd/Prod apps, optional Vercel project, and optional repo-level cluster pin (or dedicated cluster on graduation). Zero K8s namespaces.

**`infra/env/main.go` (Option 1 — zero `LookupPlatform`, `LookupShared`, `LookupCluster`, or `IdentityFederations`):**
```go
db, _ := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{APIKey: cfg.RequireSecret("neonApiKey")})
artifacts, _ := gcp.NewBucket(ctx, "artifacts", nil)
auth, _ := kinde.NewOidcApp(ctx, "auth", &kinde.OidcAppArgs{CallbackPath: "/api/auth/callback/oidc"})

// Auto-resolves project/platform Default cluster ("gcp-shared") + its GKE WIF IdentityBroker.
sandboxes, _ := openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
	BaseImage:    pulumi.String(cfg.Require("sandboxImage")),
	MaxSandboxes: 10,
	IdleTTLSecs:  900,
})

// Explicitly target "aws-prod" when multi-cloud placement is needed; omit Cluster to use project/platform default ("gcp-shared").
api, _ := openbase.NewService(ctx, "api", &openbase.ServiceArgs{
	Cluster:    "aws-prod",
	Image:      pulumi.String(cfg.Require("apiImage")),
	Port:       8080,
	Protocol:   openbase.ProtocolH2C,
	Visibility: core.VisibilityAuthenticated,
	Auth:       &openbase.AuthConfig{JWT: &openbase.JWTAuthConfig{IssuerURL: auth.IssuerURL}},
	Links:      []core.Resource{db, artifacts, sandboxes},
})

// Runs on default "gcp-shared" cluster; links seamlessly to db, artifacts (auto GKE WIF), auth, and api (cross-cluster HTTPS).
web, _ := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
	Image:      pulumi.String(cfg.Require("webImage")),
	Port:       3000,
	Visibility: core.VisibilityPublic,
	Links:      []core.Resource{db, artifacts, auth, api},
})
_ = web.K8s() // Optional workload escape hatch (non-nil on K8s drivers): *kubernetes.Provider + Namespace.
```

*Created under the hood at `env`:* One memoized `"openbase-platform-ref"` + one memoized `"openbase-shared-ref"`, Neon branch, GCS bucket + keyless GKE Workload Identity IAM binding (auto-brokered from `gcp-shared`'s `IdentityBroker`), Kinde redirect URIs, one memoized Namespace (`<project>-<env>`) + `LimitRange` + RBAC on each targeted cluster, isolated sandbox Namespace + `SandboxTemplate` + `NetworkPolicy` + `ResourceQuota`, Knative `ksvc`s + `HTTPRoute`s + Envoy `SecurityPolicy` rules + auto-injected `Env`/`Secrets`.

##### Pros

- Completely hides Kubernetes, Envoy, Knative, and GKE/EKS identity plumbing from application stacks while preserving clean escape hatches (`cluster.K8s()` at `platform` for DaemonSets/OTel/policies and `svc.K8s()` at `env`).
- `"Cluster"` accurately names what is provisioned without colliding with container/language "runtime" (`gvisor`, `Node`, `Bun`) and naturally extends via `core.ClusterDriver` beyond Kubernetes (for example future HashiCorp Nomad or Docker Swarm drivers, failing fast on unsupported capabilities).
- Keeps `libs/openbase` (CLI/runtime client) 100% free of Pulumi SDK imports and keeps `libs/components/gcp` 100% pure `pulumi-gcp`.
- Cleanly separates protection and lifecycle boundaries: `gcp.NewAccount` stays `pulumi.Protect(true)` (WIF, KMS, BigQuery, Budgets), while `openbase.NewCluster` protects the underlying cloud VPC/GKE cluster internally without blocking Helm add-on upgrades via inherited `Protect(true)`.
- Clean blue/green cluster rotation (`"gcp-v1"` -> `"gcp-v2"`) and symmetrical multi-cloud/BYO support (`gcp.GKE(...)`, `aws.EKS(...)`, local `kind`, `openbase.Kubeconfig(...)`) with deterministic placement and `core.ErrAmbiguousResource` safety.
- Clean home for upcoming `openbase.NewPostgres` and `openbase.NewStorage` alongside `openbase.NewService` and `openbase.NewSandboxPool`.

##### Cons

- Introduces `libs/components/openbase` alongside `gcp`, `vercel`, `neon`, and `kinde` (with `libs/components/k8s` becoming the internal/low-level driver behind `cluster.K8s()` / `svc.K8s()`).
- `infra/platform` declares `openbase.NewCluster` alongside `gcp.NewAccount` (one extra call per cluster compared to embedding clusters inside `gcp.NewAccount`).
- Go dependency direction must stay acyclic (`gcp.GKE(...)` returns a `core.ClusterDriver` descriptor so `libs/components/openbase` never imports `gcp` and `gcp` never imports `libs/components/openbase`).

---

#### Option 2: Abstract Kubernetes Behind Provider-Specific Packages (`gcp.NewService` / `aws.NewService` + Unified `gcp.NewAccount`)

Keep OpenBase strictly provider-scoped (`gcp`, `aws`, `vercel`, `neon`, `kinde`). Fold cluster creation, add-on bootstrap, ACME DNS, and budgets directly into `gcp.NewAccount` (and future `aws.NewAccount`), and expose `gcp.NewService` + `gcp.NewSandboxPool` inside `libs/components/gcp`.

**How cluster placement is decided when GCP and AWS both have clusters:**
1. **The package chooses the cloud:** `gcp.NewService` always targets GCP; `aws.NewService` always targets AWS.
2. **Within one cloud (multiple GKE clusters on `gcp.NewAccount`):** Explicit `Cluster: "prod"` on `gcp.ServiceArgs` -> else `gcp.ProjectArgs.DefaultCluster` (or a dedicated `Cluster` on `gcp.Project`) -> else the sole cluster (or the one marked `Default: true`) on `gcp.NewAccount` -> else **fail fast with `core.ErrAmbiguousResource`**.

**`infra/platform/main.go` (Option 2):**
```go
vercelAcc, _ := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{Org: org, TeamID: teamID, TeamSlug: org}, pulumi.Protect(true))

_, _ = gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
	Org:        org,
	GCPProject: pulumi.String("devops-466002"),
	OrgID:      "835144495",
	Billing:    &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1", ImportExportDatasetID: "devops-466002:billing_export"},
	Budgets:    []gcp.BudgetSpec{{ProjectID: "devops-466002", MonthlyUSD: 150}, {ProjectID: "difflab-io", MonthlyUSD: 100}, {ProjectID: "cloudvoyant-openbase", MonthlyUSD: 50}},
	Links:      []core.OIDCProviderSource{vercelAcc, core.GitHubActionsOIDC(org)},
	Clusters: map[string]gcp.GKEConfig{
		"shared": {Default: true, Zone: "us-east1-b", BaseDomain: "based.cloudvoyant.io", InternalOIDCSecret: "platform-internal-oidc", AppMaxNodes: 3, SandboxMaxNodes: 4},
	},
}, pulumi.Protect(true))

_, _ = neon.NewAccount(ctx, "neon", &neon.AccountArgs{Org: org, DefaultRegionID: "aws-us-east-2"}, pulumi.Protect(true))
_, _ = kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{Org: org, Environments: kindeEnvs}, pulumi.Protect(true))
```

**`infra/shared/main.go` (Option 2):**
```go
_, _ = gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
	ManageGCPProject: true,
	ImportProjectID:  "difflab-io",
	RouteK8sLogs:     true,
	DefaultCluster:   "shared", // swap to Cluster: &gcp.GKEConfig{...} to graduate
}, pulumi.Protect(true))
_, _ = neon.NewProject(ctx, "db", nil, pulumi.Protect(true))
_, _ = kinde.NewProject(ctx, "auth", &kinde.ProjectArgs{BaseDomain: "based.cloudvoyant.io", ProdDomain: "difflab.io", CallbackPath: "/api/auth/callback/oidc"}, pulumi.Protect(true))
```

**`infra/env/main.go` (Option 2):**
```go
db, _ := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{APIKey: cfg.RequireSecret("neonApiKey")})
artifacts, _ := gcp.NewBucket(ctx, "artifacts", nil)
auth, _ := kinde.NewOidcApp(ctx, "auth", &kinde.OidcAppArgs{CallbackPath: "/api/auth/callback/oidc"})
sandboxes, _ := gcp.NewSandboxPool(ctx, "sandboxes", &gcp.SandboxPoolArgs{BaseImage: pulumi.String(cfg.Require("sandboxImage")), MaxSandboxes: 10, IdleTTLSecs: 900})
api, _ := gcp.NewService(ctx, "api", &gcp.ServiceArgs{Image: pulumi.String(cfg.Require("apiImage")), Port: 8080, Protocol: gcp.ProtocolH2C, Visibility: core.VisibilityAuthenticated, Auth: &gcp.AuthConfig{JWT: &gcp.JWTAuthConfig{IssuerURL: auth.IssuerURL}}, Links: []core.Resource{db, artifacts, sandboxes}})
_, _ = gcp.NewService(ctx, "web", &gcp.ServiceArgs{Image: pulumi.String(cfg.Require("webImage")), Port: 3000, Visibility: core.VisibilityPublic, Links: []core.Resource{db, artifacts, auth, api}})
```

##### Pros

- Minimal boilerplate (`infra/platform` is 4 account calls; `infra/shared` is 3 calls; `infra/env` is 5 calls).
- Preserves OpenBase's provider-scoped package convention (`gcp.*`, `vercel.*`, `neon.*`, `kinde.*`).

##### Cons

- Couples every application stack to `libs/components/gcp`; migrating to AWS, local `kind`, Hetzner, Nomad, or BYO Kubernetes requires changing Go imports and rewriting service declarations.
- Forces `gcp.NewService` to coexist awkwardly with `gcp.CloudRunService` or merge incompatible execution models.
- Suffers from the same five platform-layer coupling traps as Option 3 (below) and gives no cloud-agnostic home to `based pg` / `based storage`.

---

#### Option 3: Layered Hybrid — Embedded `gcp.NewAccount` Clusters + `openbase.NewService` in Env + Provider Adapters

Embed `Clusters` directly inside `gcp.NewAccount` (and `DefaultCluster`/`Cluster` inside `gcp.NewProject`), exporting `openbase-cluster` entries for `openbase.NewService` / `openbase.NewSandboxPool` in `infra/env`.

**`infra/platform/main.go` (Option 3):**
```go
vercelAcc, _ := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{Org: org, TeamID: teamID, TeamSlug: org}, pulumi.Protect(true))
_, _ = gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
	Org:        org,
	GCPProject: pulumi.String("devops-466002"),
	OrgID:      "835144495",
	Billing:    &gcp.BillingConfig{AccountID: "012DEE-8FDFF0-2C02F1", ImportExportDatasetID: "devops-466002:billing_export"},
	Budgets:    []gcp.BudgetSpec{{ProjectID: "devops-466002", MonthlyUSD: 150}, {ProjectID: "difflab-io", MonthlyUSD: 100}, {ProjectID: "cloudvoyant-openbase", MonthlyUSD: 50}},
	Links:      []core.OIDCProviderSource{vercelAcc, core.GitHubActionsOIDC(org)},
	Clusters: map[string]gcp.GKEConfig{
		"gcp-shared": {Default: true, Zone: "us-east1-b", BaseDomain: "based.cloudvoyant.io", InternalOIDCSecret: "platform-internal-oidc", AppMaxNodes: 3, SandboxMaxNodes: 4},
	},
}, pulumi.Protect(true))
_, _ = neon.NewAccount(ctx, "neon", &neon.AccountArgs{Org: org, DefaultRegionID: "aws-us-east-2"}, pulumi.Protect(true))
_, _ = kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{Org: org, Environments: kindeEnvs}, pulumi.Protect(true))
```

**`infra/shared/main.go` (Option 3):**
```go
_, _ = gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{ManageGCPProject: true, ImportProjectID: "difflab-io", RouteK8sLogs: true, DefaultCluster: "gcp-shared"}, pulumi.Protect(true))
_, _ = neon.NewProject(ctx, "db", nil, pulumi.Protect(true))
_, _ = kinde.NewProject(ctx, "auth", &kinde.ProjectArgs{BaseDomain: "based.cloudvoyant.io", ProdDomain: "difflab.io", CallbackPath: "/api/auth/callback/oidc"}, pulumi.Protect(true))
```

**`infra/env/main.go` (Option 3):** Identical portable `openbase.NewService` / `openbase.NewSandboxPool` calls as Option 1.

##### Pros

- 4-call `infra/platform/main.go` alongside portable `openbase.NewService` in `infra/env`.

##### Cons

- **Five platform-layer coupling traps** surfaced by embedding Kubernetes directly inside `gcp.NewAccount`:
  1. **`pulumi.Protect(true)` propagation on K8s add-on upgrades:** `Protect(true)` on `gcp.NewAccount` propagates to all child resources, blocking Envoy/Knative/`cert-manager` upgrades unless every K8s sub-resource explicitly overrides `Protect(false)`.
  2. **State & refresh blast radius:** Editing a billing budget or Vercel OIDC link inside `gcp.NewAccount` forces refreshing/diffing cluster resources alongside critical org WIF/KMS/BigQuery state.
  3. **Cluster-wide operator escape hatches:** Adding cluster-wide DaemonSets, OTel collectors, GPU plugins, or custom Envoy policies in `infra/platform` feels bolted onto `gcpAcc.Cluster(...).K8s()` rather than a first-class cluster handle.
  4. **Go dependency bloat:** Importing `libs/components/gcp` for a simple `gcp.NewBucket` or `gcp.NewCloudRunService` pulls `pulumi-kubernetes` / Helm into `go.mod` unless isolated in a subpackage.
  5. **Blue/green rotation & BYO asymmetry:** Rotating `"gcp-v1"` -> `"gcp-v2"` touches the protected `gcp.Account` component, and non-GCP/BYO clusters still require a separate `openbase.NewCluster` API anyway.

---

### Axis 2: Cross-Provider `Links` and Identity Federation Ergonomics

```mermaid
flowchart LR
  subgraph Consumers["Compute Consumers (infra/env)"]
    BS["openbase.Service\n(GKE / EKS / kind / future Nomad or Swarm)"]
    VW["vercel.WebApp\n(Vercel Edge/Serverless)"]
    CR["gcp.CloudRunService\n(GCP Serverless)"]
  end

  subgraph Targets["Linked Resources (via Links: []core.Resource)"]
    DB["neon.Database\nEnv/Secrets: DATABASE_URL, DIRECT_URL"]
    KD["kinde.OidcApp\nEnv/Secrets: OIDC_*, Auth.JWT JWKS"]
    GCS["gcp.Bucket\nIAM (WIF/SA) + Env: STORAGE_BUCKET"]
    VB["vercel.BlobStore\nSecrets: BLOB_READ_WRITE_TOKEN"]
    SVC["Other Service\nSame cluster: cluster-local DNS\nCross-cluster: HTTPS URL + auth"]
  end

  BS -->|"env/secret bindings"| DB & KD & VB
  BS -->|"auto platform GKE/EKS WIF broker"| GCS
  BS -->|"cluster-local or HTTPS"| SVC
  VW -->|"auto platform Vercel WIF broker"| GCS
  VW -->|"env/secret bindings"| DB & KD & VB
  VW -->|"HTTPS (rejects private)"| SVC
  CR -->|"native GCP SA IAM"| GCS
  CR -->|"env/secret bindings"| DB & KD
```

| Consumer -> Target | Target `infra/env` Syntax | Under-the-Hood Wiring |
| --- | --- | --- |
| `openbase.Service` -> `neon.Database` | `Links: []core.Resource{db}` | Injects `DATABASE_URL`, `DIRECT_URL` secrets via `core.LinkBindings`. |
| `openbase.Service` -> `kinde.OidcApp` | `Links: []core.Resource{auth}` | Injects Kinde OIDC env/secrets; `Auth.JWT` consumes `auth.IssuerURL`. |
| `openbase.Service` -> `gcp.Bucket` / `gcp.CloudRunService` | `Links: []core.Resource{bucket}` | Auto-resolves GKE Workload Identity broker (`principal://iam.googleapis.com/...`) from memoized `DefaultPlatform(ctx)` -> grants keyless IAM + injects `STORAGE_BUCKET` (zero manual `IdentityFederations`). |
| `vercel.WebApp` -> `gcp.Bucket` / `gcp.CloudRunService` | `Links: []core.Resource{bucket}` | Auto-resolves `gcp.Account` Vercel WIF broker from memoized `DefaultPlatform(ctx)` -> grants keyless IAM + injects WIF audience/provider env vars (zero manual `Brokers`). |
| `vercel.WebApp` <-> `openbase.Service` | `Links: []core.Resource{api}` | Injects external HTTPS URL (`<NAME>_URL`); rejects `VisibilityPrivate` at `pulumi preview`; wires bypass/M2M auth for `internal` or `preview-*` where configured. |
| `openbase.Service` <-> `openbase.Service` | `Links: []core.Resource{api}` | Same `clusterId` -> `http://<svc>.<ns>.svc.cluster.local`; different `clusterId` -> HTTPS Gateway URL; rejects cross-cluster `VisibilityPrivate` at preview. |

---

### Axis 3: Platform Add-On Lifecycle and State Hygiene

Live `CLO-295` provisioning in `devops-466002` proved that applying 6 upstream YAML manifests via Pulumi `yaml/v2.ConfigFile` bloated `platform.json` to ~36 MiB, caused first-boot Knative webhook races, and triggered Server-Side Apply conflicts on `ConfigMapPatch`.

- **3A/3C (Chosen): Helm releases (`helm/v4.Release`) inside `openbase.NewCluster` in the single platform stack:** Install Envoy Gateway, `cert-manager`, and `agent-sandbox` via official Helm charts with values overrides (`extensionApis.enableBackend: true`, `cert-manager` Workload Identity SA annotation) so zero conflicting `ConfigMapPatch` / `ServiceAccountPatch` resources exist, and store one compact release record per chart instead of hundreds of raw CRD manifests (with Knative Serving applied cleanly after webhook readiness and `PULUMI_SKIP_CHECKPOINTS=true` kept as extra safety).
- **3B (Rejected): Split into two platform stacks (`platform` + `platform-cluster`):** Adds deployment and cross-stack lookup complexity for every org when Helm releases already shrink state dramatically inside one stack.

## Decision Outcome

Chosen decisions (all finalized for `CLO-303`):

1. **Compute & platform abstraction (Axis 1 — Option 1):** Introduce **`libs/components/openbase`** (`openbase.NewCluster`, `openbase.NewProject`, `openbase.NewService`, `openbase.NewSandboxPool`, future `openbase.NewPostgres` and `openbase.NewStorage`), keeping `libs/openbase` (CLI/runtime client) free of Pulumi SDKs and `libs/components/gcp` pure `pulumi-gcp`. `openbase.NewCluster` accepts a pluggable `core.ClusterDriver` (`gcp.GKE(...)`, `aws.EKS(...)`, `openbase.Kubeconfig(...)`, extensible to Nomad/Docker Swarm) and exposes `cluster.K8s()` / `svc.K8s()` escape hatches on Kubernetes drivers.
2. **Memoized default lookups & stack address:** Memoize `DefaultPlatform(ctx)` and `DefaultShared(ctx)` per `*pulumi.Context` (matching Pulumi default providers), eliminating manual `LookupPlatform`/`LookupShared` boilerplate in the 95% path. Standardize the default platform stack address on **`organization/openbase/platform`** (one-time GCS state rename from `stacks/platform/platform.json` to `stacks/openbase/platform.json`, overridable via `openbase:platformStack` / `OPENBASE_PLATFORM_STACK`).
3. **Multi-cluster placement & conflict policy:** Allow `Default: true` on at most one `openbase.NewCluster` alongside `openbase.NewProject`'s project-level `DefaultCluster` (and per-service `Cluster` override). Precedence: `service Cluster` -> `shared project DefaultCluster / dedicated Cluster` -> `platform sole / Default: true` -> fail fast with `core.ErrAmbiguousResource`. Fail fast at `pulumi preview` on duplicate cluster names within a stack, >1 `Default: true` cluster, or cross-tier (`platform` vs. `shared`) cluster name collisions (never silently shadow).
4. **Cross-provider `Links` auto-brokering (Axis 2):** Auto-discover GKE/EKS Workload Identity and Vercel WIF `IdentityBroker`s from memoized `DefaultPlatform(ctx)` (`openbaseManifest`) so `Links: []core.Resource{...}` wires IAM + runtime bindings with zero manual `IdentityFederations` / `Brokers` in the common case.
5. **Add-on lifecycle & state hygiene (Axis 3 — Option 3A/3C):** Manage cluster add-ons inside `openbase.NewCluster` in the single platform stack using Helm releases (`helm/v4.Release`) with values overrides (eliminating SSA patch conflicts and multi-megabyte expanded CRD state bloat).

### Positive Consequences

- `cloudvoyant/platform` shrinks to pure high-level OpenBase declarations (deleting `k8s_bootstrap.go` and `budgets.go`), using `pulumi.Aliases(...)` so live `devops-466002` GKE, VPC, BigQuery, and account resources migrate with zero recreation.
- `cloudvoyant/difflab-io` (`DIFF-448`) and future product repos adopt `openbase.NewService` and `openbase.NewSandboxPool` once, with zero `k8s` imports and zero double migration.
- `libs/openbase` (CLI) stays fast and Pulumi-free, and `libs/components/gcp` stays pure `pulumi-gcp`.
- Single-pass Helm add-on installation keeps `openbase/platform.json` compact and removes SSA patch conflicts.

### Negative Consequences

- Requires a coordinated `openbase v0.10.0` implementation wave before starting `difflab-io` Wave 5 (`DIFF-448`).
- Requires a one-time GCS state rename (`stacks/platform/platform.json` -> `stacks/openbase/platform.json`) and `pulumi.Aliases(...)` verification via `pulumi preview` on live `cloudvoyant/platform`.

## References

- Linear tracking issue: [CLO-303](https://linear.app/cloudvoyant/issue/CLO-303)
- Live platform GKE rollout (`CLO-295`): `cloudvoyant/platform#3`
- Prior Kubernetes & GKE ADR: [ADR 0001](../0001-kubernetes-primitives-and-gke-cluster/ADR.md)
- Prior unified contracts ADR: [ADR 0002](../0002-unified-component-contracts-branchfrom-links-visibility/ADR.md)
- Core `Links` & `IdentityBroker` implementation: `libs/components/core/links.go`
- Existing lookup implementation: `libs/components/component.go`
