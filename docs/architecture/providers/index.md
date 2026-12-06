---
title: Providers
order: 3
---

# Providers

OpenBase ships four provider packages under `libs/components/`. Every provider implements organization accounts (`NewAccount` / `LookupAccount`), shared repository projects (`NewProject` / `LookupProject`), and per-environment resources across `dev`, `stage`, `prod`, and `preview-<slug>`.

- [GCP](./gcp/index.md) — Google Cloud accounts (WIF, APIs, KMS, wildcard HTTPS Load Balancers), Artifact Registry projects, Cloud Run v2 services, and GCS buckets with preview seeding.
- [Vercel](./vercel/index.md) — Team account settings, per-app Vercel Projects (`staging` CustomEnvironment, domains, bypass, shared Blob store), WebApp deployments, and BlobStore.
- [Neon](./neon/index.md) — Organization defaults, per-app PostgreSQL clusters, and copy-on-write branched databases.
- [Kinde](./kinde/index.md) — Business account connections (`NonProd` / `Prod`), paired OIDC applications, and per-environment tier routing.
