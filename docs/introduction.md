---
title: Introduction
order: 1
---

# What is OpenBase?

OpenBase is a Go Pulumi component library for multi-provider Infrastructure as Code (IaC). Today it provides typed, composable infrastructure components across Google Cloud Platform, Vercel, Neon, and Kinde.

Instead of letting every repository invent its own ad-hoc Terraform or Pulumi wiring, OpenBase enforces a consistent set of contracts so every project gets standard environments, ephemeral preview branches, and safe stateful lifecycles out of the box.

## Core design goals

OpenBase focuses on five short-term guarantees across every component:

1. **Strict resource interfaces** — Every component implements one of three explicit contracts in `libs/components/core`: `AccountResource`, `StatelessResource`, or `StatefulResource`.
2. **Clear separation of stateless and stateful resources** — Compute and routing (`CloudRunService`, `WebApp`, `CloudLoadBalancer`, `OidcApp`) are modeled differently from data stores (`Database`, `Bucket`, `BlobStore`) because they carry different operational risks.
3. **Branching-friendly by default** — Every resource must support OpenBase's standard environment model (`dev`, `stage`, `prod`, and ephemeral `preview-<slug>` stacks). Any OpenBase project is inherently branchable for pull-request preview environments.
4. **Well-defined stateful lifecycles** — Every stateful resource must support branching *and* enforce strict lifecycle rules: deletion protection on `prod` and `stage`, deterministic parent branching (`prod → stage`, `dev → preview-<slug>`), and clean teardown when a preview branch closes.
5. **Unified multi-provider interfaces** — Common concepts like services, object storage, databases, and identity share consistent naming, tagging, linking, and cross-stack lookup conventions across GCP, Vercel, Neon, and Kinde.

## Stateless vs. stateful resources

| Dimension | Stateless (`StatelessResource`) | Stateful (`StatefulResource`) |
| --- | --- | --- |
| Examples | `gcp.CloudRunService`, `vercel.WebApp`, `gcp.CloudLoadBalancer`, `kinde.OidcApp` | `neon.Database`, `gcp.Bucket`, `vercel.BlobStore` |
| Environments | `dev`, `stage`, `prod`, `preview-<slug>` | `dev`, `stage`, `prod`, `preview-<slug>` |
| Branching | Isolated per-environment deployment and URL | Branched or seeded from parent (`prod → stage`, `dev → preview-<slug>`) |
| Protection | Safe to recreate or replace | Protected from accidental deletion on `prod` and `stage`; torn down cleanly on `preview-<slug>` |

## How projects are structured

OpenBase organizes infrastructure into three layers so organization foundations, repository-wide assets, and per-environment stacks stay cleanly separated:

```mermaid
flowchart TD
    Platform["1. Platform (infra/platform)<br/>Once per org: cloud & SaaS accounts"] --> Shared["2. Shared (infra/shared)<br/>Once per repo: registries, clusters, projects"]
    Shared --> Dev["dev"]
    Shared --> Stage["stage (branches from prod)"]
    Shared --> Prod["prod"]
    Shared --> Preview["preview-<slug> (branches from dev)"]
```

- **Platform (`infra/platform`)** provisions cloud and SaaS accounts once per organization and exports typed account handles.
- **Shared (`infra/shared`)** provisions cross-environment project assets once per repository (container registries, database clusters, OIDC app pairs) using `openbase.LookupPlatform`.
- **Environment (`infra/env`)** deploys isolated `dev`, `stage`, `prod`, and `preview-<slug>` stacks using `openbase.LookupShared`.

## Long-term vision

Beyond its current set of Go Pulumi components, OpenBase is being built toward:

- **Broader provider coverage** across a focused set of cloud and SaaS providers, keeping unified abstractions for services, storage, databases, and identity.
- **A flexible, code-first platform engineering toolkit** that lets platform teams define their own custom resource abstractions (`core.NewCustomAccount`, `core.NewCustomStateless`, `core.NewCustomStateful`) with the same branching and lifecycle guarantees.
- **Internal UIs and workflows** built on top of those standardized resource manifests, giving platform teams and internal service teams visibility and self-service control over their environments.

## Next steps

- [Getting Started](./getting-started.md) — Create an OpenBase project from scratch and deploy it with Pulumi.
- [Key Concepts](./key-concepts.md) — Learn the core terminology: providers, stateless vs. stateful resources, environments, lookups, and links.
- [User Guide](./user-guide/index.md) — Task-oriented guides for projects, shared backends, custom resources, secrets, and testing.
- [Architecture Overview](./architecture/index.md) — Explore the three-tier component design, lookup manifests, and resource contracts.
- [Roadmap](./roadmap.md) — See what is coming next: multi-language SDKs, cross-cloud inventory, Kubernetes, agent skills, and internal UI plugins.
