---
title: Providers
order: 3
---

# Providers

OpenBase ships five provider packages under `libs/components/`. Every provider implements organization foundations (`NewAccount` / `NewCluster`), optional shared repository projects (`NewProject` / `LookupProject`), and per-environment resources across `dev`, `stage`, `prod`, and `preview-<slug>`.

- [GCP](./gcp/index.md) — Google Cloud accounts (WIF, APIs, KMS, wildcard HTTPS Load Balancers), Artifact Registry projects, Cloud Run v2 services, and GCS buckets with preview seeding.
- [Vercel](./vercel/index.md) — Team account settings, per-app Vercel Projects (`staging` CustomEnvironment, domains, bypass, shared Blob store), WebApp deployments, and BlobStore.
- [Neon](./neon/index.md) — Organization defaults, per-app PostgreSQL clusters, and copy-on-write branched databases.
- [Kinde](./kinde/index.md) — Business account connections (`NonProd` / `Prod`), paired OIDC applications, and per-environment tier routing.
- [Kubernetes](./k8s/index.md) — Vendor-neutral CNCF/Apache-2.0 cluster foundations (`k8s.Cluster`), unified Knative/Envoy Gateway services (`k8s.Service`), and isolated agent sandbox pools (`k8s.SandboxPool`).
