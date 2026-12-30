---
title: OpenBase SDK (libs/openbase)
order: 5
---

# OpenBase SDK (`libs/openbase`): software architecture

## Overview

`libs/openbase` is the CLI-independent Go SDK layer that defines how OpenBase entities—configuration, backends, manifests, projects, services, and platform Kubernetes clusters—relate to Pulumi state backends managed by OpenBase. It serves CLI tools (`apps/based`), automated verification harnesses, and future control-plane or UI consumers. Today it provides read, discovery, probing, and proxying capabilities; declarative mutations, stack apply workflows, and consolidation of core Pulumi component interfaces from `libs/components/core` are explicit follow-up phases rather than current behavior.

## Requirement

### Functional

- Discover repository project defaults from standard Pulumi project metadata without depending on external workspace orchestrator files.
- Query one or more named Pulumi state backends across tenants to list projects, group active environments, and inspect exported `openbaseManifest` resources.
- Redact credential and secret attributes by default during manifest inspection, revealing them only when explicitly requested by the caller.
- Resolve service endpoints across all four visibility tiers (`public`, `authenticated`, `internal`, `private`), attach Gateway bypass or bearer credentials automatically, or omit credentials on demand to verify edge blocking.
- Inspect platform Kubernetes cluster readiness, export platform kubeconfigs, and open local tunnels to private or Gateway-protected services.
- Fail fast when a multi-resource lookup or multi-cluster platform query is ambiguous rather than guessing a target.

### Non-Functional

- Remain completely decoupled from terminal flags, standard I/O formatting, and Premise configuration files so any Go caller can embed the SDK directly.
- Propagate caller-provided structured logging and HTTP transport configuration uniformly across every remote backend call, OS command, and HTTP probe for end-to-end verifiability.
- Keep unit and real-backend integration tests deterministic without mocking OS command execution at the integration layer.

## Design

### Domain Taxonomy and Enforcement

OpenBase enforces a strict hierarchy across every managed Pulumi backend so stacks, names, and cross-stack manifests stay predictable across repositories and tenants:

```mermaid
flowchart TD
    Backend["Backend / Tenant (Pulumi State Backend)"] --> Platform["Platform ({org}/platform/platform) - Org accounts, WIF/OIDC, k8s-cluster"]
    Backend --> Project["Project ({project})"]
    Project --> Shared["Shared ({org}/{project}-shared/shared) - Repo-wide registries, DB projects, OIDC apps"]
    Project --> Envs["Environment ({org}/{project}/{env}) - Enforced tiers: dev, stage, prod, preview-{slug}"]
    Envs --> Resources["Resources (openbaseManifest) - Stateless, Stateful, Services (4 visibility tiers)"]
```

- **Three-tier scope model:** `Platform` owns organization-wide foundations once per tenant, `Project` owns shared repository resources (`shared`), and `Environment` isolates deployed workloads per tier (`dev`, `stage`, `prod`, `preview-<slug>`).
- **Coordinate and naming enforcement:** `libs/openbase` normalizes canonical project slugs (`CanonicalProject` strips `-shared`), formats deterministic stack references (`FormatStackRef`), and sorts project environments in tier order (`platform`, `shared`, `dev`, `stage`, `prod`, `preview-*`).
- **Environment and visibility boundaries:** Preview environments enforce default Gateway protection (`preview-protected`), `internal` and `authenticated` services enforce Gateway auth headers, and `private` services reject direct external probing in favor of cluster-local port forwarding.
- **Core contract consolidation (planned):** The Pulumi lifecycle, environment validation, and resource interfaces (`AccountResource`, `StatelessResource`, `StatefulResource`, `ServiceResource`, `Visibility`, `BranchConfig`) currently in `libs/components/core` share this taxonomy and are planned to consolidate into `libs/openbase`.

### Components and Responsibilities

```mermaid
flowchart TD
    CLI["apps/based (BasedContext CLI)"] --> Client["openbase.Client"]
    Other["Tests / Automation / Future UI"] --> Client

    subgraph SDK["libs/openbase (SDK Layer)"]
        Client --> Backend["backend.go (Backend, Platform, Stack)"]
        Backend --> Config["config.go (RepoConfig & BackendConfig)"]
        Backend --> Projects["projects.go (Project & ProjectGroup)"]
        Projects --> Env["env.go (Environment & Env)"]
        Backend --> Manifest["manifest.go (Manifest & Redaction)"]
        Env --> Services["services.go (ServiceEntry & Auth)"]
        Backend --> K8s["k8s.go (ClusterManifest & Status)"]
    end

    Backend --> Pulumix["libs/goutils/pulumix (Remote Extensions)"]
    K8s --> OSX["libs/goutils/osx (Process Execution + slog)"]
    Pulumix --> OSX
```

