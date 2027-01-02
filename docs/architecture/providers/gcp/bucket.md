---
title: Bucket
order: 4
---

# GCP Bucket - software architecture

## Overview

`gcp.Bucket` (`core.StatefulResource`) provisions private, isolated Google Cloud Storage buckets across `dev`, `stage`, `prod`, and `preview-<slug>` stacks. For branched preview environments (`BranchFrom: "dev"`), `gcp.Bucket` eagerly seeds objects from the parent bucket once at creation time using a server-side GCS copy hook, so consumer applications in any language use standard Google Cloud Storage SDKs without any OpenBase runtime overlay library.

## Requirement

### Functional

- Provision private object storage buckets for persistent environments and ephemeral preview branches.
- Retain versioned backups and soft-deleted objects on `prod` and `stage` buckets.
- Seed branched preview environments from their parent bucket on creation while keeping preview writes and deletes completely isolated.

### Non-Functional

- Block public bucket ACLs and enforce uniform IAM access control on every bucket.
- Require zero client-side OpenBase SDKs or fallback bucket environment variables.
- Bound preview seeding by configurable object-count (`SeedMaxObjects`) and byte (`SeedMaxBytes`) caps, and never overwrite preview edits on subsequent `pulumi up` runs.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    subgraph Dev["dev stack"]
        DevApp["App (stock GCS SDK)"] -->|"R/W"| DevBkt[("Dev Bucket")]
    end
    subgraph Preview["preview-pr-42 stack (BranchFrom: dev)"]
        Hook["AfterCreate Hook\n(server-side GCS copy)"] -.->|"Copy once on create"| PrevBkt[("Preview Bucket (ForceDestroy: true)")]
        DevBkt -.->|"Read source"| Hook
        PrevApp["App (stock GCS SDK)"] -->|"R/W (objectAdmin)"| PrevBkt
    end
```

- `gcp.Bucket` creates one isolated `storage.Bucket` per environment (`dev`, `stage`, `prod`, or `preview-<slug>`).
- On `preview-<slug>` stacks, `NewBucket` defaults `BranchFrom` to `"dev"` (via `core.DefaultBranchFrom`), resolves the source bucket name from `SeedSource`, `BranchStackRef`, or `core.BucketName`, and attaches a Pulumi `AfterCreate` Resource Hook that copies objects server-side via `storage.Object.CopierFrom` once when the preview bucket is created.
- `LinkDescriptor.GrantAccess` binds `roles/storage.objectAdmin` exclusively on the environment's own bucket.

### Interfaces and Contracts

```go
uploads, err := gcp.NewBucket(ctx, "uploads", &gcp.BucketArgs{
	Project:         gcp.LookupProject(shared, "gcp"),
	BucketNamespace: "cloudvoyant-openbase",
	Branch: &core.BranchConfig{
		Seed: &core.SeedLimits{
			MaxObjects: 500,       // optional cap (default 500)
			MaxBytes:   100 << 20, // optional cap (default 100 MiB)
		},
	},
})
```

| Environment Tier | `Protect` | `ForceDestroy` | `Versioning` | `SoftDeletePolicy` |
| :--- | :--- | :--- | :--- | :--- |
| `prod` / `stage` | `true` | `false` | `true` | `604800s` (7 days) |
| `dev` / `preview-<slug>` | `false` | `true` | `false` | `0s` |

## Implementation

### Infra-level eager seeding

`libs/components/gcp/bucket.go` contains the unexported, Pulumi-free GCS server-side copy helpers invoked by the bucket's `AfterCreate` hook. Seeding fails fast before copying if the source bucket exceeds `Branch.Seed.MaxObjects` or `Branch.Seed.MaxBytes`, and can be opted out via `Branch: &core.BranchConfig{Disabled: true}`. Subsequent `pulumi up` runs skip `AfterCreate`, preserving preview mutations.

### Global bucket naming

GCS bucket names share one global namespace. `BucketNamespace` prepends the organization or GCP project slug (`<namespace>-<project>-<env>-<name>`) bounded to `63` characters via `core.BucketName`.

## References

- [GCP Account and Project](./index.md)
- [Cloud Run Service](./cloud-run-service.md)
- [Core Resources and Account Contracts](../../resources.md)
