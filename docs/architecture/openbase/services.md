---
title: Services and Gateway Auth
order: 4
---

# Services, Gateway Auth, and Proxying (`libs/openbase/services.go`): software architecture

## Overview

`libs/openbase/services.go` provides provider-agnostic service discovery, HTTP probing, and local bypass-injecting reverse proxying across every deployed OpenBase service—whether hosted on Kubernetes (`k8s-service`), Google Cloud Run (`gcp-cloud-run`), Vercel (`vercel-webapp`), synthetic test doubles (`synthetic-service`), or custom `core.ServiceResource` components. Kubernetes-specific cluster inspection and `kubectl port-forward` tunneling live in the sibling [Kubernetes Clusters](./k8s.md) module.

## Requirement

### Functional

- List all deployed services across all providers in a stack (`k8s-service`, `gcp-cloud-run`, `vercel-webapp`, `synthetic-service`, or any manifest entry exporting `visibility` and `url`) with their provider, 4-tier visibility (`public`, `authenticated`, `internal`, `private`), optional Kubernetes namespace, Gateway auth status, and URL.
- Resolve authentication credentials automatically for protected services using an explicit bearer JWT, environment override, stack output secret, or platform cluster manifest bypass secret.
- Support unauthenticated requests that disable HTTP redirects so callers can verify Gateway edge blocking (`401`/`302`) directly.
- Reject direct external HTTP probes against cluster-local `private` services with `ErrPrivateServiceNoExternalURL`.
- Build a local HTTP reverse proxy for `internal` and protected `preview-*` services that preserves the upstream `Host` header and injects resolved Gateway auth headers.

### Non-Functional

- Reuse the Client's injected `*http.Client` and `*slog.Logger` across probes and reverse proxies so timeouts, custom TLS/dialers, and structured traces behave consistently.
- Keep service listing and probing independent of whether Kubernetes is provisioned in `infra/platform`.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Client["openbase.Client"] --> Env["openbase.Env (Services / Service)"]
    Env --> Service["*openbase.Service (k8s, gcp, vercel, synthetic, custom)"]
    Service -->|"NewRequest(path, opts).Run(ctx)"| Auth["ResolveAuth (JWT -> env -> stack -> optional platform k8s-cluster)"]
    Service -->|"NewReverseProxy(ctx, ...)"| Auth
    Auth --> HTTP["Client.BuildHTTPClient (Host override + optional GatewayAddr dialer)"]
```

- `Service` is the first-class handle returned by `Env.Services(ctx)` / `Env.Service(ctx, name)` (and `Stack.Services` / `Stack.Service`), carrying its owning `*Client`, `*StackOutputs`, normalized `Provider` (`ProviderFromKind`), visibility tier, and Gateway auth label (`none`, `preview-protected`, `gateway-auth`, `internal-protected`, `cluster-only`).
- `(*Service).ResolveAuth` resolves Bearer JWT or protection bypass headers without requiring a platform Kubernetes cluster when JWT, env bypass, or stack-level secrets are used.
- `(*Service).NewRequest(path, opts)` returns an inspectable `*ServiceRequest` executed via `.Run(ctx)`.
- `(*Service).NewReverseProxy` constructs a local bypass-injecting reverse proxy using `Client.BuildHTTPClient`.

### Interfaces and Contracts

#### Listing services across all providers in an environment

```go
env, err := openbase.PreviewEnv("pr-42")
services, err := client.Project("difflab-io").Env(env).Services(ctx)
for _, svc := range services {
	// svc.Provider: "k8s", "gcp", "vercel", "synthetic", ...
	// svc.Visibility: "public" | "authenticated" | "internal" | "private"
	// svc.GatewayAuth: "none" | "preview-protected" | "gateway-auth" | "internal-protected" | "cluster-only"
}
```

#### Authenticated and unauthenticated HTTP probing

```go
svc, err := client.Project("difflab-io").Env(env).Service(ctx, "ops")

// Authenticated probe (auto-resolves bypass secret or JWT).
resp, err := svc.NewRequest("/healthz", openbase.RequestOptions{
	Method: http.MethodGet,
}).Run(ctx)

// Unauthenticated probe (disables redirects to surface 401 / 302 Gateway blocks).
unauthResp, err := svc.NewRequest("/healthz", openbase.RequestOptions{
	Method: http.MethodGet,
	Unauth: true,
}).Run(ctx)
```

#### Local bypass-injecting reverse proxy

```go
proxy, upstream, auth, err := svc.NewReverseProxy(ctx, "", "")
server := &http.Server{Addr: "127.0.0.1:8080", Handler: proxy}
```

## Implementation

### Auth resolution precedence

`(*Service).ResolveAuth` checks sources in deterministic order: explicit JWT argument or `OPENBASE_JWT_TOKEN`, explicit `OPENBASE_PROTECTION_BYPASS`, stack-level `protectionBypassSecret` output, and finally (when a platform Kubernetes cluster exists) the matching `k8s-cluster`'s `protectionBypassHeader` / `protectionBypassSecret`.

### Gateway dial override

When callers set `GatewayAddr` (or `OPENBASE_GATEWAY_ADDR`), `Client.BuildHTTPClient` dials the override address directly while preserving the service's original `Host` header and TLS SNI so port-forwarded Envoy Gateways route requests identically to production DNS.

## References

- [OpenBase SDK Architecture](./index.md)
- [Client, Configuration, and Manifests](./client.md)
- [Projects](./projects.md)
- [Environments](./env.md)
- [Kubernetes Clusters](./k8s.md)
- [`based` CLI Architecture](../based/index.md)
- [Using the `based` CLI](../../user-guide/cli.md)
