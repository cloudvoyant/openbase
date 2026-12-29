---
title: Service
order: 2
---

# k8s.Service - software architecture

## Overview

`k8s.NewService` implements `core.ServiceResource` (`openbase:k8s:Service`, manifest kind `"k8s-service"`). It deploys one unified Kubernetes compute primitive covering web apps, REST APIs, WebSockets, SSE, and gRPC/ConnectRPC (`h2c`), hiding raw `Namespace`, `LimitRange`, `Secret`, `ksvc`/`Deployment`, `Backend`, `HTTPRoute`, `SecurityPolicy`, and `NetworkPolicy` boilerplate behind OpenBase's 4-tier `Visibility` and `Links` contracts.

## Routing and dual-rule edge auth

```mermaid
flowchart TD
  Client["Incoming Request"] --> GW["Envoy Gateway\n(PublicGateway / InternalGateway)"]
  GW --> Route["HTTPRoute (<name>-route)"]
  Route -->|"PublicPaths (/healthz, /api/webhooks/)"| Backend["Knative Backend / v1.Service"]
  Route -->|"Header: x-openbase-protection-bypass"| BypassPol["SecurityPolicy: apiKeyAuth"] --> Backend
  Route -->|"Header: Authorization: Bearer ..."| JWTPol["SecurityPolicy: jwt (JWKS)"] --> Backend
  Route -->|"Fallback (/)"| OIDC["SecurityPolicy: oidc\n(or fail-closed apiKeyAuth/jwt)"] --> Backend
```

- **`VisibilityPublic`**: Attaches to `PublicGateway`. On `preview-*` stacks, `ProtectPreviews` defaults to `true`, automatically attaching Envoy Gateway protection.
- **`VisibilityAuthenticated`**: Attaches to `PublicGateway` and **fails closed** with `ErrAuthRequired` if `ServiceArgs.Auth` is omitted. It never inherits `Cluster.InternalAuth`, and for JWT-only APIs/gRPC (`Auth.JWT` without `Auth.OIDC`), Envoy attaches `spec.jwt` directly to the catch-all `/` rule so missing or invalid Bearer tokens return `401` with zero `302` browser redirects.
- **`VisibilityInternal`**: Attaches to `InternalGateway` (or shared `PublicGateway`) and **fails closed** with `ErrInternalAuthRequired` if neither `ServiceArgs.Auth` nor `Cluster.InternalAuth` provides an authentication mechanism.
- **`VisibilityPrivate`**: Creates no `HTTPRoute`, sets Knative `networking.knative.dev/visibility: cluster-local`, creates a direct `ClusterIP` `Service` (`<name>-direct`) and ingress `NetworkPolicy`, and publishes cluster-local DNS via `Links`.

## Knative Serving and direct `NetworkPolicy` isolation

By default (`DisableKnative: false`), `k8s.NewService` creates a `serving.knative.dev/v1` `Service` marked `cluster-local` (`minScale: 1` for `dev`/`stage`/`prod`, `minScale: 0` with `300s` retention for `preview-*`, `3600s` timeout) paired with an Envoy Gateway `Backend` (`gateway.envoyproxy.io/v1alpha1`) and `URLRewrite` so external Gateway traffic routes cleanly through Knative Activator for `0 -> 1` cold-start wake-up.

When `AllowedProjects` is set or `Visibility == VisibilityPrivate`, `k8s.NewService` also creates a direct `ClusterIP` `v1.Service` (`<name>-direct`) targeting `openbase-service: <name>` and exports it as `InternalURL`. Cross-namespace pod-to-pod calls therefore preserve the caller's real source pod IP so CNI `NetworkPolicy` rules accurately permit `AllowedProjects` and block unauthorized namespaces.

## Cluster-aware `Links`

Every `k8s.Service` exports `clusterId`, `url`, `internalUrl`, `externalUrl`, and `visibility` in `openbaseManifest`. When consumed by another `k8s.Service` via `Links` (same stack or cross-project `openbase.LookupEnv` + `k8s.LookupService`):

- Matching `clusterId` -> injects `internalUrl` (cluster-local DNS, zero egress).
- Different `clusterId` -> injects `externalUrl` (HTTPS Gateway URL).
- Different `clusterId` + `VisibilityPrivate` -> fails fast during `pulumi preview` with `ErrCrossClusterPrivateLink`.
