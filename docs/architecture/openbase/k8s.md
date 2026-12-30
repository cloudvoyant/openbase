---
title: Kubernetes Clusters
order: 5
---

# Platform Kubernetes (`libs/openbase/k8s.go`): software architecture

## Overview

`libs/openbase/k8s.go` models optional Kubernetes clusters (`k8s-cluster`) registered in an organization's `infra/platform` stack as `*openbase.K8sCluster` handles. Organizations that do not deploy Kubernetes simply see zero clusters from `client.Platform().Clusters(ctx)` without Kubernetes-specific methods leaking onto `Platform`. When clusters are present, `*K8sCluster` exposes kubeconfig export, read-only cluster and Gateway API health inspection, and `kubectl port-forward` tunneling for private cluster-local services. It never bootstraps local clusters (`kind`) or mutates cluster workloads.

## Requirement

### Functional

- List all `k8s-cluster` entries configured in the platform stack, returning an empty slice without error when an organization does not use Kubernetes.
- Resolve a single target cluster by alias or `clusterId`, failing fast with `ErrResourceNotFound` when no cluster exists and `ErrAmbiguousResource` when multiple clusters exist without disambiguation.
- Export a cluster's kubeconfig YAML from `openbaseManifest` or fail with `ErrAttributeNotFound` when the kubeconfig attribute is missing.
- Inspect node readiness, Envoy Gateway `GatewayClass` acceptance, programmed `Gateway` resources, and OpenBase controller deployments (`envoy-gateway`, `knative-serving`, `agent-sandbox-controller`) read-only.
- Forward cluster-local `private` Kubernetes services to `localhost` over `kubectl port-forward`, preferring `<service>-direct` headless/direct services when present.

### Non-Functional

- Never write persistent kubeconfig files into the repository; ephemeral kubeconfig files must be created with owner-only (`0600`) permissions and deleted automatically on exit.
- Emit structured `osx.exec.*` debug/error events through the Client's injected `*slog.Logger` for every `kubectl` invocation.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Client["openbase.Client"] --> Platform["openbase.Platform"]
    Platform -->|"Accounts / Providers"| Providers["All platform accounts (gcp, vercel, neon, kinde, k8s...)"]
    Platform -->|"Clusters(ctx) / Cluster(ctx, alias)"| Cluster["*openbase.K8sCluster (optional)"]
    Cluster -->|"Kubeconfig()"| KC["Raw kubeconfig YAML"]
    Cluster -->|"Status(ctx)"| Status["*openbase.ClusterStatus (nodes, Gateways, controllers)"]
    Client -->|"PortForwardPrivateService"| PF["kubectl port-forward (private k8s-service)"]
    Status --> OSX["libs/goutils/osx (Run + WriteTempFile 0600 + slog)"]
    PF --> OSX
```

- `Platform.Clusters(ctx)` and `Platform.Cluster(ctx, alias...)` / `Platform.ClusterByID(ctx, id)` discover and resolve `*K8sCluster` handles from `openbaseManifest` entries with `kind == "k8s-cluster"`.
- `K8sCluster` exposes `Target()`, `Kubeconfig()`, and `Status(ctx)` so Kubernetes operations stay scoped to resolved cluster handles rather than assuming Kubernetes exists on every platform.
- `SelectClusterFromManifest`, `ParseNodesStatus`, and `ParseGatewaysStatus` provide pure, offline-testable manifest selection and `kubectl` JSON parsing.
- `Client.ResolveKubeconfigFile` and `Client.PortForwardPrivateService` handle ephemeral kubeconfig resolution and streaming `kubectl port-forward` for `private` services.

### Interfaces and Contracts

#### Discovering optional Kubernetes clusters on a platform

```go
// Check configured providers first (works even on non-k8s orgs).
providers, err := client.Platform().Providers(ctx) // e.g. ["gcp", "k8s", "neon", "vercel"]

// Empty slice (no error) when this org does not provision Kubernetes.
clusters, err := client.Platform().Clusters(ctx)
```

#### Exporting kubeconfig and inspecting cluster status

```go
// Fails with ErrResourceNotFound if no k8s-cluster exists, or ErrAmbiguousResource if >1 without alias.
cluster, err := client.Platform().Cluster(ctx, "")
kubeconfig, err := cluster.Kubeconfig()
status, err := cluster.Status(ctx)
```

#### Forwarding a private Kubernetes service

```go
svc, _, err := client.Project("difflab-io").Env(openbase.EnvDev).Service(ctx, "worker")
_, err = client.PortForwardPrivateService(ctx, svc, "", "127.0.0.1", 8080, 80, os.Stdout, os.Stderr)
```

## Implementation

### Ephemeral kubeconfig lifecycle

`(*Client).ResolveKubeconfigFile` checks an explicit kubeconfig path first, then `KUBECONFIG`, and otherwise writes the matching platform cluster's kubeconfig via `osx.WriteTempFile("openbase-kubeconfig-*.yaml", rawKC, 0o600)` and returns a cleanup callback deferred by the caller.

### Multi-cluster disambiguation

When a platform stack registers more than one `k8s-cluster` (for example `k8s-nonprod` and `k8s-prod`), `SelectClusterFromManifest` requires either an explicit cluster alias (`Cluster(ctx, "k8s-prod")`) or a matching `clusterId` (`ClusterByID(ctx, svc.ClusterID)`) and returns `ErrAmbiguousResource` otherwise.

## References

- [OpenBase SDK Architecture](./index.md)
- [Client, Configuration, and Manifests](./client.md)
- [Services and Gateway Auth](./services.md)
- [`based` CLI Architecture](../based/index.md)
- [Using the `based` CLI](../../user-guide/cli.md)
