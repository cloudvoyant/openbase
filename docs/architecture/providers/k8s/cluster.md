---
title: Cluster
order: 1
---

# k8s.Cluster - software architecture

## Overview

`k8s.NewCluster` registers an organization-level Kubernetes cluster in `infra/platform` implementing `core.AccountResource` (`openbase:k8s:Cluster`, manifest kind `"k8s-cluster"`). It wraps cluster credentials (`Kubeconfig` / `Context`), creates the OpenBase Gateway namespace (`openbase-gateway` by default to avoid colliding with `envoy-gateway-system`), provisions `PublicGateway` and an optional separate `InternalGateway`, optionally mints a `cert-manager` wildcard `Certificate`, generates or stores `protectionBypassSecret`, and exports all cluster policies in `openbaseManifest`.

## Design

```mermaid
flowchart TD
  Cluster["k8s.NewCluster (infra/platform)"] --> Prov["kubernetes.Provider"]
  Cluster --> Addons["Optional yaml/v2 ConfigFiles\n(Envoy Gateway, cert-manager, Knative, agent-sandbox)"]
  Cluster --> GWNS["Namespace: openbase-gateway"]
  GWNS --> PubGW["Gateway: <name>-public\nallowedRoutes: All"]
  GWNS --> IntGW["Optional Gateway: <name>-internal\n(separate Gateway.InternalClassName)"]
  GWNS --> Cert["Optional cert-manager Certificate\n(*.baseDomain)"]
  Cluster --> Bypass["random.RandomPassword\n(protectionBypassSecret)"]
```

### Multi-cluster alias safety

`k8s.LookupCluster(plat, alias...)` resolves manifest attributes by kind `"k8s-cluster"`. When multiple named clusters exist (such as `"k8s-nonprod"` and `"k8s-prod"`), passing an explicit alias selects that cluster, while omitting the alias fails fast with `core.ErrAmbiguousResource`.

### Memoized stack-root Namespace

`libs/components/k8s` memoizes one `kubernetes.Provider` per `(ctx, clusterAlias)` and one stack-root `Namespace` (`<project>-<env>`), `LimitRange` (`openbase-defaults`), and least-privilege baseline `ServiceAccount`/`Role`/`RoleBinding` per `(ctx, clusterAlias, namespace)`. Because the Namespace is registered at stack root rather than parented to an individual service, adding or removing services never disturbs the Namespace, while `pulumi destroy` on `preview-*` deletes the entire Namespace cleanly.
