---
title: Setting Up an Org Shared Backend
order: 3
---

# Setting Up an Org Shared Backend

Cross-stack lookups (`openbase.LookupPlatform` and `openbase.LookupShared`) rely on Pulumi `StackReference`s reading `openbaseManifest` outputs from a shared Pulumi state backend. Every repository in your organization should log into the same backend so `infra/shared` and `infra/env` can resolve upstream stacks deterministically.

## 1. Choose a shared Pulumi state backend

Two common options:

- **Google Cloud Storage (self-hosted):** Create a versioned, uniform-access GCS bucket (for example, `gs://acme-pulumi-state`) and a GCP KMS CryptoKey for stack secrets encryption.
- **Pulumi Cloud (managed):** Use your organization's Pulumi Cloud account (`https://app.pulumi.com/<org>`).

Log in with the Pulumi CLI (or set `PULUMI_BACKEND_URL`):

```sh
# Self-hosted GCS backend
pulumi login gs://acme-pulumi-state

# Or Pulumi Cloud
pulumi login
```

## 2. Follow standard Pulumi project and stack names

`openbase.LookupPlatform(ctx)` and `openbase.LookupShared(ctx)` resolve upstream stacks automatically when your `Pulumi.yaml` project names follow OpenBase conventions:

| Tier | `Pulumi.yaml` `name` | Stack name | Default `StackReference` |
| --- | --- | --- | --- |
| `infra/platform` | `platform` | `platform` | `<org>/platform/platform` |
| `infra/shared` | `<project>-shared` | `shared` | `<org>/<project>-shared/shared` |
| `infra/env` | `<project>` | `dev`, `stage`, `prod`, `preview-<slug>` | Consumes both via `LookupPlatform` / `LookupShared` |

If your organization uses custom stack coordinates, pass them explicitly to `openbase.LookupPlatform(ctx, "org/proj/stack")` or `openbase.LookupShared(ctx, "org/proj/stack")`. See [Component Lookups](./component-lookups.md) for full details.

## 3. Publish manifests with `RecordStackExports`

Every `platform`, `shared`, and `env` program should end with `core.RecordStackExports(ctx, ...)`:

```go
return core.RecordStackExports(ctx, gcpAcc, vercelAcc, neonAcc, kindeAcc)
```

`RecordStackExports` writes both flat outputs and the structured `openbaseManifest` JSON object that `openbase.LookupPlatform` and `openbase.LookupShared` parse.

## 4. Access control and CI authentication

- Grant CI workflows read/write access to the state backend (e.g., GCS Object Admin on `gs://acme-pulumi-state` + Cloud KMS CryptoKey Encrypter/Decrypter via Workload Identity Federation).
- Keep `infra/platform` restricted to platform administrators; application repositories only need read access to the `platform` stack state and read/write access to their own `shared` and `env` stacks.
- See [Cross-Stack Lookups and Manifests](../architecture/scopes.md) for the exact `openbaseManifest` schema.