- `Client` (`backend.go`) owns one or more named `*Backend` instances (each scoped to a tenant, backend URL, and optional Pulumi org) alongside shared `*slog.Logger` and `*http.Client` defaults, and exposes `Platform()`, `Project(name)`, `CurrentProject()`, and `Stack(rawRef)` handles.
- `config.go` discovers `RepoConfig` from `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, or `./Pulumi.yaml`, normalizes canonical project slugs, and formats stack coordinates.
- `env.go` enforces canonical deployable environment tiers (`dev`, `stage`, `prod`, `preview-<slug>`) via `Environment`, `ParseEnvironment`, `PreviewEnv`, and the `*Env` scope handle (`Outputs`, `Services`, `Service`).
- `manifest.go` decodes `openbaseManifest` outputs, filters resources by kind and alias, and applies secret-key redaction.
- `projects.go` models `Project` handles (`Shared()`, `Env(env)`, `ResolveEnv(ctx, raw)`) and groups remote stacks into `ProjectGroup` records sorted by tier (`platform`, `shared`, `dev`, `stage`, `prod`, `preview-*`).
- `services.go` extracts `ServiceEntry` records, resolves Gateway auth credentials, executes HTTP probes, and builds bypass-injecting local reverse proxies.
- `k8s.go` attaches `Cluster`, `Kubeconfig`, and `ClusterStatus` to `*Platform`, inspects node and Envoy Gateway readiness, and runs `kubectl port-forward` for private services.
- `libs/goutils/pulumix` supplies single-file generic Pulumi remote-backend helpers (`ListRemoteStacks`, `ReadRemoteStackOutputs`), and `libs/goutils/osx` executes external binaries with structured `slog` tracing.

### Interfaces and Contracts

#### Client and multi-backend setup (`backend.go`, `config.go`)

```go
client := openbase.NewClient(
	openbase.BackendConfig{
		Name:   "primary",
		Tenant: "cloudvoyant",
		URL:    os.Getenv("PULUMI_BACKEND_URL"),
	},
	repoRoot,
	openbase.WithLogger(logger),
	openbase.WithHTTPClient(httpClient),
	openbase.WithBackend(openbase.BackendConfig{
		Name:   "sandbox",
		Tenant: "cloudvoyant-e2e",
		URL:    "gs://cloudvoyant-openbase-e2e-state",
	}),
)

backend := client.DefaultBackend()
sandbox, ok := client.Backend("sandbox")
```

#### Platform, Project, Shared, and enforced Env queries (`projects.go`, `env.go`, `manifest.go`)

```go
groups, err := backend.ListProjects(ctx)

platOuts, err := backend.Platform().Outputs(ctx)
proj := backend.Project("difflab-io") // or backend.CurrentProject()
envs, err := proj.ListEnvironments(ctx)
sharedOuts, err := proj.Shared().Outputs(ctx)

env, err := openbase.ParseEnvironment("preview-pr-42") // rejects "staging", "shared", "preview-UPPER"
envOuts, err := proj.Env(env).Outputs(ctx)

matches := openbase.FilterManifestResources(envOuts.Manifest, "k8s-service", "")
for _, match := range matches {
	safeAttrs := openbase.RedactAttributes(match.Attributes, false)
	_ = safeAttrs
}
```

#### Service probing and platform Kubernetes inspection (`services.go`, `k8s.go`)

```go
svc, outputs, err := backend.Project("difflab-io").Env(env).Service(ctx, "ops")
resp, err := backend.DoServiceRequest(ctx, outputs, svc, openbase.ServiceRequestOptions{
	Method: http.MethodGet,
	Path:   "/healthz",
})

kubeconfig, target, err := backend.Platform().Kubeconfig(ctx, "")
status, err := backend.Platform().ClusterStatus(ctx, "")
```

## Implementation

### Dependency direction and extension points

`libs/openbase` depends only on the Go standard library, `libs/goutils/osx`, and `libs/goutils/pulumix`. It never imports `apps/based` or cloud provider packages under `libs/components/*`. Multi-backend registries attach additional backends through `WithBackend` or `(*Client).AddBackend`, providing the anchor for future multi-tenant queries and declarative mutation/apply operations.

### Invariants and error contracts

- Sentinel errors (`ErrProjectNotFound`, `ErrInvalidEnvironment`, `ErrResourceNotFound`, `ErrAmbiguousResource`, `ErrAttributeNotFound`, `ErrPrivateServiceNoExternalURL`) let callers distinguish missing projects, disallowed environments, missing targets, ambiguous lookups, and cluster-local service guardrails cleanly.
- `DiscoverRepoConfig` walks up to the Git root reading only `Pulumi.yaml` files and never reads `premise.yaml`.
- Integration tests run real `pulumi` processes against temporary `file://` backends and real `httptest.NewServer` listeners rather than mocking `osx`.

## References

- [OpenBase Architecture Overview](../index.md)
- [Backends, Multi-Tenancy, and Manifests](./backend.md)
- [Projects](./projects.md)
- [Environments](./env.md)
- [Services, Gateway Auth, and Proxying](./services.md)
- [`based` CLI Architecture](../based/index.md)
- [Cross-Stack Lookups and Manifests](../scopes.md)
