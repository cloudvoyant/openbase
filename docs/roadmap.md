---
title: Roadmap
order: 7
---

# Roadmap

OpenBase starts as a Go Pulumi component library with strict stateless/stateful resource contracts and branching-friendly environments. From that foundation, we are expanding along four major horizons toward a complete, code-first platform engineering toolkit.

```mermaid
flowchart LR
    Now["Today<br/>Go Pulumi library<br/>GCP · Vercel · Neon · Kinde · Kubernetes"] --> Near["Near Term<br/>gcp.NewGKECluster · based CLI<br/>Multi-language SDKs"]
    Near --> Mid["Next<br/>based pg & based storage (K8s)<br/>k8s.NewStaticSite · CDNs"]
    Mid --> Later["After That<br/>Agent skills<br/>Cross-cloud inventory"]
    Later --> Vision["Platform Vision<br/>Custom UI plugins<br/>Full IaC product catalog"]
```

## Shipped in Wave 2

- **Vendor-neutral stateless Kubernetes primitives (`libs/components/k8s`)** — `k8s.NewCluster` / `k8s.LookupCluster`, `k8s.NewService` / `k8s.LookupService`, and `k8s.NewSandboxPool` with Envoy Gateway 4-tier visibility (`public`, `authenticated`, `internal`, `private`), automatic `preview-*` protection, Knative Serving scale-to-zero previews, cross-project `AllowedProjects` `NetworkPolicy`, cluster-aware `Links`, and `kubernetes-sigs/agent-sandbox` isolation.

## Near term

- **Managed GKE cluster primitive (`gcp.NewGKECluster`)** — Dedicated custom VPC, zonal GKE Standard cluster, GKE Cost Allocation, keyless Cloud DNS ACME zone, and scale-to-zero Spot gVisor sandbox node pool.
- **`based` CLI discovery & developer workflows** — `based projects ls`, `based lookup`, `based service ls|curl|proxy`, `based k8s up|down`, and `based sweep` reading `openbaseManifest` directly from the shared Pulumi backend.
- **Multi-language provider support** — Package OpenBase as a Pulumi Component Provider so TypeScript, Python, .NET, and Go teams consume the exact same branching-friendly components from a single Go implementation.

## Next

- **Stateful Kubernetes databases and storage (`based pg`, `based storage`)** — Commercially permissive in-cluster Postgres and object storage primitives implementing `StatefulResource` and `BranchConfig`.
- **Static sites and background workers (`k8s.NewStaticSite`, `k8s.NewWorker`, `k8s.NewCronJob`)** — Bucket-backed static hosting over a shared origin pod plus non-HTTP workers and scheduled jobs.
- **CDNs and edge routing** — Unified CDN and caching abstractions across cloud and edge providers.

## After that

- **Agent skills** — First-class coding-agent skills for scaffolding OpenBase projects, wiring cross-stack lookups, auditing resource contracts, and validating preview stacks.
- **Vercel-style internal service URL previews** — Automatic, per-branch preview URLs for internal backend services gated by team member authentication, bringing Vercel's preview DX to internal APIs and microservices.

## Long-term platform vision

- **Custom internal resource UI plugins** — Let platform teams attach custom UI plugins to built-in and custom OpenBase resources, turning OpenBase into a full-service internal product catalog with purpose-built platform UIs for every IaC-managed resource.
