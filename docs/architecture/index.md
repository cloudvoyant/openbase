---
title: Architecture
order: 5
---

# OpenBase - software architecture

## Overview

OpenBase (`github.com/cloudvoyant/openbase/libs/components`) is a Go Pulumi component library across Google Cloud Platform, Vercel, Neon, and Kinde. Every component follows the standard Pulumi Go constructor convention `New<Resource>(ctx, name, &<Resource>Args{...}, opts...) (*<Resource>, error)` across three Premise root programs: organization foundations in `infra/platform`, shared project assets in `infra/shared`, and per-stack deployments in `infra/env`. It does not generate multi-language SDKs, run SQL migrations inside Pulumi state, or target AWS, Azure, or Kubernetes.

## Requirement

### Functional

- Provision organization cloud foundations once per organization and share their outputs across repositories through `openbase.LookupPlatform`.
- Provision shared project assets once per repository (`shared`) and deploy isolated application stacks across `dev`, `stage`, `prod`, and `preview-<slug>` through `openbase.LookupShared` and cross-project `openbase.LookupEnv`.
- Configure stateful data lineage uniformly with `core.BranchConfig` (`neon.Database` defaults to CoW `stage <- prod` and `preview-* <- dev`; object stores default to eager `preview-* <- dev` seeding).
- Grant least-privilege IAM and OIDC permissions and wire default runtime `Env`/`Secrets` bindings through `Links` (`core.LinkDescriptor.Bindings`), with explicit caller `Env` and `Secrets` always overriding defaults.
- Expose compute services through one shared `core.ServiceResource` and 4-tier `core.Visibility` (`public` | `authenticated` | `internal` | `private`) contract.

### Non-Functional

- Reject invalid environment names and invalid branch sources during `pulumi preview` before cloud state changes.
- Protect `prod` and `stage` stateful data against accidental deletion while tearing down `preview-<slug>` stacks cleanly on branch close.
- Authenticate across clouds through short-lived OIDC federation (`core.IdentityBroker`) without static service-account keys or cross-provider SDK imports.
- Run offline unit tests in under five seconds without cloud credentials or network access.

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    subgraph Tier1["Tier 1: Organization Platform (infra/platform once per org)"]
        GCPAcc["gcp.NewAccount + NewCloudLoadBalancer"]
        VerAcc["vercel.NewAccount"]
        NeonAcc["neon.NewAccount"]
        KindeAcc["kinde.NewAccount"]
    end

    subgraph Tier2["Tier 2: Application Project (infra/shared per repo)"]
        GCPProj["gcp.NewProject"]
        VerProj["vercel.NewProject"]
        NeonProj["neon.NewProject"]
        KindeProj["kinde.NewProject"]
    end

    subgraph Tier3["Tier 3: Environment Stack (infra/env per dev, stage, prod, preview-*)"]
        CR["gcp.NewCloudRunService"]
        Bkt["gcp.NewBucket"]
        Web["vercel.NewWebApp"]
        Blob["vercel.NewBlobStore"]
        DB["neon.NewDatabase"]
        OIDC["kinde.NewOidcApp"]
    end

    Tier1 -->|"openbase.LookupPlatform + <pkg>.LookupAccount"| Tier2
    Tier2 -->|"openbase.LookupShared + <pkg>.LookupProject"| Tier3
