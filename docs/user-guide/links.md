---
title: Linking Resources
order: 7
---

# Linking Resources

A **Link** (`Links: []core.Resource{...}`) connects a compute service (such as `gcp.CloudRunService`, `vercel.WebApp`, or `synthetic.Service`) to upstream resources in the same environment or across stacks. One `Links` entry wires **both** least-privilege access grants (`GrantAccess`) **and** default runtime environment variables and secrets (`Bindings`).

## `Links` vs. `Branch`

| Mechanism | Scope | Purpose |
| --- | --- | --- |
| `Links` (`[]core.Resource`) | Same environment, `shared`, or cross-project `LookupEnv` | Grants IAM / Workload Identity permissions and injects default runtime `Env` / `Secrets` into a compute service. |
| `Branch` (`*core.BranchConfig`) | Cross-environment (`prod -> stage`, `dev -> preview-*`) | Defines stateful data lineage (CoW database branching or eager object-store seeding). |

## How `core.ResolveLinks` works

```mermaid
flowchart LR
    Consumer["Consumer Service\n(CloudRunService / WebApp)"] -->|"Subject + Brokers + Links"| Resolve["core.ResolveLinks"]
    Resolve -->|"1. ResolvePrincipal once per cloud"| Broker["IdentityBroker\n(e.g. gcp.WIFBroker)"]
    Broker -->|"Principals[provider]"| Grant["2. desc.GrantAccess\n(IAM / Invoker bindings)"]
    Resolve -->|"3. desc.Bindings"| Defaults["Default LinkBindings\n(Env + Secrets)"]
    Defaults -->|"4. core.MergeLinkBindings"| Merge["Caller Env / Secrets\n(always win on conflict)"]
    Merge --> Runtime["Container / Deployment\nEnv & Secret Mounts"]
```

1. **Identity brokering:** If the consumer runs on a different cloud than the linked resource (for example, a `vercel.WebApp` linking to a `gcp.Bucket` or internal `gcp.CloudRunService`), each `IdentityBroker` in `Brokers` translates the consumer's OIDC `Subject` into a federated cloud IAM principal once per consumer.
2. **Access grants:** `ResolveLinks` runs `GrantAccess` on every linked resource (or registered remote grant handler for `ScopeRef.Resource(...)`).
3. **Default runtime bindings:** `ResolveLinks` collects `LinkBindings{Env, Secrets}` from every linked resource in deterministic order.
4. **Caller overrides:** `MergeLinkBindings` overlays the consumer's explicit `Env` and `Secrets` maps on top of link defaults so caller values always win.

## Default `LinkBindings` and access matrix

| Linked resource (`Kind`) | Default `Env` bindings | Default `Secrets` bindings | Access grant (`GrantAccess`) |
| --- | --- | --- | --- |
| `neon.Database` (`neon-database`) | — | `DATABASE_URL`, `DIRECT_URL` | None required (connection-string auth) |
| `gcp.Bucket` (`gcp-bucket`) | `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, `GCP_PROJECT_ID`\* | — | `roles/storage.objectAdmin` to consumer's `gcp` principal |
| `vercel.BlobStore` (`vercel-blob`) | `BLOB_BASE_URL` | `BLOB_READ_WRITE_TOKEN` | Vercel project store connection |
| `kinde.OidcApp` (`kinde-oidc-app`) | `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URL` | `OIDC_CLIENT_SECRET` | None required |
| Peer `ServiceResource` (e.g. `premise-api`) | `PREMISE_API_URL` (`<UPPER_NAME>_URL`) | — | `roles/run.invoker` on internal/private Cloud Run services |
| `synthetic.Storage` (`synthetic-storage`) | `STORAGE_BUCKET`, `STORAGE_FALLBACK_BUCKET` (when branched) | — | Records consumer in `GrantedConsumers` |

\*`GCP_PROJECT_ID` is emitted when the bucket has a configured `GCPProject` (including via `Account`).

## Typical usage

```go
db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
	Project: neon.LookupProject(shared, "db"),
	APIKey:  neonAPIKey,
})
artifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
	Account: gcpAcc,
})
auth, err := kinde.NewOidcApp(ctx, "auth", &kinde.OidcAppArgs{
	Project: kinde.LookupProject(shared, "auth"),
})

api, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
	Account: gcpAcc,
	Project: gcp.LookupProject(shared, "gcp"),
	Image:   apiImage,
	Links:   []core.Resource{db, artifacts, auth},
	// Explicit overrides always win over linked defaults:
	Env: map[string]pulumi.StringInput{
		"APP_MODE": pulumi.String("cloud"),
	},
	Secrets: map[string]pulumi.StringInput{
		"SESSION_SECRET": sessionSecret,
	},
})
```

In this example, `api` automatically receives:
- `roles/storage.objectAdmin` on `artifacts` for its Cloud Run service account.
- Plain env vars: `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, `GCP_PROJECT_ID`, `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URL`, `OB_ENVIRONMENT`, and `APP_MODE`.
- Secret Manager mounts: `DATABASE_URL`, `DIRECT_URL`, `OIDC_CLIENT_SECRET`, and `SESSION_SECRET`.

## Collision and precedence rules

### 1. Multiple resources of the same kind

