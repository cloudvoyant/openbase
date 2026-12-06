---
title: User Guide
order: 4
---

# User Guide

Task-oriented guides for setting up OpenBase across teams, wiring multi-cloud infrastructure, extending the library with custom resources, managing secrets, and testing components offline and live.

- [Creating New Projects](./creating-projects.md) — Wire a full multi-cloud project across `infra/platform`, `infra/shared`, and `infra/env` (GCP, Vercel, Neon, Kinde, and cross-cloud WIF).
- [Setting Up an Org Shared Backend](./org-shared-backend.md) — Configure a shared Pulumi state backend, stack naming, and cross-repository `LookupPlatform` / `LookupShared` references.
- [Defining Stateless Resources](./stateless-resources.md) — Use built-in stateless components and wrap custom compute/routing resources with `core.NewCustomStateless`.
- [Defining Stateful Resources](./stateful-resources.md) — Configure `BranchFrom`, deletion protection, seeding, and custom data stores with `core.NewCustomStateful`.
- [Managing Secrets](./secrets.md) — Wire explicit `Secrets` maps, GCP Secret Manager mounts, Vercel encrypted env vars, and zero-static-key OIDC/WIF federation.
- [Testing OpenBase Components](./testing-components.md) — Write fast offline `pulumi.WithMocks` and `synthetic` tests alongside live sandbox E2E suites.
