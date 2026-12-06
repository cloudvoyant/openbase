---
title: OpenBase
order: 1
---

# OpenBase

OpenBase (`github.com/cloudvoyant/openbase/libs/components`) is a Go Pulumi component library for provisioning stateless and stateful cloud infrastructure across Google Cloud Platform, Vercel, Neon, and Kinde. Every component uses the standard Pulumi Go constructor signature `New<Resource>(ctx, name, &<Resource>Args{...}, opts...)` across Premise's three root programs (`infra/platform`, `infra/shared`, and `infra/env`).

Start with the [User Guide](/user-guide), then explore the [Architecture Overview](/architecture), [Cross-Stack Lookups and Manifests](/architecture/scopes), and [Core Resources and Account Contracts](/architecture/resources).

## Three-tier topology

```mermaid
flowchart TD
    OrgProg["Org Platform Program (infra/platform/main.go)"] --> OrgBlocks["gcp.NewAccount, vercel.NewAccount, neon.NewAccount, kinde.NewAccount"]
    ProjProg["App Shared Program (infra/shared/main.go)"] --> ProjBlocks["gcp.NewProject, vercel.NewProject, neon.NewProject, kinde.NewProject"]
    EnvProg["App Environment Program (infra/env/main.go)"] --> EnvBlocks["CloudRunService, WebApp, Bucket, BlobStore, Database, OidcApp, raw Pulumi"]
    OrgBlocks -->|"openbase.LookupPlatform + <pkg>.LookupAccount"| ProjBlocks
    ProjBlocks -->|"openbase.LookupShared + <pkg>.LookupProject"| EnvBlocks
    ProjBlocks --> Core["libs/components/core (AccountResource, StatelessResource, StatefulResource)"]
    EnvBlocks --> Core
    Core --> GCP["libs/components/gcp"]
    Core --> Vercel["libs/components/vercel"]
    Core --> Neon["libs/components/neon"]
    Core --> Kinde["libs/components/kinde"]
```

## Install

```sh
go get github.com/cloudvoyant/openbase/libs/components@latest
```

## Providers

- [GCP](/architecture/providers/gcp) — Accounts (WIF, APIs, KMS, wildcard HTTPS Load Balancers), Artifact Registry projects, Cloud Run v2 services, and GCS buckets with preview seeding.
- [Vercel](/architecture/providers/vercel) — Team account settings, per-app Vercel Projects (`staging` CustomEnvironment, domains, bypass, shared Blob store), WebApp deployments, and BlobStore.
- [Neon](/architecture/providers/neon) — Organization defaults, per-app PostgreSQL clusters, and copy-on-write branched databases.
- [Kinde](/architecture/providers/kinde) — Business account connections (`NonProd` / `Prod`), paired OIDC applications, and per-environment tier routing.