```

- `libs/openbase` (`package openbase`) is the CLI-independent OpenBase SDK layer owning repository config discovery (`config.go`), multi-backend/multi-tenant Pulumi state backends (`backend.go`), canonical environment enforcement (`env.go`), `openbaseManifest` parsing and secret redaction (`manifest.go`), project handles and grouping (`projects.go`), service probing/proxying (`services.go`), and platform Kubernetes inspection (`k8s.go`).
- `apps/based` (`based` / `ob` CLI) provides thin Cobra CLI wiring (`BasedContext`) over `libs/openbase` for `projects ls`, `lookup`, `service ls/curl/proxy`, and read-only `k8s status/kubeconfig`.
- `libs/goutils` (`osx`, `pulumix`, and general Go helpers) provides shared OS process execution with optional `slog` tracing and single-file generic Pulumi SDK/remote-backend extensions.
- `libs/components` (`package components`) implements `LookupPlatform`, `LookupShared`, `LookupEnv` (`WithEnv`, `WithStackRef`), and `SupportedEnvironments`.
- `libs/components/core` owns tier contracts (`AccountResource`, `StatelessResource`, `StatefulResource`, `ServiceResource`), `Visibility`, `BranchConfig` / `SeedLimits`, naming bounds, `openbase.io/*` tags, domain formatting, `ScopeRef` manifests (`ManifestAttr`, `ResolveParentAttr`), `RecordStackExports`, `IdentityBroker`, and `Links` (`LinkBindings`, `ResolveLinks`, `MergeLinkBindings`).
- `libs/components/gcp`, `vercel`, `neon`, and `kinde` implement `NewAccount`, `LookupAccount`, `NewProject`, `LookupProject`, and environment product constructors over upstream or bridged Pulumi providers.
- `libs/components/synthetic` supplies deterministic offline doubles (`NewService` and `NewStorage`) for unit tests.

### Data and Control Flow

```mermaid
sequenceDiagram
    participant Org as "Org infra/platform"
    participant Shared as "App infra/shared"
    participant Env as "App infra/env (preview-pr-42)"
    participant State as "Shared Pulumi State Backend"
    participant Cloud as "GCP / Vercel / Neon / Kinde"

    Org->>Cloud: 1. Create WIF pool, wildcard LB, team defaults, Kinde environments
    Org-->>State: 2. Export org outputs + openbaseManifest
    Shared->>State: 3. Read openbase.LookupPlatform(ctx)
    Shared->>Cloud: 4. Create Artifact Registry, Vercel Project, Neon Project, Kinde Apps
    Shared-->>State: 5. Export project outputs + openbaseManifest (<project>-shared/shared)
    Env->>State: 6. Read openbase.LookupShared(ctx) + dev parent stack
    Env->>Cloud: 7. Create CoW Neon branch, storage overlay, and compute deployment
```

An organization deploys `infra/platform` once into its shared Pulumi backend bucket and exports identity and domain roots. Each repository deploys `infra/shared` once and exports application identifiers and `openbaseManifest`. Each `dev`, `stage`, `prod`, or `preview-<slug>` stack runs `infra/env`, branches stateful data automatically, grants IAM access through `Links`, and binds explicit `Env` and `Secrets` from typed resource outputs.

### Interfaces and Contracts

| Tier | Go Interface | Constructor Pattern | Canonical Name | Allowed Stacks |
| :--- | :--- | :--- | :--- | :--- |
| Organization Account | `core.AccountResource` | `<pkg>.NewAccount(ctx, name, &<pkg>.AccountArgs{...}, opts...)` | `<org>-<name>` | `platform` (`infra/platform`) |
| Shared Resource | `core.StatelessResource` / `core.StatefulResource` | `<pkg>.NewProject(ctx, name, &<pkg>.ProjectArgs{Account: ...}, opts...)` | `<project>-<name>` | `shared` (`infra/shared`) |
| Environment Resource | `core.StatelessResource` / `core.StatefulResource` | `<pkg>.New<Resource>(ctx, name, &<pkg>.<Resource>Args{Project: ...}, opts...)` | `<project>-<env>-<name>` | `dev`, `stage`, `prod`, `preview-<slug>` (`infra/env`) |

## Implementation

### Provider bindings

`gcp` and `vercel` import `github.com/pulumi/pulumi-gcp/sdk/v9` and `github.com/pulumiverse/pulumi-vercel/sdk/v5` independently, with zero `pulumi-gcp` imports inside `vercel`. `neon` (`neondatabase/neon`) and `kinde` (`kinde-oss/kinde`) import internal generated Go SDK packages in `libs/internal/pulumi-neon-go-sdk` and `libs/internal/pulumi-kinde-go-sdk`. Run `mise run generate:check` in CI to make sure that generated bindings have zero drift.

### Shared vs environment naming

Every non-account component satisfies `core.Resource` (`StatelessResource` or `StatefulResource`). When `Environment` is `dev`, `stage`, `prod`, or `preview-<slug>`, `core.CanonicalName` formats `<project>-<env>-<name>`. When `Environment` is `shared`, `core.CanonicalName` omits `env` and formats `<project>-<name>` so shared Artifact Registry repositories, Neon projects, and project load balancers stay concise.

## References

- [User Guide](../user-guide/index.md)
- [OpenBase SDK (`libs/openbase`)](./openbase/index.md)
- [`based` CLI (`apps/based`)](./based/index.md)
- [Cross-Stack Lookups and Manifests](./scopes.md)
- [Core Resources and Account Contracts](./resources.md)
- [Resource Links and Identity Federation](./links.md)
- [GCP Provider](./providers/gcp/index.md)
- [Vercel Provider](./providers/vercel/index.md)
- [Neon Provider](./providers/neon/index.md)
- [Kinde Provider](./providers/kinde/index.md)
