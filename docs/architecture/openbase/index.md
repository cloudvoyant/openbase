---
title: OpenBase SDK (libs/openbase)
order: 5
---

# OpenBase SDK (`libs/openbase`): software architecture

## Overview

`libs/openbase` is the CLI-independent Go SDK layer that defines how OpenBase entities—configuration, org-scoped clients, manifests, projects, environments, services, and platform Kubernetes clusters—map onto Pulumi state backends managed by OpenBase. Each `*openbase.Client` represents one organization and state backend; multi-org or multi-tenant callers simply construct one `Client` per org/backend. It serves CLI tools (`apps/based`), automated verification harnesses, and future control-plane or UI consumers. Today it provides read, discovery, probing, and proxying capabilities; declarative mutations, stack apply workflows, and consolidation of core Pulumi component interfaces from `libs/components/core` are explicit follow-up phases rather than current behavior.

## Requirement

### Functional

- Discover repository project defaults from standard Pulumi project metadata without depending on external workspace orchestrator files.
- Query an organization's Pulumi state backend to list projects, group active environments, and inspect exported `openbaseManifest` resources (instantiating separate clients when operating across multiple orgs or backends).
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
    Client["Client (1 Client = 1 Org / State Backend)"] --> Platform["Platform ({org}/platform/platform) - Org accounts, WIF/OIDC, k8s-cluster"]
    Client --> Project["Project ({project})"]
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
        Client["client.go (Client, Platform, Stack)"] --> Config["config.go (ClientConfig & RepoConfig)"]
        Client --> Projects["projects.go (Project & ProjectGroup)"]
        Projects --> Env["env.go (Environment & Env)"]
        Client --> Manifest["manifest.go (Manifest & Redaction)"]
        Env --> Services["services.go (ServiceEntry & Auth)"]
        Client --> K8s["k8s.go (ClusterManifest & Status)"]
    end

    Client --> Pulumix["libs/goutils/pulumix (Remote Extensions)"]
    K8s --> OSX["libs/goutils/osx (Process Execution + slog)"]
    Pulumix --> OSX
```

- `Client` (`client.go`) represents one organization and Pulumi state backend with optional `*slog.Logger` and `*http.Client` injection, exposing `Platform()` (`Outputs`, `Accounts`, `Providers`, `Clusters`, `Cluster`), `Project(name)`, `CurrentProject()`, `ListProjects(ctx)`, and `Stack(rawRef)` directly.
- `config.go` defines `ClientConfig`, discovers `RepoConfig` from `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, or `./Pulumi.yaml`, normalizes canonical project slugs, and formats stack coordinates.
- `env.go` enforces canonical deployable environment tiers (`dev`, `stage`, `prod`, `preview-<slug>`) via `Environment`, `ParseEnvironment`, `PreviewEnv`, and the `*Env` scope handle (`Outputs`, `Services`, `Service`).
- `manifest.go` decodes `openbaseManifest` outputs, filters resources by kind and alias, and applies secret-key redaction.
- `projects.go` models `Project` handles (`Shared()`, `Env(env)`, `ResolveEnv(ctx, raw)`, `ListEnvironments(ctx)`) and groups remote stacks into `ProjectGroup` records sorted by tier (`platform`, `shared`, `dev`, `stage`, `prod`, `preview-*`).
- `services.go` extracts `ServiceEntry` records across all providers (`k8s`, `gcp`, `vercel`, `synthetic`, custom), resolves Gateway auth credentials, executes HTTP probes, and builds bypass-injecting local reverse proxies.
- `k8s.go` models optional `*K8sCluster` handles (`Kubeconfig()`, `Status(ctx)`) resolved via `Platform().Clusters(ctx)` / `Platform().Cluster(ctx, alias)` and runs `kubectl port-forward` for private Kubernetes services.
- `libs/goutils/pulumix` supplies single-file generic Pulumi remote-backend helpers (`ListRemoteStacks`, `ReadRemoteStackOutputs`), and `libs/goutils/osx` executes external binaries with structured `slog` tracing.

### Interfaces and Contracts

#### Org-scoped Client setup (`client.go`, `config.go`)

```go
client := openbase.NewClient(openbase.ClientConfig{
	BackendURL: os.Getenv("PULUMI_BACKEND_URL"),
	Org:        "cloudvoyant",
	WorkDir:    repoRoot,
	Logger:     logger,
	HTTPClient: httpClient,
})

// Multi-org / multi-backend callers instantiate one Client per org/backend.
sandbox := openbase.NewClient(openbase.ClientConfig{
	BackendURL: "gs://cloudvoyant-openbase-e2e-state",
	Org:        "cloudvoyant-e2e",
	Logger:     logger.With("org", "cloudvoyant-e2e"),
})
```

#### Platform, Project, Shared, and enforced Env queries (`projects.go`, `env.go`, `manifest.go`)

```go
groups, err := client.ListProjects(ctx)

platOuts, err := client.Platform().Outputs(ctx)
proj := client.Project("difflab-io") // or client.CurrentProject()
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

#### Service probing and optional platform Kubernetes inspection (`services.go`, `k8s.go`)

```go
// Discover provisioned platform providers (works with or without Kubernetes).
providers, err := client.Platform().Providers(ctx)

// Probe any deployed service (k8s, Cloud Run, Vercel, custom).
svc, outputs, err := client.Project("difflab-io").Env(env).Service(ctx, "ops")
resp, err := client.DoServiceRequest(ctx, outputs, svc, openbase.ServiceRequestOptions{
	Method: http.MethodGet,
	Path:   "/healthz",
})

// Inspect Kubernetes only when a k8s-cluster is configured on the platform.
cluster, err := client.Platform().Cluster(ctx, "")
kubeconfig, err := cluster.Kubeconfig()
status, err := cluster.Status(ctx)
```

## Implementation

### Dependency direction and extension points

`libs/openbase` depends only on the Go standard library, `libs/goutils/osx`, and `libs/goutils/pulumix`. It never imports `apps/based` or cloud provider packages under `libs/components/*`. Keeping state storage behind `Client` (one `Client` per org/backend) lets future releases add declarative mutation/apply operations or alternative state backends without breaking caller signatures.

### Invariants and error contracts

- Sentinel errors (`ErrProjectNotFound`, `ErrInvalidEnvironment`, `ErrResourceNotFound`, `ErrAmbiguousResource`, `ErrAttributeNotFound`, `ErrPrivateServiceNoExternalURL`) let callers distinguish missing projects, disallowed environments, missing targets, ambiguous lookups, and cluster-local service guardrails cleanly.
- `DiscoverRepoConfig` walks up to the Git root reading only `Pulumi.yaml` files and never reads `premise.yaml`.
- Integration tests run real `pulumi` processes against temporary `file://` backends and real `httptest.NewServer` listeners rather than mocking `osx`.

## References

- [OpenBase Architecture Overview](../index.md)
- [Client, Configuration, and Manifests](./client.md)
- [Projects](./projects.md)
- [Environments](./env.md)
- [Services and Gateway Auth](./services.md)
- [Kubernetes Clusters](./k8s.md)
- [`based` CLI Architecture](../based/index.md)
- [Cross-Stack Lookups and Manifests](../scopes.md)