When you link more than one resource of the same kind (for example two `neon.Database` instances named `"db"` and `"analytics"`):

- The **first** resource in `Links` claims the canonical key (`DATABASE_URL`, `DIRECT_URL`).
- Each **subsequent** resource colliding on that key is automatically prefixed with its normalized uppercase name (`ANALYTICS_DATABASE_URL`, `ANALYTICS_DIRECT_URL`), computed via `core.EnvVarPrefix(name)`.
- Linking two resources with the **same name** that emit the same key fails fast during `pulumi preview` with `core.ErrDuplicateLinkBinding` so keys never collide silently.

### 2. Caller `Env` and `Secrets` always win

- Any key set in the consumer's `Env` map overrides a matching linked `Env` key **and** removes any linked `Secrets` entry with the same key.
- Any key set in the consumer's `Secrets` map overrides a matching linked `Secrets` key **and** removes any linked `Env` entry with the same key.
- A key never appears in both `Env` and `Secrets`.

## Cross-cloud links with `IdentityBroker`

To let a `vercel.WebApp` call an internal `gcp.CloudRunService` or read/write a `gcp.Bucket` without static GCP service-account JSON keys:

1. Register `vercelAcc` in `gcp.AccountArgs.Links` once in `infra/platform` to attach Vercel OIDC trust to your GCP Workload Identity Pool.
2. Pass `gcpAcc.WIFBroker("vercel")` in `vercel.WebAppArgs.Brokers` alongside the GCP resources in `Links`:

```go
web, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
	Project:   vercel.LookupProject(shared, "web"),
	SourceDir: "../../apps/web",
	Links:     []core.Resource{ordersAPI, artifacts, db, auth},
	Brokers:   []core.IdentityBroker{gcpAcc.WIFBroker("vercel")},
})
```

`ResolveLinks` invokes `WIFBroker` once to provision a federated GCP service account bound to the Vercel project's OIDC claims, then grants that service account `roles/run.invoker` on `ordersAPI` and `roles/storage.objectAdmin` on `artifacts` while wiring `ORDERS_API_URL`, `STORAGE_BUCKET`, `DATABASE_URL`, and `OIDC_*`.

## Linking cross-stack resources (`LookupShared` & `LookupEnv`)

Resources exported by `infra/shared` or by another repository's environment stack (`openbase.LookupEnv`) use typed `<pkg>.Lookup<Resource>(scope, name)` helpers that return concrete `core.Resource` refs:

```go
shared, _ := openbase.LookupShared(ctx)
premiseEnv, _ := openbase.LookupEnv(ctx, "premise-io", openbase.WithEnv(cfg.Get("premiseEnv")))

sharedAssets := gcp.LookupBucket(shared, "shared-assets")
premiseAPI := gcp.LookupCloudRunService(premiseEnv, "premise-api")

web, err := gcp.NewCloudRunService(ctx, "web", &gcp.CloudRunServiceArgs{
	Account: gcpAcc,
	Project: gcp.LookupProject(shared, "gcp"),
	Image:   webImage,
	Links:   []core.Resource{sharedAssets, premiseAPI},
})
```

Each typed ref (`gcp.LookupBucket`, `gcp.LookupCloudRunService`, `vercel.LookupWebApp`, `vercel.LookupBlobStore`, `neon.LookupDatabase`, `kinde.LookupOidcApp`, `synthetic.LookupService`) reads the upstream `openbaseManifest` and wires both IAM grants and default bindings (`STORAGE_BUCKET`, `PREMISE_API_URL`) automatically.

## Authoring custom linkable resources

### Using escape-hatch constructors

Pass `GrantAccess` and `Bindings` directly to `core.NewCustomStateless` or `core.NewCustomStateful`:

```go
cache, err := core.NewCustomStateful(ctx, "cache", &core.CustomStatefulArgs{
	Kind: "redis",
	Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
		return core.LinkBindings{
			Secrets: map[string]pulumi.StringOutput{
				"REDIS_URL": redisURL,
			},
		}, nil
	},
})
```

### Authoring reusable provider packages

1. Publish a `core.LinkDescriptor` via `res.PublishLink(ctx, desc)` with `Name`, `Kind`, `Attributes`, `StackExports`, `GrantAccess`, and `Bindings`.
2. For compute services, use `core.PeerServiceBindings(meta.Name, res.URL)` for standard `<UPPER_NAME>_URL` bindings and `core.MergeLinkBindings(resolved.Bindings, spec.Env, spec.Secrets)` to merge link defaults with caller overrides.
3. Expose a typed `Lookup<Resource>(scope *core.ScopeRef, name string) *<Resource>Ref` implementing `core.Resource` so downstream stacks can link your resource across stack boundaries without untyped strings.

## Related guides

- [Component Lookups](./component-lookups.md) — Resolve `LookupPlatform`, `LookupShared`, and cross-project `LookupEnv` scopes.
- [Defining Stateless Resources](./stateless-resources.md) — Configure `core.ServiceResource` and 3-tier `core.Visibility`.
- [Defining Stateful Resources](./stateful-resources.md) — Configure unified `core.BranchConfig` data lineage.
- [Managing Secrets](./secrets.md) — Store stack secrets and understand GCP Secret Manager vs. Vercel sensitive env vars.
