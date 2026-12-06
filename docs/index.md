---
title: OpenBase
order: 0
---

# OpenBase

OpenBase is a Go Pulumi component library for multi-provider Infrastructure as Code across Google Cloud Platform, Vercel, Neon, and Kinde. It enforces strict stateless and stateful resource interfaces, branching-friendly preview environments, and well-defined stateful lifecycles—laying the foundation for a code-first platform engineering toolkit.

Start with the [Introduction](/introduction) to understand what OpenBase is and where it is heading, then walk through the [User Guide](/user-guide) and [Architecture Overview](/architecture).

## Install

```sh
go get github.com/cloudvoyant/openbase/libs/components@latest
```

## Explore the docs

- [Introduction](/introduction) — What OpenBase is, short-term guarantees, and long-term platform engineering vision.
- [Getting Started](/getting-started) — Create an OpenBase project and deploy it with Pulumi.
- [Key Concepts](/key-concepts) — Providers, stateless vs. stateful resources, environments, lookups, and links.
- [User Guide](/user-guide) — Step-by-step `infra/platform`, `infra/shared`, and `infra/env` Go examples.
- [Architecture Overview](/architecture) — Three-tier stack topology, cross-stack lookups, and core contracts.
- [Providers](/architecture/providers) — GCP, Vercel, Neon, and Kinde component references.
- [API Reference](/api) — Full Go constructor signatures, `*Args` prop tables, and outputs for every package.
- [Roadmap](/roadmap) — Multi-language SDKs, cross-cloud inventory, Kubernetes/Helm, agent skills, and internal resource UI plugins.
