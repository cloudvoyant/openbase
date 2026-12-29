---
title: Key Concepts
order: 3
---

# Key Concepts

OpenBase standardizes a small set of building blocks so every repository shares the same mental model, environment rules, and safety guarantees. This page explains the core terms you will use when writing OpenBase programs and **why** each exists.

## Providers

A **provider** is a Go package under `libs/components/<provider>` (`gcp`, `vercel`, `neon`, `kinde`) that wraps an underlying cloud or SaaS Pulumi provider behind OpenBase's standard constructors and contracts.

- **What it exposes:** Every provider implements the same three-tier shape: `NewAccount` / `LookupAccount` (org level), `NewProject` / `LookupProject` (repo level), and concrete per-environment resources (`CloudRunService`, `Bucket`, `WebApp`, `BlobStore`, `Database`, `OidcApp`).
- **Why we use it:** Real applications rarely live inside a single vendor—a team might run Next.js on Vercel, backend APIs and object storage on GCP, Postgres on Neon, and auth on Kinde. Wrapping each provider behind unified interfaces gives teams consistent naming, tagging, linking, and branching semantics across all of them.

## Resources: Stateless vs. Stateful

Every OpenBase component implements one of three interfaces in `libs/components/core`:

| Interface | Role | Examples |
| --- | --- | --- |
| `AccountResource` | Organization-wide cloud/SaaS foundation | `gcp.Account`, `vercel.Account`, `neon.Account`, `kinde.Account` |
| `StatelessResource` | Compute, routing, and identity bindings that can be replaced safely | `gcp.CloudRunService`, `gcp.CloudLoadBalancer`, `vercel.WebApp`, `kinde.OidcApp` |
| `StatefulResource` | Persistent data stores that hold user or application state | `neon.Database`, `gcp.Bucket`, `vercel.BlobStore` |

- **Why we separate stateless and stateful:** Stateless compute can be rebuilt or redeployed freely, while stateful data carries real risk of data loss or schema drift. Forcing every stateful resource to implement `StatefulResource` guarantees two things at the type level:
  1. **Well-defined lifecycles:** `prod` and `stage` data stores are protected from accidental deletion (`Protect: true` / non-force-destroy), while ephemeral `preview-<slug>` stores tear down cleanly when a branch closes.
  2. **Explicit branching:** Stateful resources declare a `BranchSource()` so environments get isolated, seeded data without mutating upstream databases or buckets.
- **Extensibility:** Platform teams can wrap any raw Pulumi resource into the same contracts using `core.NewCustomAccount`, `core.NewCustomStateless`, and `core.NewCustomStateful`.

## Environments and Branching

OpenBase enforces a fixed set of **environments** across all stacks:

| Environment | Tier | Purpose | Stateful branching rule |
| --- | --- | --- | --- |
| `platform` | `infra/platform` | Organization accounts and shared foundations | N/A (account level) |
| `shared` | `infra/shared` | Cross-environment repository assets (registries, clusters, OIDC pairs) | N/A (shared parent) |
| `prod` | `infra/env` | Live production stack | Primary stateful root (protected) |
| `stage` | `infra/env` | Pre-production validation stack | Branches from `prod` (protected) |
| `dev` | `infra/env` | Shared development stack | Independent development root |
| `preview-<slug>` | `infra/env` | Ephemeral per-branch / per-PR stack | Branches from `dev` (disposable) |

- **Why we use standard environments:** Constraining environment names lets OpenBase validate invalid names and invalid branch sources during `pulumi preview` before any cloud API is called.
- **Why every resource must be branching-friendly:** Preview environments only work when *every* resource in the stack—compute, database, object storage, and auth callbacks—can spin up in isolation for a branch and tear down cleanly afterward. If even one resource assumes a singleton global name, preview environments break.

## Tiers and Cross-Stack Lookups

Instead of putting an entire company's infrastructure into one monolithic Pulumi stack, OpenBase splits state into three tiers connected by typed **lookups**:

```mermaid
flowchart LR
    Platform["infra/platform<br/>(stack: platform)"] -->|"openbase.LookupPlatform<br/>+ pkg.LookupAccount"| Shared["infra/shared<br/>(stack: shared)"]
    Shared -->|"openbase.LookupShared<br/>+ pkg.LookupProject"| Env["infra/env<br/>(dev, stage, prod, preview-*)"]
```

- **How lookups work:** Each tier calls `core.RecordStackExports(ctx, ...)` to publish a structured `openbaseManifest` into Pulumi stack outputs. Downstream stacks read those outputs via `openbase.LookupPlatform(ctx)` or `openbase.LookupShared(ctx)` and resolve typed handles (`gcp.LookupAccount`, `neon.LookupProject`, etc.).
- **Why we split tiers:**
  - Organization credentials, Workload Identity pools, and wildcard load balancers change rarely and are shared across many repos (`platform`).
  - Container registries, Neon clusters, and Vercel projects live once per repository and outlive individual branches (`shared`).
  - Environment stacks stay fast to preview, deploy, and destroy because they only own per-environment resources (`env`).

## Links and Identity Federation

A **Link** (`Links: []core.Resource{...}`) declares that a compute service (such as `gcp.CloudRunService` or `vercel.WebApp`) depends on an upstream resource (such as `neon.Database`, `gcp.Bucket`, `kinde.OidcApp`, or a peer service).

- **How it works:** Calling `core.ResolveLinks` grants least-privilege cloud IAM bindings (`GrantAccess`) and wires default runtime `Env` and `Secrets` bindings (`LinkBindings`), with duplicate resource kinds disambiguated by `<UPPER_NAME>_` prefixes and explicit caller `Env`/`Secrets` always winning. When a consumer runs in a different cloud (for example, a Vercel app calling a private GCP Cloud Run service), an `IdentityBroker` (such as `gcp.WIFBroker`) translates the caller's OIDC subject into a short-lived federated GCP principal.
- **Why we use it:** Teams get least-privilege permissions, zero-static-key cross-cloud authentication, and zero boilerplate env/secret plumbing without sacrificing explicit overrides. See [Resource Links and Identity Federation](./architecture/links.md).

## Next steps

- [Getting Started](./getting-started.md) — Create your first OpenBase project with Pulumi.
- [User Guide](./user-guide/index.md) — See task-oriented guides across GCP, Vercel, Neon, Kinde, secrets, and testing.
- [Architecture Overview](./architecture/index.md) — Dive into the internal implementation contracts and provider modules.
- [Roadmap](./roadmap.md) — Explore upcoming multi-language, Kubernetes, and platform catalog milestones.
