---
title: Services, Gateway Auth, and Proxying
order: 4
---

# Services, Gateway Auth, and Proxying: software architecture

## Overview

The service and Kubernetes modules in `libs/openbase` (`services.go`, `k8s.go`) translate `openbaseManifest` service and cluster entries into authenticated HTTP probes, local bypass-injecting reverse proxies, platform cluster health reports, kubeconfig exports, and `kubectl port-forward` tunnels. They operate strictly in read, probe, and proxy modes and never mutate cluster workloads or bootstrap local clusters.

## Requirement

### Functional

- List all deployed Kubernetes services in a stack with their visibility tier (`public`, `authenticated`, `internal`, `private`), namespace, Gateway auth status, and URL.
- Resolve Gateway authentication credentials automatically for protected services using an explicit bearer token, environment override, stack output secret, or platform cluster manifest secret.
- Support unauthenticated requests that disable redirects so callers can verify Gateway edge blocking (`401`/`302`) directly.
- Reject direct HTTP probes against cluster-local `private` services with an actionable error directing callers to use local proxying.
- Proxy `private` services through `kubectl port-forward` using a resolved platform kubeconfig and proxy `internal` or protected `preview-*` services through a local reverse proxy that injects Gateway auth headers.
- Inspect platform cluster node readiness, Envoy Gateway status, and installed controllers (`envoy-gateway`, `knative-serving`, `agent-sandbox`) read-only.

### Non-Functional

- Never leak platform kubeconfigs to persistent workspace paths; write temporary kubeconfig files with owner-only (`0600`) permissions and remove them automatically on completion.
- Reuse the injected SDK `*http.Client` and `*slog.Logger` across probes and reverse proxies so timeouts, custom TLS/dialers, and structured traces behave consistently.
- Fail fast on multi-cluster platforms when neither a cluster alias nor `clusterId` disambiguates the target cluster.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Backend["openbase.Backend"] --> Services["services.go"]
    Backend --> K8s["k8s.go"]
    Services -->|"ResolveServiceAuth"| Platform["Platform Stack openbaseManifest"]
    Services -->|"BuildHTTPClient"| HTTP["Injected *http.Client / ReverseProxy"]
    K8s -->|"SelectClusterFromManifest"| Platform
    K8s -->|"kubectl get / port-forward"| OSX["libs/goutils/osx (Run / RunStreaming / WriteTempFile)"]
```

- `services.go` extracts `ServiceEntry` records from `openbaseManifest`, computes Gateway auth status labels (`none`, `preview-protected`, `gateway-auth`, `internal-protected`, `cluster-only`), resolves bypass or JWT headers (`ResolveServiceAuth`), executes HTTP probes (`DoServiceRequest`), and constructs bypass-injecting reverse proxies (`NewServiceReverseProxy`).
- `k8s.go` resolves `ClusterManifest` entries from the platform stack (`SelectClusterFromManifest`, `ResolvePlatformCluster`), exports kubeconfigs (`FetchPlatformKubeconfig`), inspects nodes and Gateways (`InspectClusterStatus`), manages temporary kubeconfig files (`ResolveKubeconfigFile`), and forwards private services (`PortForwardPrivateService`).

### Interfaces and Contracts

#### Service discovery and authenticated probing (`services.go`)

```go
env, err := openbase.PreviewEnv("pr-42")
svc, outputs, err := backend.Project("difflab-io").Env(env).Service(ctx, "ops")

// Authenticated probe (auto-resolves bypass secret or JWT).
resp, err := backend.DoServiceRequest(ctx, outputs, svc, openbase.ServiceRequestOptions{
	Method: http.MethodGet,
	Path:   "/healthz",
})

// Unauthenticated probe (disables redirects to surface 401 / 302 Gateway blocks).
unauthResp, err := backend.DoServiceRequest(ctx, outputs, svc, openbase.ServiceRequestOptions{
	Method: http.MethodGet,
	Path:   "/healthz",
	Unauth: true,
})
```

#### Local bypass-injecting reverse proxy (`services.go`)

```go
proxy, upstream, auth, err := backend.NewServiceReverseProxy(ctx, outputs, svc, "", "")
server := &http.Server{Addr: "127.0.0.1:8080", Handler: proxy}
```

#### Platform cluster inspection and private port-forwarding (`k8s.go`)

```go
cluster, err := backend.Platform().Cluster(ctx, "", "")
kubeconfig, target, err := backend.Platform().Kubeconfig(ctx, "")
status, err := backend.Platform().ClusterStatus(ctx, "")

// Streams kubectl port-forward using explicit kubeconfig, KUBECONFIG, or platform manifest.
_, err = backend.PortForwardPrivateService(ctx, svc, "", "127.0.0.1", 8080, 80, os.Stdout, os.Stderr)
```

## Implementation

### Auth resolution precedence

`(*Backend).ResolveServiceAuth` resolves credentials in deterministic order: explicit JWT argument or `OPENBASE_JWT_TOKEN`, explicit `OPENBASE_PROTECTION_BYPASS`, stack-level `protectionBypassSecret` output, and finally the platform `k8s-cluster` manifest's `protectionBypassHeader` / `protectionBypassSecret`.

### Ephemeral kubeconfig lifecycle

`(*Backend).ResolveKubeconfigFile` prefers an explicit kubeconfig path, then `KUBECONFIG`, and otherwise writes the platform manifest kubeconfig through `osx.WriteTempFile("openbase-kubeconfig-*.yaml", content, 0o600)` and returns a cleanup function deferred by the caller.

## References

- [OpenBase SDK Architecture](./index.md)
- [Backends, Multi-Tenancy, and Manifests](./backend.md)
- [Projects](./projects.md)
- [Environments](./env.md)
- [`based` CLI Architecture](../based/index.md)
- [Using the `based` CLI](../../user-guide/cli.md)
