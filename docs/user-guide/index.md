---
title: User Guide
order: 4
---

# User Guide

Task-oriented guides for configuring providers, setting up OpenBase across teams, wiring cross-stack component lookups, linking resources, extending the library with custom resources, managing secrets, and testing components offline and live.

- [Creating New Projects](./creating-projects.md) — Wire a full multi-cloud project across `infra/platform`, `infra/shared`, and `infra/env` (GCP, Vercel, Neon, Kinde, and cross-cloud WIF).
- [Configuring Providers](./configuring-providers.md) — Expected environment variables, Pulumi config keys, and auth setup for GCP, Vercel, Neon, and Kinde.
- [Setting Up an Org Shared Backend](./org-shared-backend.md) — Configure a shared Pulumi state backend, stack naming, and team access control.
- [Component Lookups](./component-lookups.md) — Use `LookupPlatform`, `LookupShared`, `LookupEnv`, `<pkg>.LookupAccount`, `<pkg>.LookupProject`, and `scope.Resource(...)`.
- [Defining Stateless Resources](./stateless-resources.md) — Use built-in `core.ServiceResource` components, 4-tier `core.Visibility`, and `core.NewCustomStateless`.
- [Defining Stateful Resources](./stateful-resources.md) — Configure unified `core.BranchConfig`, deletion protection, seeding bounds, and `core.NewCustomStateful`.
- [Managing Secrets](./secrets.md) — Wire explicit `Secrets` maps, GCP Secret Manager mounts, Vercel encrypted env vars, and zero-static-key OIDC/WIF federation.
- [Testing OpenBase Components](./testing-components.md) — Write fast offline `pulumi.WithMocks` and `synthetic` tests alongside live sandbox E2E suites.
- [Using Virtual Machines](./virtual-machines.md) — Provision stateless `gcp.NewVMTemplate` runners and stateful `gcp.NewVM` instances with declarative `mise` bootstrap and idle auto-shutdown.
- [Deploying on Kubernetes](./kubernetes.md) — Run `k8s.Cluster`, `k8s.Service` (Knative Serving + Envoy Gateway auth + cross-project `Links`), `k8s.SandboxPool`, and multi-cluster setups on any CNCF cluster.
- [Using the `based` CLI](./cli.md) — Discover projects, query `openbaseManifest`, probe and proxy `public`/`authenticated`/`internal`/`private` services, and inspect platform Kubernetes clusters.
