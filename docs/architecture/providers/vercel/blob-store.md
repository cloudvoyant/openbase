---
title: BlobStore
order: 3
---

# Vercel BlobStore - software architecture

## Overview

`vercel.BlobStore` (`core.StatefulResource`) provisions a dedicated, isolated Vercel Blob store for each environment (`dev`, `stage`, `prod`, and `preview-<slug>`). It resolves each store's `BLOB_READ_WRITE_TOKEN`, wires it to the matching Vercel target, and eagerly seeds `preview-<slug>` stores from `BranchFrom` (`dev`) once on creation — so applications in any language use stock `@vercel/blob` with zero OpenBase runtime SDKs or key-prefix conventions.

## Requirement

### Functional

- Provision a dedicated Vercel Blob store and project connection per environment (`dev`, `stage`, `prod`, `preview-<slug>`).
- Resolve and deliver `BLOB_READ_WRITE_TOKEN` and `BLOB_BASE_URL` automatically to built-in, custom (`dev`/`stage`), and preview deployments.
- Eagerly seed `preview-<slug>` stores from their `BranchFrom` parent store once on creation.

### Non-Functional

- Enforce storage isolation at the infrastructure boundary (separate `store_*` per environment) rather than app-side key prefixes.
- Keep `BLOB_READ_WRITE_TOKEN` encrypted as a Pulumi secret across stack outputs and Vercel environment variables.
- Bound seeding by configurable `Seed.MaxObjects` and `Seed.MaxBytes` limits and never overwrite preview edits on subsequent `pulumi up` runs.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    subgraph Dev["dev stack"]
        DevApp["App (stock @vercel/blob)"] -->|"BLOB_READ_WRITE_TOKEN"| DevStore[("Dedicated dev store_*")]
    end
    subgraph Preview["preview-pr-42 stack (BranchFrom: dev)"]
        Hook["AfterCreate Hook\n(Blob copy)"] -.->|"Copy once on create"| PrevStore[("Dedicated preview store_*")]
        DevStore -.->|"List & read"| Hook
        PrevApp["App (stock @vercel/blob)"] -->|"BLOB_READ_WRITE_TOKEN"| PrevStore
    end
```

- `vercel.BlobStore` creates a dedicated `vercel.BlobStore` resource (`store_<Slug>`) and a `vercel.BlobProjectConnection` using `EnvVarPrefix: "BLOB"` on `prod` and a unique `OB_<ENV>_<NAME>_BLOB` prefix on non-prod stacks so connections never collide on the same Vercel project.
- During `pulumi up`, `BlobStore` performs a read-only Vercel REST lookup (`fetchVercelBlobToken`) to export `BlobReadWriteToken` as a Pulumi secret, propagates `BLOB_BASE_URL` and `BLOB_READ_WRITE_TOKEN` to `dev`/`stage` custom environments, and publishes them on `LinkDescriptor` so linked `vercel.WebApp` deployments receive them automatically.
- On `preview-<slug>` stacks (`BranchFrom: "dev"`), an `AfterCreate` Resource Hook copies blobs from the parent store into the preview store preserving pathnames and `Content-Type` (`x-add-random-suffix: 0`, `x-allow-overwrite: 1`).

### Interfaces and Contracts

```go
blobs, err := vercel.NewBlobStore(ctx, "uploads", &vercel.BlobStoreArgs{
	Project: vercel.LookupProject(shared, "web"),
})

web, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
	Project:   vercel.LookupProject(shared, "web"),
	SourceDir: "../../apps/web",
	Links:     []core.Resource{blobs}, // auto-wires BLOB_BASE_URL & BLOB_READ_WRITE_TOKEN
	CDN: &vercel.CDNConfig{
		EnableImageOptimization: true,
	},
})
```

| Output Field | Type | Description |
| :--- | :--- | :--- |
| `StoreID` | `pulumi.StringOutput` | Per-environment `store_<Slug>` identifier |
| `BlobBaseURL` | `pulumi.StringOutput` | `https://<slug>.public.blob.vercel-storage.com` |
| `BlobReadWriteToken` | `pulumi.StringOutput` (secret) | Store-scoped `vercel_blob_rw_*` token |

## Implementation

### Co-located unexported helpers

`libs/components/vercel/blob_store.go` holds the unexported, Pulumi-free Vercel REST helpers (`fetchVercelBlobToken`, `seedVercelBlobStore`) so they cannot be misused as a runtime SDK while remaining ready to wrap in native Custom Resources for a future `pulumi-go-provider`.

### Base URL derivation

`DeriveBlobBaseURL` lowercases the suffix after `store_` to produce `https://<slug>.public.blob.vercel-storage.com` deterministically during `pulumi up`.

## References

- [Vercel Account and Project](./index.md)
- [Vercel WebApp](./web-app.md)
- [Core Resources and Account Contracts](../../resources.md)
