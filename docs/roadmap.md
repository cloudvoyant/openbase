---
title: Roadmap
order: 6
---

# Roadmap

OpenBase starts as a Go Pulumi component library with strict stateless/stateful resource contracts and branching-friendly environments. From that foundation, we are expanding along four major horizons toward a complete, code-first platform engineering toolkit.

```mermaid
flowchart LR
    Now["Today<br/>Go Pulumi library<br/>GCP · Vercel · Neon · Kinde"] --> Near["Near Term<br/>Multi-language SDKs<br/>Cross-cloud inventory"]
    Near --> Mid["Next<br/>Kubernetes & Helm<br/>PG & Turso-style sync · CDNs"]
    Mid --> Later["After That<br/>Agent skills<br/>Auth'd internal preview URLs"]
    Later --> Vision["Platform Vision<br/>Custom UI plugins<br/>Full IaC product catalog"]
```

## Near term

- **Multi-language provider support** — Package OpenBase as a Pulumi Component Provider so TypeScript, Python, .NET, and Go teams consume the exact same branching-friendly components from a single Go implementation.
- **Cross-cloud resource inventory** — Query and inventory every account, project, stateless service, and stateful data store across multi-cloud repositories using the standardized `openbaseManifest` stack exports.

## Next

- **Kubernetes and Helm charts support** — First-class Kubernetes workloads and Helm chart wrappers that enforce the same `StatelessResource` / `StatefulResource` interfaces, canonical tagging, and preview environment branching.
- **PostgreSQL and Turso-style sync on Kubernetes** — Branchable Postgres and embedded-replica / Turso-style sync primitives running directly on Kubernetes clusters.
- **CDNs and edge routing** — Unified CDN and caching abstractions across cloud and edge providers.

## After that

- **Agent skills** — First-class coding-agent skills for scaffolding OpenBase projects, wiring cross-stack lookups, auditing resource contracts, and validating preview stacks.
- **Vercel-style internal service URL previews** — Automatic, per-branch preview URLs for internal backend services gated by team member authentication, bringing Vercel's preview DX to internal APIs and microservices.

## Long-term platform vision

- **Custom internal resource UI plugins** — Let platform teams attach custom UI plugins to built-in and custom OpenBase resources, turning OpenBase into a full-service internal product catalog with purpose-built platform UIs for every IaC-managed resource.
