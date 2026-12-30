---
title: Environments
order: 3
---

# Environments (`libs/openbase/env.go`): software architecture

## Overview

`libs/openbase/env.go` standardizes deployable OpenBase environments (`dev`, `stage`, `prod`, and ephemeral `preview-<slug>`) and binds environment enforcement directly into the SDK handle hierarchy (`*Env`). It ensures CLI commands, automation, and future mutation workflows validate environment names before touching any remote Pulumi stack. Platform (`platform`) and shared (`shared`) scopes are intentionally excluded from `Environment` because they are modeled as dedicated `Platform` and `Project.Shared()` scopes.

## Requirement

### Functional

- Accept only canonical deployable environment names: persistent tiers (`dev`, `stage`, `prod`) and ephemeral branch tiers (`preview-<slug>` with lowercase alphanumeric and hyphenated slugs).
- Reject non-deployable scopes (`platform`, `shared`) and non-standard names (`staging`, `production`, `qa`, uppercase or malformed preview slugs) with a typed validation error.
- Expose clear predicates for callers to distinguish persistent tiers (`dev`, `stage`, `prod`), deletion-protected tiers (`stage`, `prod`), and ephemeral preview tiers (`preview-<slug>` and its `<slug>` ID).
- Provide an environment scope handle that resolves its canonical Pulumi stack reference, reads stack outputs and `openbaseManifest`, and lists or locates deployed services in that environment.

### Non-Functional

- Enforce environment validation at both parse time (`ParseEnvironment` / `PreviewEnv`) and execution time (`StackRef` / `Outputs`) so even manually constructed invalid `Environment` values fail fast before invoking remote backend queries.
- Keep environment semantics aligned with `libs/components/core` so both packages can consolidate onto one `openbase.Environment` type without breaking behavior.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Raw["Raw string / --env / OPENBASE_ENV / git branch"] -->|"ParseEnvironment / PreviewEnv"| Environment["openbase.Environment (dev | stage | prod | preview-{slug})"]
    Project["openbase.Project"] -->|"Env(env) / ResolveEnv(ctx, raw)"| Env["openbase.Env"]
    Env -->|"StackRef(ctx)"| Ref["{org}/{project}/{env}"]
    Env -->|"Outputs(ctx)"| Outputs["*openbase.StackOutputs"]
    Env -->|"Services(ctx) / Service(ctx, name)"| Services["[]openbase.ServiceEntry"]
```

- `Environment` is the typed string representing one deployable tier (`EnvDev`, `EnvStage`, `EnvProd`, or `preview-<slug>`), with classification helpers (`IsPreview`, `PreviewID`, `IsProtected`, `IsEphemeral`, `IsPersistent`).
- `ParseEnvironment` and `PreviewEnv` validate raw environment strings and preview slugs against the canonical slug regex (`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`), returning `ErrInvalidEnvironment` on violation.
- `Env` binds a `*Project` and `Environment` to resolve canonical stack coordinates (`StackRef`), fetch outputs (`Outputs`), and inspect deployed services (`Services`, `Service`).

### Interfaces and Contracts

#### Parsing and classifying environments

```go
env, err := openbase.ParseEnvironment("preview-pr-42")
// env.IsPreview() == true, env.PreviewID() == "pr-42", env.IsEphemeral() == true

preview, err := openbase.PreviewEnv("feat-auth")
// preview == openbase.Environment("preview-feat-auth")

// Fails fast with openbase.ErrInvalidEnvironment:
_, err = openbase.ParseEnvironment("staging")
_, err = openbase.ParseEnvironment("shared")
```

#### Reading outputs and services through an `*Env` handle

```go
envHandle := client.Project("difflab-io").Env(openbase.EnvProd)

ref, err := envHandle.StackRef(ctx)
outputs, err := envHandle.Outputs(ctx)
services, outputs, err := envHandle.Services(ctx)
svc, outputs, err := envHandle.Service(ctx, "api")
```

## Implementation

### Defense-in-depth validation

Because Go allows casting any string to `openbase.Environment("staging")`, `(*Env).StackRef` re-validates `e.env` via `ParseEnvironment` before resolving orgs or reading remote state. This guarantees no invalid environment tier ever reaches `pulumix.ReadRemoteStackOutputs`.

### Planned consolidation with `libs/components/core`

`libs/components/core/environment.go` currently enforces the same `dev`/`stage`/`prod`/`preview-<slug>` grammar for Pulumi component constructors (plus `shared` for `infra/shared`). When `libs/components/core` consolidates into `libs/openbase`, both provisioning and SDK querying will share this single environment module.

## References

- [OpenBase SDK Architecture](./index.md)
- [Client, Configuration, and Manifests](./client.md)
- [Projects](./projects.md)
- [Services and Gateway Auth](./services.md)
- [Kubernetes Clusters](./k8s.md)
- [`based` CLI Architecture](../based/index.md)
