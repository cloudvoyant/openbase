---
title: Kubernetes
order: 5
---

# Kubernetes provider - software architecture

## Overview

`libs/components/k8s` provides three vendor-neutral, commercially permissive (`Apache-2.0`) stateless primitives over `github.com/pulumi/pulumi-kubernetes/sdk/v4`:

- [k8s.Cluster](./cluster.md) (`core.AccountResource`) — Platform cluster foundation in `infra/platform` owning the Kubernetes provider, `PublicGateway` and optional `InternalGateway`, wildcard TLS `Certificate`, cluster-default `InternalAuth`, org-wide `LimitRange` defaults, and optional controller add-on bootstrap.
- [k8s.Service](./service.md) (`core.ServiceResource`) — Unified application compute primitive in `infra/env` supporting HTTP/1.1, WebSockets, SSE, and gRPC/ConnectRPC (`h2c`), 4-tier `Visibility` (`public`, `authenticated`, `internal`, `private`), Envoy Gateway `SecurityPolicy`, Knative Serving defaults (`minScale: 1` persistent, `minScale: 0` preview) with plain `Deployment` fallback, `AllowedProjects` cross-namespace `NetworkPolicy`, and cluster-aware `Links`.
- [k8s.SandboxPool](./sandbox-pool.md) (`core.StatelessResource`) — Isolated agent execution namespace in `infra/env` bundling `kubernetes-sigs/agent-sandbox` `SandboxTemplate`, `ResourceQuota`, least-privilege RBAC, and egress-restricted `NetworkPolicy`.

## Architecture

```mermaid
flowchart LR
  subgraph Platform["infra/platform"]
    Cluster["k8s.NewCluster\nProvider + Gateways + InternalAuth\nLimitRange Defaults"]
  end

  subgraph Env["infra/env (dev, stage, prod, preview-*)"]
    NS["Memoized Stack-Root Namespace\n<project>-<env> + LimitRange + Baseline RBAC"]
    Svc["k8s.NewService\nKnative ksvc / Deployment + HTTPRoute\nSecurityPolicy + NetworkPolicy"]
    Pool["k8s.NewSandboxPool\nIsolated Namespace + SandboxTemplate\nResourceQuota + Egress NetworkPolicy"]
  end

  Cluster -->|"k8s.LookupCluster(plat, alias)"| NS
  NS --> Svc
  Cluster -->|"k8s.LookupCluster(plat, alias)"| Pool
```

## Key design boundaries

- **Zero `NewEnvironment` boilerplate:** App stacks pass `Cluster` directly into `k8s.NewService` and `k8s.NewSandboxPool`, inferring the tier from `ctx.Stack()` identically to `gcp`, `vercel`, `neon`, and `kinde`.
- **Stateless-only scope:** Stateful K8s Postgres (`based pg`) and K8s object storage (`based storage`) remain deferred; services link `neon.Database`, `gcp.Bucket`, or external BYO credentials through `Links`.
- **Zero third-party VPN/mesh SaaS coupling:** All ingress, TLS, and Gateway auth use standard CNCF Gateway API, Envoy Gateway, `cert-manager`, Knative Serving, and Kubernetes `NetworkPolicy`.

## References

- [Cluster](./cluster.md)
- [Service](./service.md)
- [Sandbox Pool](./sandbox-pool.md)
- [Kubernetes User Guide](../../../user-guide/kubernetes.md)
- [Kubernetes API Reference](../../../api/k8s.md)
