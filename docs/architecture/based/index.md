---
title: based CLI (apps/based)
order: 6
---

# `based` CLI (`apps/based`): software architecture

## Overview

`apps/based` builds the `based` command-line tool (and its short `ob` symlink alias) as a thin Cobra presentation layer over `libs/openbase`. It serves OpenBase developers and CI pipelines inspecting projects, querying `openbaseManifest`, probing or proxying deployed services, and checking platform Kubernetes clusters. It intentionally excludes stack deployment orchestration (`pulumi up` / `pulumi destroy`), imperative local cluster creation (`kind` / `kubectl apply`), and Premise configuration parsing.

## Requirement

### Functional

- List all OpenBase projects and active environment tiers across a shared Pulumi state backend from any working directory.
- Query exported `openbaseManifest` resources by project, environment, kind, resource name, and attribute in human-readable table, raw value, or JSON formats while masking secrets by default.
- List deployed services with visibility and Gateway auth status, send authenticated or explicitly unauthenticated HTTP requests to verify edge protection, and start local proxies for protected or private services.
- Inspect platform Kubernetes cluster health and export platform kubeconfigs read-only from stack state.
- Expose an optional verbose mode that emits structured diagnostic traces to `stderr` without corrupting machine-readable `stdout`.

### Non-Functional

- Keep the CLI binary free of domain logic duplication so every command stays a thin adapter over `libs/openbase`.
- Support modular subcommand registration so independent commands (such as sandbox reaper tools) can be added cleanly without modifying existing command implementations.
- Verify end-to-end CLI behavior against real local Pulumi backends and HTTP servers rather than mocked command runners.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    User["Developer / CI"] --> Root["main.go (NewRootCommand)"]
    Root --> Ctx["context.go (BasedContext)"]
    Ctx --> Projects["projects.go (projects ls)"]
    Ctx --> Lookup["lookup.go (lookup)"]
    Ctx --> Service["service.go (service / svc)"]
    Ctx --> K8s["k8s.go (k8s status / kubeconfig)"]

    Projects --> SDK["libs/openbase (SDK Layer)"]
    Lookup --> SDK
    Service --> SDK
    K8s --> SDK
```

- `main.go` constructs the root Cobra command, binds global flags (`--backend`, `--org`, `--verbose`), attaches verbose `slog` output in `PersistentPreRun`, and registers each subcommand group.
- `context.go` defines `BasedContext`, holding `*openbase.Client` and `Verbose`, plus shared JSON formatting helpers.
- `projects.go` renders `(*openbase.Backend).ListProjects` as an aligned `PROJECT / STACKS` table.
- `lookup.go` resolves stack coordinates and renders `openbase.FilterManifestResources` / `openbase.RedactAttributes` as JSON, raw attribute values, or tables.
- `service.go` implements `ls`, `curl`, and `proxy` (`svc` alias) over `libs/openbase` service probing, local reverse proxying, and private port-forwarding, handling `SIGINT`/`SIGTERM` cleanly.
- `k8s.go` implements read-only `status` and `kubeconfig` subcommands over `libs/openbase` platform cluster helpers.

### Interfaces and Contracts

#### Context wiring and root command (`context.go`, `main.go`)

```go
ctx := NewDefaultBasedContext()
rootCmd := NewRootCommand(ctx)
if err := rootCmd.Execute(); err != nil {
	os.Exit(1)
}
```

#### Inventory and manifest lookups (`projects.go`, `lookup.go`)

```sh
based --verbose projects ls
based lookup --project platform --json
based lookup db --project difflab-io --env dev --attr databaseUrl
```

#### Service probing and proxying (`service.go`)

```sh
ob svc ls --project difflab-io --env preview-pr-42
ob svc curl ops /healthz --project difflab-io --env preview-pr-42
ob svc curl ops /healthz --project difflab-io --env preview-pr-42 --unauth
ob svc proxy worker --project difflab-io --env preview-pr-42 --port 8080
```

#### Read-only platform Kubernetes commands (`k8s.go`)

```sh
based k8s status
based k8s kubeconfig > /tmp/platform-kubeconfig.yaml
```

## Implementation

### Single dependency injection point

`BasedContext` holds only `*openbase.Client` and `Verbose`. Both `*slog.Logger` and `*http.Client` live inside `openbase.Client` / `openbase.Backend` (`WithLogger`, `WithHTTPClient`), avoiding duplicated dependency fields in the CLI layer.

### Command composition and binary alias

Each command group exports one `new<Group>Command(*BasedContext)` constructor registered in `NewRootCommand`. `mise run //apps/based:build` compiles `apps/based/dist/based` and creates the `ob -> based` symlink alias alongside it. All human and JSON outputs write strictly to `stdout`, while `--verbose` debug logs and status banners write to `stderr` so piping stays clean.

## References

- [OpenBase SDK Architecture](../openbase/index.md)
- [Backends, Multi-Tenancy, and Manifests](../openbase/backend.md)
- [Projects](../openbase/projects.md)
- [Environments](../openbase/env.md)
- [Services, Gateway Auth, and Proxying](../openbase/services.md)
- [Using the `based` CLI](../../user-guide/cli.md)
- [OpenBase Architecture Overview](../index.md)
