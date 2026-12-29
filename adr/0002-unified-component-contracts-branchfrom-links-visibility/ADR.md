---
title: 'Unified OpenBase component contracts: BranchConfig, Links bindings, 3-tier Visibility, and cross-project LookupEnv'
status: accepted
deciders: 'OpenBase maintainers'
date: '2026-12-26'
---

# Unified OpenBase component contracts: BranchConfig, Links bindings, 3-tier Visibility, and cross-project LookupEnv

## Context and Problem Statement

OpenBase (`github.com/cloudvoyant/openbase/libs/components`) grew organically across GCP, Vercel, Neon, Kinde, and Synthetic providers. Before adding Kubernetes (`libs/components/k8s`, see [ADR 0001](../0001-kubernetes-primitives-and-gke-cluster/ADR.md)) and deploying hosted SaaS stacks (such as `cloudvoyant/difflab-io` and multi-repo organizations), five API inconsistencies create unnecessary boilerplate and mental overhead:

1. **Asymmetric branching (`BranchFrom` vs. `Seed`):** `neon.DatabaseArgs` uses flat `BranchFrom`, `BranchStackRef`, and `ParentBranchID` fields (`stage <- prod`, `preview-* <- dev`), whereas `gcp.BucketArgs` and `vercel.BlobStoreArgs` combine flat `BranchFrom`/`BranchStackRef` with a separate `Seed *core.SeedConfig` (`preview-* <- dev` only). There is no single uniform struct to configure, inspect, or disable branching across stateful resources.
2. **IAM-only `Links` without runtime bindings:** `core.LinkDescriptor` (`libs/components/core/links.go`) supports `GrantAccess` (IAM) and raw `Attributes`, forcing `vercel.WebApp` to hardcode special-case `vercel-blob` env injection and forcing `difflab-io/infra/env/main.go` to hand-provision a GCP `ServiceAccount`, static JSON private key, and manual `DIFFLAB_STORAGE_*` env/secret vars just to use a `gcp.Bucket`.
3. **Fragmented Service and `Visibility` models:** `gcp.CloudRunService` defines `VisibilityPublic` / `VisibilityInternal` / `VisibilityWorker`, `synthetic.Service` has no `Visibility`, and `vercel.WebApp` handles protection separately.
4. **Missing cross-project environment lookup:** `openbase.LookupPlatform` and `openbase.LookupShared` resolve org and same-project stacks, but separate SaaS repositories sharing one Pulumi backend (such as `provider-app` and `consumer-app`) cannot look up each other's matching environment stacks (`dev -> dev`, `preview-* -> dev`, `prod -> prod`).
5. **Verbose Neon project naming:** `neon.NewProject` defaults the Neon project name to `meta.CanonicalName` (for example `difflab-io-db` instead of `difflab-io`) and lacks a display-name override field like `vercel.ProjectArgs.VercelProjectName`.

If we add `libs/components/k8s` before unifying these core contracts, Kubernetes primitives will either fork away from existing providers or freeze today's inconsistencies into a larger public Go API.

## Decision Drivers

- Give every OpenBase provider (`gcp`, `vercel`, `neon`, `kinde`, `k8s`, `synthetic`) one predictable mental model for branching, linking, service visibility, and cross-stack lookups.
- Preserve existing Pulumi state on live `cloudvoyant/platform` and `cloudvoyant/difflab-io` stacks with zero unintended replacements (`pulumi.Aliases(...)` + `pulumi preview` verification).
- Keep zero cross-provider SDK coupling inside `libs/components/core` (core defines interfaces and plain value types only).
- Make the common path require zero boilerplate (`Branch: nil` applies safe tier defaults; `Links: []core.Resource{...}` wires both IAM and runtime env/secret bindings).

## Considered Options

### Axis 1: Stateful Branching Contract (`BranchFrom` / `Seed`)

