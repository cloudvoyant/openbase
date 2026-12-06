---
title: Component Lookups
order: 4
---

# Component Lookups

OpenBase connects your `platform`, `shared`, and `env` Pulumi stacks through typed cross-stack lookups (`openbase.LookupPlatform`, `openbase.LookupShared`, `<pkg>.LookupAccount`, and `<pkg>.LookupProject`) backed by `openbaseManifest` exports.

## 1. Publish exports with `core.RecordStackExports`

Every `infra/platform`, `infra/shared`, and `infra/env` program finishes by calling `core.RecordStackExports`:

```go
return core.RecordStackExports(ctx, gcpAcc, vercelAcc, neonAcc, kindeAcc)
```

This writes both flat stack outputs and the structured `openbaseManifest` map keyed by each component's alias name (for example `"gcp"`, `"vercel"`, `"web"`, `"db"`).

## 2. Look up organization accounts (`LookupPlatform` + `LookupAccount`)

In `infra/shared/main.go` (or `infra/env/main.go` when creating account-scoped resources like `gcp.NewBucket` or `gcp.NewWIFBroker`), call `openbase.LookupPlatform(ctx)`:

```go
plat, err := openbase.LookupPlatform(ctx)
if err != nil {
	return err
}

gcpAcc := gcp.LookupAccount(plat, "gcp")
vercelAcc := vercel.LookupAccount(plat, "vercel")
neonAcc := neon.LookupAccount(plat, "neon")
kindeAcc := kinde.LookupAccount(plat, "kinde")
```

- **Default stack reference:** `<org>/platform/platform` (using `ctx.Organization()`, or `organization` on self-hosted GCS/filestate backends).
- **Custom stack reference:** Pass an explicit stack coordinate as the optional second argument:
  ```go
  plat, err := openbase.LookupPlatform(ctx, "acme/custom-platform/platform")
  ```
- **Multiple accounts of the same provider:** Pass the explicit alias you registered in `infra/platform` (for example `gcp.LookupAccount(plat, "gcp-prod")` vs. `gcp.LookupAccount(plat, "gcp-nonprod")`).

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

## 4. Look up arbitrary shared resources (`shared.Resource`)

If `infra/shared` provisions a shared resource such as a `gcp.Bucket` or `core.CustomStateful` that environment stacks need to link against, resolve it with `shared.Resource(...)`:

```go
sharedAssets := shared.Resource("assets", core.WithRemoteKind("gcp-bucket"))

api, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
	Project:     gcp.LookupProject(shared, "gcp"),
	Environment: env,
	Image:       imageRef,
	Links:       []core.Resource{sharedAssets},
})
```

`shared.Resource(...)` returns a `core.Resource` handle backed by the upstream `openbaseManifest`, so `core.ResolveLinks` grants least-privilege IAM permissions to the shared resource automatically.
