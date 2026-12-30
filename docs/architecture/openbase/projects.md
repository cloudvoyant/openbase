---
title: Projects
order: 2
---

# Projects (`libs/openbase/projects.go`): software architecture

## Overview

`libs/openbase/projects.go` models OpenBase projects inside a managed Pulumi backend. It turns raw Pulumi stacks into canonical OpenBase project inventories (`ProjectGroup`) and provides the `*Project` handle linking each project to its shared stack (`Shared()`) and its enforced deployable environments (`Env`, `ResolveEnv`, `ListEnvironments`). It operates strictly in read/discovery mode and does not mutate project infrastructure.

## Requirement

### Functional

- Group all stacks in a backend under canonical OpenBase project slugs, normalizing `-shared` stack projects back to their parent project.
- Order projects with `platform` first followed alphabetically by project name, and order each project's stacks by canonical tier (`platform`, `shared`, `dev`, `stage`, `prod`, then `preview-*`).
- Resolve the active project automatically from the current repository's `Pulumi.yaml` metadata, or target any named project explicitly.
- List only active deployable environments (`dev`, `stage`, `prod`, `preview-*`) for a project in canonical tier order, excluding `shared` and non-environment stacks.
- Navigate directly from a project to its `shared` stack or to a validated deployable environment scope.

### Non-Functional

- Never depend on Premise configuration files when inferring the current repository project.
- Fail fast with `ErrProjectNotFound` when no project is supplied and no `Pulumi.yaml` exists within the Git repository.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Client["openbase.Client"] -->|"ListProjects(ctx)"| Groups["[]ProjectGroup (platform, shared, dev, stage, prod, preview-*)"]
    Client -->|"Project(name) / CurrentProject()"| Project["openbase.Project"]
    Project -->|"Shared()"| SharedStack["openbase.Stack ({org}/{project}-shared/shared)"]
    Project -->|"Env(env) / ResolveEnv(ctx, raw)"| Env["openbase.Env ({org}/{project}/{env})"]
    Project -->|"ListEnvironments(ctx)"| Envs["[]openbase.Environment (deployable tiers only)"]
```

- `Project` binds a canonical project slug to a `*Client` and serves as the entry point for `Shared()`, `Env(env)`, `ResolveEnv(ctx, raw)`, and `ListEnvironments(ctx)`.
- `ProjectGroup` summarizes a project's Pulumi organization and active stack list across the backend.
- `GroupStacksByProject` normalizes raw `pulumix.RemoteStackSummary` slices into deterministic tier-ordered `ProjectGroup` slices.

### Interfaces and Contracts

#### Discovering all projects in a state backend

```go
groups, err := client.ListProjects(ctx)
for _, g := range groups {
	// g.Project: "platform", "difflab-io", ...
	// g.Stacks:  ["shared", "dev", "stage", "prod", "preview-pr-42"]
}
```

#### Navigating a project's shared stack and environments

```go
// Explicit project or inferred from repo Pulumi.yaml
proj := client.Project("difflab-io")
current, err := client.CurrentProject()

// Read repo-wide shared stack (<org>/difflab-io-shared/shared)
sharedOuts, err := proj.Shared().Outputs(ctx)

// List active deployable environments (excludes "shared")
envs, err := proj.ListEnvironments(ctx)

// Resolve an explicit flag, OPENBASE_ENV, git preview-* branch, or default "dev"
envHandle, err := proj.ResolveEnv(ctx, flagEnv)
```

## Implementation

### Canonical slug and tier ordering

`Client.Project(name)` normalizes inputs with `CanonicalProject`, stripping any trailing `-shared` suffix so callers passing either `difflab-io` or `difflab-io-shared` target the same project. `compareStackTier` assigns deterministic ranks (`platform=0`, `shared=1`, `dev=2`, `stage=3`, `prod=4`, `preview-*=5`, unknown=6) with lexicographic tie-breaking within each rank.

### Environment filtering in `ListEnvironments`

`(*Project).ListEnvironments` scans remote stacks matching `CanonicalProject(parsed.Project) == p.name` and passes each stack name through `ParseEnvironment`, automatically excluding `shared` and any unrecognized stack names while returning deduplicated, tier-sorted `[]Environment`.

## References

- [OpenBase SDK Architecture](./index.md)
- [Client, Configuration, and Manifests](./client.md)
- [Environments and Tier Enforcement](./env.md)
- [Services and Gateway Auth](./services.md)
- [Kubernetes Clusters](./k8s.md)
- [`based` CLI Architecture](../based/index.md)