```mermaid
flowchart LR
  subgraph Current["Current (Asymmetric)"]
    N1["neon.DatabaseArgs\nBranchFrom + BranchStackRef + ParentBranchID"]
    G1["gcp.BucketArgs\nBranchFrom + BranchStackRef + Seed *core.SeedConfig"]
    V1["vercel.BlobStoreArgs\nBranchFrom + BranchStackRef + Seed *core.SeedConfig"]
  end

  subgraph Unified["Option 1A (Chosen): Uniform core.BranchConfig"]
    BC["Branch *core.BranchConfig\nFrom | Disabled | StackRef | Source | Seed"]
    N2["neon.DatabaseArgs\nCoW default: stage<-prod, preview<-dev"]
    G2["gcp.BucketArgs\nEager seed default: preview<-dev"]
    V2["vercel.BlobStoreArgs\nEager seed default: preview<-dev"]
    C2["core.CustomStatefulArgs"]
    BC --> N2
    BC --> G2
    BC --> V2
    BC --> C2
  end
```

#### Option 1A: Single Nested `Branch *core.BranchConfig` on Every Stateful Resource (Chosen)

Consolidate `BranchFrom`, `BranchStackRef`, `ParentBranchID`/`Source`, disable toggle, and object-store copy caps into one `core.BranchConfig` struct shared by `neon.DatabaseArgs`, `gcp.BucketArgs`, `vercel.BlobStoreArgs`, `synthetic.StorageArgs`, and `core.CustomStatefulArgs`. Leaving `Branch: nil` applies each resource's safe tier default (copy-on-write `stage <- prod` and `preview-* <- dev` for databases; eager bounded seed `preview-* <- dev` for object stores). Passing `&core.BranchConfig{Disabled: true}` turns off branching identically on every stateful component. Keep deprecated flat `BranchFrom` / `Seed` fields as thin compatibility shims during the transition where needed so existing callers compile cleanly.

##### Pros

- One struct and one mental model across every database, bucket, blob store, and custom stateful resource.
- Cleanly separates **branch lineage** (`Branch.From`, `Branch.StackRef`, `Branch.Source`, `Branch.Disabled`) from **object-copy bounds** (`Branch.Seed.MaxObjects`, `Branch.Seed.MaxBytes`).
- Eliminates ambiguity between "unset (use tier default)" and "explicitly disabled (`Disabled: true`)".

##### Cons

- Adds one level of struct nesting when customizing branching (zero nesting on the 95% default case where `Branch` is omitted).

#### Option 1B: Keep Flat `BranchFrom` + Separate `SeedConfig` Fields on Each Provider

##### Pros

- Zero struct changes for existing callers.

##### Cons

- Every new stateful component (`k8s.NewDatabase`, `k8s.NewBucket`, future Redis/KV) repeats the same 4 to 5 inconsistent fields (`BranchFrom`, `BranchStackRef`, `ParentBranchID`, `Seed`).

### Axis 2: `Links` Runtime Env/Secret Bindings vs. IAM-Only Links

#### Option 2A: First-Class `Bindings` (IAM + Runtime Env & Secrets) on `core.LinkDescriptor` (Chosen)

Extend `core.LinkDescriptor` so any `core.Resource` can advertise default runtime environment variables and secrets alongside `GrantAccess` IAM grants. `core.ResolveLinks` returns both resolved IAM principals and merged default env/secret bindings (`LinkBindings`), while explicit caller `Env` and `Secrets` maps always override defaults.

##### Pros

