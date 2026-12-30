---
title: OpenBase SDK (libs/openbase)
order: 5
---

# OpenBase SDK (`libs/openbase`) - software architecture

`libs/openbase` is the CLI-independent Go SDK layer that defines how OpenBase entities—configuration, backends, manifests, projects, services, and platform Kubernetes clusters—map onto Pulumi state backends. Today it powers read, inspection, probing, and proxying workflows; over time it is designed to host multi-backend/multi-tenant registries, declarative mutations and apply operations, and the core Pulumi resource contracts currently in `libs/components/core`.

## Component architecture

```mermaid
flowchart TD
  CLI["apps/based (BasedContext CLI)"] --> Client["openbase.Client\nActive/Named Backends + Logger + HTTPClient"]
  Other["Automation / Tests / Future UI"] --> Client

  subgraph SDK["libs/openbase (SDK Layer)"]
    Client --> Backend["backend.go\nBackend (Name, Tenant, URL, Org)\nListStacks, ReadStackOutputs, ResolveOrg"]
    Backend --> Config["config.go\nRepoConfig, BackendConfig\nDiscoverRepoConfig, FormatStackRef"]
    Backend --> Manifest["manifest.go\nManifest, LookupMatch\nParseManifest, RedactAttributes"]
    Backend --> Projects["projects.go\nProjectGroup\nGroupStacksByProject, ListProjects"]
    Backend --> Services["services.go\nServiceEntry, ServiceAuth\nDoServiceRequest, NewServiceReverseProxy"]
    Backend --> K8s["k8s.go\nClusterManifest, ClusterStatus\nFetchPlatformKubeconfig, InspectClusterStatus, PortForward"]
  end

  Backend --> Pulumix["libs/goutils/pulumix\nSingle-file generic Pulumi SDK/remote extensions\nListRemoteStacks, ReadRemoteStackOutputs"]
  K8s --> OSX["libs/goutils/osx\nRun, RunStreaming, WriteTempFile + slog tracing"]
  Pulumix --> OSX
```

## Module responsibilities

| Module | File | Responsibility |
| --- | --- | --- |
| Configuration & coordinates | `config.go` | Discovers repo defaults from `Pulumi.yaml` (`infra/env`, `infra/shared`, root), normalizes project slugs, formats canonical stack refs, and models `BackendConfig` for multi-backend/tenant setups. Never reads Premise files. |
| Manifest & redaction | `manifest.go` | Decodes `openbaseManifest` stack outputs, filters resources by kind and alias, and masks secret-like attribute keys unless explicitly revealed. |
| Backend & Client | `backend.go` | Manages one or more named `*Backend` handles per `Client` with shared `*slog.Logger` and `*http.Client` injection, organization resolution, and stack coordinate lookup. |
| Projects | `projects.go` | Groups remote stacks into canonical OpenBase projects sorted in tier order (`platform`, `shared`, `dev`, `stage`, `prod`, `preview-*`). |
| Services | `services.go` | Extracts 4-tier services (`public`, `authenticated`, `internal`, `private`), resolves Gateway auth (`x-openbase-protection-bypass` or Bearer JWT), executes HTTP requests, and builds bypass-injecting reverse proxies. |
| Platform Kubernetes | `k8s.go` | Resolves platform `k8s-cluster` manifests (enforcing ambiguity checks on multi-cluster platforms), fetches kubeconfigs, inspects Gateway/controller readiness, and forwards private services via `kubectl port-forward`. |

## Observability and testing boundaries

- **Injected `*slog.Logger` and `*http.Client`:** `NewClient` accepts `WithLogger` and `WithHTTPClient` and propagates both to every registered `*Backend`, down into `pulumix` remote queries, `osx` process execution, and HTTP service probes.
- **No OS mocks at the integration layer:** Integration tests in `libs/goutils/pulumix`, `libs/openbase`, and `apps/based` execute real `pulumi` processes against temporary local `file://` backends and real `httptest.NewServer` listeners rather than mocking command execution.

## Subcomponent guides

- [Backends, Multi-Tenancy, and Manifests](./backend.md) — `Client`, `Backend`, stack resolution, and secret redaction.
- [Services, Gateway Auth, and Proxying](./services.md) — 4-tier visibility, bypass/JWT resolution, HTTP probing, and private port-forwarding.
- [`based` CLI Architecture](../based/index.md) — How `apps/based` wires `BasedContext` and Cobra commands onto `libs/openbase`.
