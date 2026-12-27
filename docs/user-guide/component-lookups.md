---
title: Component Lookups
order: 4
---

# Component Lookups

OpenBase connects your `platform`, `shared`, and `env` Pulumi stacks—including separate SaaS repositories sharing one backend—through typed cross-stack lookups (`openbase.LookupPlatform`, `openbase.LookupShared`, `openbase.LookupEnv`, `<pkg>.LookupAccount`, and `<pkg>.LookupProject`) backed by `openbaseManifest` exports.

## 1. Automatic manifest publication (`PublishLink`)

Every built-in `NewAccount`, `NewProject`, and environment resource constructor calls `PublishLink(ctx, desc)`, which invokes `core.RecordStackExports(ctx, desc)` automatically. This exports both non-colliding top-level stack outputs and the structured `openbaseManifest` map keyed by each component's alias name (for example `"gcp"`, `"vercel"`, `"web"`, `"db"`).

## 2. Look up organization accounts (`LookupPlatform` + `LookupAccount`)

In `infra/shared/main.go` (or `infra/env/main.go` when creating account-scoped resources like `gcp.NewBucket` or `gcp.WIFBroker`), call `openbase.LookupPlatform(ctx)`:

```go
plat, err := openbase.LookupPlatform(ctx)
if err != nil {
	return err
}

gcpAcc := gcp.LookupAccount(plat, "gcp")
vercelAcc := vercel.LookupAccount(plat, "vercel")
neonAcc := neon.LookupAccount(plat, "neon")
kindeAcc := kinde.LookupAccount(plat, "kinde")
cluster := k8s.LookupCluster(plat, "k8s") // or k8s.LookupCluster(plat, "k8s-prod")
```

- **Default stack reference:** `<org>/platform/platform` (using `ctx.Organization()`, or `organization` on self-hosted GCS/filestate backends).
- **Custom stack reference:** Pass an explicit stack coordinate as the optional second argument:
  ```go
  plat, err := openbase.LookupPlatform(ctx, "acme/custom-platform/platform")
  ```
- **Multiple accounts of the same provider:** Pass the explicit alias registered in `infra/platform` (for example `gcp.LookupAccount(plat, "gcp-prod")` vs. `gcp.LookupAccount(plat, "gcp-nonprod")`). Leaving the alias empty when multiple accounts of the same kind exist fails with `core.ErrAmbiguousResource`.

## 3. Look up shared project resources (`LookupShared` + `LookupProject`)

In `infra/env/main.go`, call `openbase.LookupShared(ctx)` and resolve each provider's shared project by alias:

```go
shared, err := openbase.LookupShared(ctx)
if err != nil {
	return err
}

gcpProj := gcp.LookupProject(shared, "gcp")
webProj := vercel.LookupProject(shared, "web")
dbProj := neon.LookupProject(shared, "db")
authProj := kinde.LookupProject(shared, "auth")
```

- **Default stack reference:** `<org>/<project>-shared/shared` (resolved from `Pulumi.yaml` project name).
- **Custom stack reference:** Pass an explicit override when needed:
  ```go
  shared, err := openbase.LookupShared(ctx, "acme/storefront-shared/shared")
  ```

## 4. Look up another project's environment stack (`LookupEnv`)

When separate repositories share one Pulumi state backend (for example `premise-io` and `difflab-io`), use `openbase.LookupEnv(ctx, project, opts...)` to connect across project boundaries without hardcoding stack reference strings:

```go
// Default tier mapping: prod->prod, stage->stage, dev->dev, preview-*->dev
premiseEnv, err := openbase.LookupEnv(ctx, "premise-io")
if err != nil {
	return err
}

// Coordinated cross-repo PR override (e.g. from Pulumi config "premiseEnv"):
premiseEnvOverride, err := openbase.LookupEnv(ctx, "premise-io",
	openbase.WithEnv(cfg.Get("premiseEnv")),
)

// Explicit full stack coordinate override:
billingEnv, err := openbase.LookupEnv(ctx, "billing-api",
	openbase.WithStackRef("cloudvoyant/billing-api/stage"),
)
```

| Current stack | Default `LookupEnv` target stack | Override option |
| --- | --- | --- |
| `prod` | `<org>/<project>/prod` | `openbase.WithEnv(...)` or `openbase.WithStackRef(...)` |
| `stage` | `<org>/<project>/stage` | `openbase.WithEnv(...)` or `openbase.WithStackRef(...)` |
| `dev` | `<org>/<project>/dev` | `openbase.WithEnv(...)` or `openbase.WithStackRef(...)` |
| `preview-<slug>` | `<org>/<project>/dev` | `openbase.WithEnv("preview-pr-99")` for coordinated PR previews |

`LookupEnv` rejects invalid project identifiers (`core.ErrInvalidIdentifier`) and rejects `WithEnv("shared")` (`core.ErrInvalidEnvironment`; use `LookupShared` for shared stacks).

## 5. Look up cross-stack resources and Kubernetes services for `Links` (`<pkg>.Lookup<Resource>`)

To link a Kubernetes service from another project's environment stack resolved via `openbase.LookupEnv`, use `k8s.LookupService`:

```go
premiseEnv, err := openbase.LookupEnv(ctx, "premise-io", openbase.WithEnv(cfg.Get("premiseEnv")))
premiseAPI := k8s.LookupService(premiseEnv, "premise-api")

web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster: k8s.LookupCluster(plat, "k8s"),
	Image:   webImage,
	Links:   []core.Resource{premiseAPI}, // cluster-local DNS on same clusterId; HTTPS Gateway URL across clusters
})
```

`k8s.LookupService` inspects each service's `clusterId` in `openbaseManifest`: same-cluster links resolve to cluster-local DNS (`$0` egress), cross-cluster links automatically switch to the target service's HTTPS Gateway URL, and cross-cluster links to `k8s.VisibilityPrivate` services fail fast with `k8s.ErrCrossClusterPrivateLink` during `pulumi preview`.

To link other resources exported by `infra/shared` or by another project's environment stack, use the provider's typed lookup helper:

```go
sharedAssets := gcp.LookupBucket(shared, "assets")
premiseAPI := gcp.LookupCloudRunService(premiseEnv, "premise-api")

api, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
	Project: gcp.LookupProject(shared, "gcp"),
	Image:   imageRef,
	Links:   []core.Resource{sharedAssets, premiseAPI},
})
```

Typed lookups (`gcp.LookupBucket`, `gcp.LookupCloudRunService`, `vercel.LookupWebApp`, `vercel.LookupBlobStore`, `neon.LookupDatabase`, `kinde.LookupOidcApp`, `synthetic.LookupService`) return `core.Resource` refs backed by the upstream `openbaseManifest`, so `core.ResolveLinks` automatically wires both least-privilege IAM permissions (`GrantAccess`) and default runtime environment variables (`STORAGE_BUCKET`, `PREMISE_API_URL`). For untyped custom resources, `scope.Resource(name)` remains available. See [Resource Links and Identity Federation](../architecture/links.md) for the `Links`, `LinkBindings`, and `IdentityBroker` architecture.