- Linking `db`, `artifacts`, `auth`, and `premiseAPI` in `Links: []core.Resource{...}` wires both IAM/Workload Identity/NetworkPolicy **and** standard runtime env vars (`DATABASE_URL`, `DIRECT_URL`, `STORAGE_BUCKET`, `OIDC_ISSUER_URL`, `PREMISE_API_URL`) automatically.
- Removes provider-specific link hacks (such as `vercel`'s special-case `injectLinkedBlobEnvVars`) and deletes 40+ lines of manual GCP SA key boilerplate in `difflab-io`.
- Caller `Env` and `Secrets` remain an explicit escape hatch that always takes precedence over link defaults.

##### Cons

- Consumers must follow or override OpenBase's documented default binding key names (prevented from surprise collisions by explicit prefix/key documentation and collision checks).

#### Option 2B: Keep `Links` IAM-Only and Require Manual `Env` / `Secrets` Maps

##### Pros

- Every single environment variable is spelled out line-by-line in `infra/env/main.go`.

##### Cons

- Forces every application stack to duplicate the exact same `DATABASE_URL`, `OIDC_*`, bucket, and peer service URL wiring across every repo.

### Axis 3: Service & 3-Tier `Visibility` Abstraction

#### Option 3A: Shared `core.Visibility` (`public` | `internal` | `private`) and `core.ServiceResource` Interface (Chosen)

Define `core.Visibility` (`VisibilityPublic`, `VisibilityInternal`, `VisibilityPrivate`) and `core.ServiceResource` in `libs/components/core` and align `gcp.CloudRunService`, `k8s.Service`, `vercel.WebApp`, and `synthetic.Service` onto the same 3-tier contract (retaining `gcp.VisibilityWorker` as a deprecated alias for `core.VisibilityPrivate`).

##### Pros

- One consistent visibility vocabulary across Cloud Run, Kubernetes, Vercel, and synthetic test doubles.
- Matches [ADR 0001](../0001-kubernetes-primitives-and-gke-cluster/ADR.md)'s 3-tier `public | internal | private` Gateway + `SecurityPolicy` model cleanly.

##### Cons

- Requires updating `gcp.CloudRunService` docs and tests to map `worker` as a backward-compatible alias for `private`.

#### Option 3B: Keep Provider-Specific Visibility Constants

##### Pros

- No changes in `libs/components/gcp`.

##### Cons

- Forces consumers migrating between Cloud Run and Kubernetes to translate `worker` vs. `private` and learn separate visibility contracts per provider.

### Axis 4: Cross-Project Environment Lookup (`openbase.LookupEnv`) and Shared/Env Naming

#### Option 4A: Add `openbase.LookupEnv(ctx, project, opts...)` + Clean `neon.Project` Default Naming (Chosen)

Add `openbase.LookupEnv(ctx, project, opts...)` in `libs/components` alongside `LookupPlatform` and `LookupShared`, defaulting target stack resolution to `prod -> prod`, `stage -> stage`, `dev -> dev`, and `preview-* -> dev` (with `openbase.WithEnv(...)` override for coordinated cross-repo PR testing). Default `neon.NewProject` display name to `<project>` (with explicit `NeonProjectName` override and `pulumi.Aliases` / `IgnoreChanges` protection for existing stacks). Document the shared-vs-env boundary cleanly: `infra/shared` holds cross-env containers (`neon.Project`, `gcp.Project` Artifact Registry, `kinde.Project`, `vercel.Project`), while `infra/env` holds isolated per-env resources (`neon.Database`, `gcp.Bucket`, `vercel.BlobStore`, `k8s.Service`, `k8s.SandboxPool`).

##### Pros

- Separate SaaS repos sharing one Pulumi state backend (for example `provider-app` and `consumer-app`) link across project boundaries in two lines without hardcoding stack reference strings.
- Preview stacks in a consumer repo never fail looking for a nonexistent preview stack in a provider repo unless explicitly opted in via `WithEnv`.
- Cleaner Neon project names (`difflab-io` instead of `difflab-io-db`) matching `vercel.Project`.

##### Cons

- Existing Neon projects already provisioned under `<project>-db` must keep their live name via `IgnoreChanges` or explicit `NeonProjectName` during upgrade so Pulumi does not replace them.

#### Option 4B: Require Manual `pulumi.NewStackReference` for Cross-Project Dependencies

##### Pros

- Smaller root `libs/components` surface.

##### Cons

- Every consumer repo re-implements `preview-* -> dev` fallback logic and parses `openbaseManifest` manually.

## Decision Outcome

Chosen options: 1A, 2A, 3A, and 4A. OpenBase refines its core component contracts in Wave 1 (`DIFF-344`) before adding `libs/components/k8s` (`CLO-290`), preserving all live Pulumi state with `pulumi.Aliases(...)`.

### 1. Unified Go Interfaces (`libs/components` & `libs/components/core`)

```go
package core

// Visibility defines the 3-tier network and edge-auth exposure contract across OpenBase compute services.
type Visibility string

const (
	// VisibilityPublic exposes the service to the public internet (with optional/default preview edge protection).
	VisibilityPublic Visibility = "public"
	// VisibilityInternal exposes the service only behind platform edge auth (GCP IAM or Envoy Gateway SecurityPolicy).
	VisibilityInternal Visibility = "internal"
	// VisibilityPrivate restricts the service to internal network / cluster-local traffic only.
	VisibilityPrivate Visibility = "private"
)

// ServiceResource is satisfied by every OpenBase compute service (k8s.Service, gcp.CloudRunService, vercel.WebApp, synthetic.Service).
type ServiceResource interface {
	StatelessResource
	ServiceURL() pulumi.StringOutput
	ServiceVisibility() Visibility
}

// SeedLimits caps eager object-store copying when Branching non-CoW storage (GCS, Vercel Blob).
type SeedLimits struct {
	MaxObjects int
	MaxBytes   int64
}

// BranchConfig is the unified cross-environment data lineage contract for every StatefulResource.
type BranchConfig struct {
	// From is a direct override for single-env/test stacks (validated against the active environment).
	From string
	// StageFrom declares the parent environment when stack == "stage" (default: "prod" on DBs, "" on buckets).
	StageFrom string
	// PreviewFrom declares the parent environment when stack == "preview-*" (default: "dev").
	PreviewFrom string
	// Disabled explicitly disables default tier branching and creates an empty standalone store/branch.
	Disabled bool
	// StackRef overrides the Pulumi StackReference name used to read the parent environment's resource output.
	StackRef string
	// Source overrides the raw upstream native identifier (Neon parent branch ID, source GCS bucket, or source Blob token).
	Source pulumi.StringInput
	// Seed optionally bounds eager object copying for non-CoW storage resources (ignored on envs that do not branch).
	Seed *SeedLimits
}

// LinkBindings carries default non-secret environment variables and secret bindings advertised by a linked Resource.
type LinkBindings struct {
	Env     map[string]pulumi.StringOutput
	Secrets map[string]pulumi.StringOutput
}

// LinkDescriptor extends IAM GrantAccess with optional runtime Env/Secret bindings.
type LinkDescriptor struct {
	Name         string
	Kind         string
	Attributes   map[string]pulumi.StringOutput
	StackExports map[string]pulumi.Input
	GrantAccess  func(LinkGrantContext) error
	Bindings     func(LinkGrantContext) (LinkBindings, error)
}
```

```go
package components // github.com/cloudvoyant/openbase/libs/components

// LookupOption customizes cross-stack LookupPlatform, LookupShared, or LookupEnv resolution.
type LookupOption func(*lookupConfig)

// WithEnv overrides the target environment stack for LookupEnv (for example "preview-pr-99" in coordinated cross-repo PR tests).
func WithEnv(env string) LookupOption

// WithStackRef overrides the full Pulumi stack reference ("<org>/<project>/<stack>").
func WithStackRef(stackRef string) LookupOption

// LookupEnv creates a ScopeRef for another OpenBase project's matching environment stack on the shared backend.
// Default mapping: prod -> prod, stage -> stage, dev -> dev, preview-* -> dev (override with WithEnv).
func LookupEnv(ctx *pulumi.Context, project string, opts ...LookupOption) (*core.ScopeRef, error)
```

### 2. Before vs. After Developer Experience

**Before (today in `difflab-io/infra/env/main.go`):**

```go
// Asymmetric branching: flat BranchFrom on neon, nested SeedConfig on gcp.Bucket.
db, _ := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{Project: dbProj, APIKey: neonKey})
artifacts, _ := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Seed:    &core.SeedConfig{Disabled: true},
})

// Manual SA + IAM + static JSON key decoding + manual env/secret plumbing (~45 lines).
sa, _ := serviceaccount.NewAccount(ctx, "artifacts-sa", ...)
storage.NewBucketIAMMember(ctx, "artifacts-sa-admin", ...)
saKey, _ := serviceaccount.NewKey(ctx, "artifacts-sa-key", ...)
gcsPrivateKey := extractServiceAccountPrivateKey(saKey.PrivateKey)
// ...then manually pass DATABASE_URL, OIDC_*, DIFFLAB_STORAGE_* into web!
```

**After (unified contracts in `DIFF-344` + `CLO-290`):**

```go
	// Uniform BranchConfig across every stateful resource (infra/env always calls NewDatabase / NewBucket / NewBlobStore, never NewBranch).
	db, _ := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
		Project: neon.LookupProject(shared, "db"),
		APIKey:  neonKey,
	})
	artifacts, _ := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
		Account: gcpAcc,
		Branch:  &core.BranchConfig{Disabled: true},
	})

// Optional cross-project lookup across separate SaaS repos (dev->dev, preview-*->dev, prod->prod).
providerEnv, _ := openbase.LookupEnv(ctx, "provider-app", openbase.WithEnv(cfg.Get("providerEnv")))
providerAPI := k8s.LookupService(providerEnv, "provider-api")

// Links wire BOTH IAM (Workload Identity / WIF / NetworkPolicy) AND default runtime env/secrets.
// Explicit Env/Secrets entries override link defaults when needed.
web, _ := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster:    cluster,
	Image:      webImage,
	Port:       3000,
	Visibility: core.VisibilityPublic,
	Links:      []core.Resource{db, artifacts, auth, providerAPI},
	Secrets:    map[string]pulumi.StringInput{"SESSION_SECRET": sessionSecret},
})
```

### 3. `BranchConfig` Pulumi Go API Patterns (`infra/env/main.go`)

Consumer stacks always declare the logical resource (`neon.NewDatabase`, `gcp.NewBucket`, `vercel.NewBlobStore`, or `core.NewCustomStateful`) — never `NewBranch`. Because `StageFrom` and `PreviewFrom` declare per-tier lineage directly on `core.BranchConfig`, one `infra/env/main.go` serves `dev`, `stage`, `prod`, and `preview-*` with zero `if ctx.Stack()` branches:

```go
// 1. Default (zero config — 95% of apps):
//    neon.Database: stage <- prod (CoW), preview-* <- dev (CoW).
//    gcp.Bucket: preview-* <- dev (AfterCreate seed), dev/stage/prod start empty.
db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
	Project: neon.LookupProject(shared, "db"),
	APIKey:  neonAPIKey,
})
artifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
})

// 2. Disable preview branching (always start empty):
emptyArtifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch:  &core.BranchConfig{Disabled: true},
})

// 3. Cap preview seed size (no-op on dev/stage/prod, applied automatically on preview-*):
boundedArtifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch: &core.BranchConfig{
		Seed: &core.SeedLimits{MaxObjects: 500, MaxBytes: 250 << 20},
	},
})

// 4. Customize per-tier parents declaratively (e.g. opt into seeding stage from prod):
seededAll, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
	Branch: &core.BranchConfig{
		StageFrom:   "prod",
		PreviewFrom: "dev",
		Seed:        &core.SeedLimits{MaxObjects: 500, MaxBytes: 250 << 20},
	},
})

// 5. Explicit parent stack / raw native ID escape hatch (single-env or test stacks):
customDB, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
	Project: neon.LookupProject(shared, "db"),
	APIKey:  neonAPIKey,
	Branch: &core.BranchConfig{
		From:     "dev",
		StackRef: "cloudvoyant/difflab-io/dev", // or Source: pulumi.String("br-...")
	},
})
```

### 4. How Preview Branching Works Step by Step (DBs vs. Buckets)

When a pull request opens and CI runs `pulumi up --stack preview-pr-42` against `infra/env/main.go`, OpenBase resolves each stateful resource's parent from the shared Pulumi backend and isolates preview data using the best mechanism the provider supports: **instant copy-on-write** for Neon Postgres and **one-time `AfterCreate` hook seeding** into an isolated bucket for GCS and Vercel Blob.

```mermaid
sequenceDiagram
  participant CI as "PR #42 CI (pulumi up --stack preview-pr-42)"
  participant DevStack as "Shared Pulumi Backend (<org>/<project>/dev)"
  participant Neon as "Neon Postgres (CoW)"
  participant GCS as "GCS / Vercel Blob (Eager Seed)"

  CI->>DevStack: 1. Read openbaseManifest for matching resource name in dev
  DevStack-->>CI: 2. Return dev branchId (for db) and dev bucketName (for artifacts)

  rect rgb(235, 245, 255)
    Note over CI,Neon: Database path (instant copy-on-write)
    CI->>Neon: 3a. neon.NewBranch(name="preview-pr-42", parentId=dev.branchId)
    CI->>Neon: 3b. neon.NewEndpoint(suspendTimeout=300s, scale-to-zero)
    Neon-->>CI: 3c. Instant CoW snapshot of dev schema + data + roles (zero bytes copied)
  end

  rect rgb(240, 250, 240)
    Note over CI,GCS: Object storage path (isolated bucket + one-time AfterCreate seed hook)
    CI->>GCS: 4a. Create new bucket "<project>-preview-pr-42-artifacts" (ForceDestroy=true)
    CI->>GCS: 4b. Pulumi AfterCreate hook copies objects dev -> preview (bounded by Seed.MaxObjects / MaxBytes)
    Note over GCS: Hook runs only on initial create; skipped if Branch.Disabled = true
  end

  Note over CI,GCS: PR #42 writes hit only preview-pr-42. On PR close, pulumi destroy deletes the branch and bucket without touching dev.
```

- **Parent resolution (multi-resource safe):** `BranchConfig` opens a Pulumi `StackReference` to `<org>/<project>/<Branch.From>` (overridable via `Branch.StackRef`) and looks up the parent attribute (`branchId`, `bucketName`, or `blobReadWriteToken`) inside `openbaseManifest` by **matching component name** (falling back to flat stack outputs for older stacks). That lets stacks with multiple databases or buckets branch each one from its matching parent in `dev` or `prod`.
- **Neon Postgres (`neon.NewDatabase`):**
  - `stage` branches from `prod` (`SuspendSeconds: 0`, protected); `preview-*` branches from `dev` (`SuspendSeconds: 300`, scale-to-zero, unprotected).
  - Child branches inherit roles and databases from the parent branch automatically, so `neon.NewDatabase` creates only the `Branch` + `Endpoint` and resolves credentials without recreating roles.
- **Object Storage (`gcp.NewBucket` and `vercel.NewBlobStore`):**
  - `preview-*` creates a brand-new isolated bucket (`ForceDestroy: true`, versioning/soft-delete off) and attaches a Pulumi **`AfterCreate` ResourceHook** that copies objects from `dev` once at creation time, bounded by `Branch.Seed.MaxObjects` and `Branch.Seed.MaxBytes`.
  - Subsequent `pulumi up` pushes on the same PR do **not** re-run the `AfterCreate` hook, so preview uploads are preserved across commits.
  - `stage` does **not** seed from `prod` by default (preventing accidental bulk copies of large or sensitive prod buckets); teams can opt in explicitly with `Branch: &core.BranchConfig{From: "prod", Seed: &core.SeedLimits{...}}`.
  - Passing `Branch: &core.BranchConfig{Disabled: true}` creates an empty standalone branch or bucket with zero parent lookup and no seed hook.

### 5. Default `BranchConfig` Behavior Matrix

| Component | Default on `prod` | Default on `stage` | Default on `dev` | Default on `preview-*` | Disable Branching |
| --- | --- | --- | --- | --- | --- |
| `neon.Database` | Root/main branch (protected) | CoW branch from `prod` (protected) | Persistent branch | CoW branch from `dev` | `Branch: &core.BranchConfig{Disabled: true}` |
| `gcp.Bucket` | Empty bucket (protected, versioned) | Empty bucket (protected, versioned) | Persistent bucket | Eager seed from `dev` (bounded by `Seed`) | `Branch: &core.BranchConfig{Disabled: true}` |
| `vercel.BlobStore` | Empty store (protected) | Empty store (protected) | Persistent store | Eager seed from `dev` (bounded by `Seed`) | `Branch: &core.BranchConfig{Disabled: true}` |
| `core.CustomStateful` | No branch (protected) | Configurable via `Branch.From` (protected) | No branch | Configurable via `Branch.From` | `Branch: &core.BranchConfig{Disabled: true}` |

### 6. Default `Links` Runtime Binding Keys

| Linked Resource Kind | Default Env Bindings | Default Secret Bindings | IAM / Network Grant |
| --- | --- | --- | --- |
| `neon-database` (`db`) | — | `DATABASE_URL`, `DIRECT_URL` | None required (connection string auth) |
| `gcp-bucket` (`artifacts`) | `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, `GCP_PROJECT_ID` | — | `roles/storage.objectAdmin` via WIF / GKE Workload Identity |
| `vercel-blob` | `BLOB_BASE_URL` | `BLOB_READ_WRITE_TOKEN` | Vercel project store connection |
| `kinde-oidc-app` (`auth`) | `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URL` | `OIDC_CLIENT_SECRET` | None required |
| Peer `ServiceResource` (`sandbox-api` or cross-project `provider-api`) | `SANDBOX_API_URL` / `PROVIDER_API_URL` (cluster-local if same `clusterId`, HTTPS otherwise) | — | Cloud Run IAM invoker or K8s `NetworkPolicy` |

When multiple resources of the same kind are linked (for example two `neon.Database` instances named `"db"` and `"analytics"`), bindings are prefixed by normalized resource name (`ANALYTICS_DATABASE_URL`) or overridden explicitly via `Env`/`Secrets` so keys never collide silently.

### 7. Backward-Compatibility and Pulumi State Safety

- Every refactored component attaches `pulumi.Aliases([]pulumi.Alias{...})` whenever a resource type token, logical child name, or parent relationship changes.
- `neon.NewProject` preserves existing live Neon projects (avoiding destructive recreate on rename) by defaulting new projects to `<project>` while supporting `NeonProjectName` and protecting existing names via `IgnoreChanges` or explicit override on migrated stacks.
- Deprecated compatibility fields (`BranchFrom string`, `Seed *core.SeedConfig`, `gcp.VisibilityWorker`) remain accepted through the transition release so live `cloudvoyant/platform` and `cloudvoyant/difflab-io` stacks upgrade with zero breaking `pulumi preview` diffs.

### Positive Consequences

- Every stateful resource shares one `core.BranchConfig` contract; every compute service shares one `core.ServiceResource` + 3-tier `core.Visibility` contract.
- Linking resources in `Links` removes manual IAM + env/secret boilerplate across `gcp`, `vercel`, and `k8s`.
- Cross-repo SaaS stacks connect cleanly via `openbase.LookupEnv` with safe `preview-* -> dev` fallback.

### Negative Consequences

- Introduces small deprecation shims (`BranchFrom`, `Seed`, `gcp.VisibilityWorker`) to maintain during the transition window until existing consumers migrate.
- Requires documenting exact default `Links` env var key names in `docs/user-guide/` and `docs/api/` so consumers know when to rely on defaults vs. override in `Env`/`Secrets`.

### Open Unknowns

- Whether multi-database / multi-bucket `Links` should always emit both canonical unprefixed keys (for the first/primary resource named `"db"` or `"artifacts"`) and `<NAME>_*` keys, or fail fast on duplicate kind without explicit `Env` mapping.

## Decision History

- `2026-12-26`: Added declarative `StageFrom` / `PreviewFrom` fields on `core.BranchConfig`, 5 concrete `infra/env/main.go` Go usage examples, and the step-by-step DB (CoW) vs. bucket (`AfterCreate` seed hook) preview branching sequence diagram. Status remains `proposed`.
- `2026-12-27`: Implemented in `DIFF-344` across `libs/components`, `core`, `neon`, `gcp`, `vercel`, `kinde`, and `synthetic` with backward-compatible shims and live `pulumi preview` verification on `cloudvoyant/platform` and `cloudvoyant/difflab-io`. Status updated to `accepted`.
- `2026-12-28`: Replaced stale `premise-io` cross-project examples with general `provider-app`/`consumer-app` examples (keeping `openbase.LookupEnv` and `Links` contracts unchanged). Status remains `accepted`.

## References

- OpenBase interface unification issue: [DIFF-344](https://linear.app/cloudvoyant/issue/DIFF-344/unify-openbase-component-branching-sharedenv-resource-interfaces-and)
- Companion Kubernetes & GKE ADR: [ADR 0001](../0001-kubernetes-primitives-and-gke-cluster/ADR.md)
- Solution architecture & stack blueprints: [solution-architecture.md](../0001-kubernetes-primitives-and-gke-cluster/solution-architecture.md)
- Existing OpenBase scope architecture: [docs/architecture/scopes.md](../../docs/architecture/scopes.md)
