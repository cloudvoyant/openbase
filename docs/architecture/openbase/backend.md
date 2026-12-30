---
title: Backends and Manifests
order: 1
---

# Backends, Multi-Tenancy, and Manifests: software architecture

## Overview

The configuration, backend, and manifest modules inside `libs/openbase` (`config.go`, `backend.go`, `manifest.go`) model how OpenBase discovers repository defaults, addresses one or more Pulumi state backends across tenants, exposes top-level `Platform` and explicit `Stack` handles, and decodes `openbaseManifest` stack outputs with safe secret redaction. Project grouping and environment tier enforcement live in dedicated sibling modules ([Projects](./projects.md) and [Environments](./env.md)).

## Requirement

### Functional

- Infer default project names and optional backend URLs from repository Pulumi project metadata without requiring separate OpenBase config files.
- Support addressing multiple named Pulumi state backends and tenants from one SDK client while keeping single-backend usage minimal.
- Resolve organization slugs automatically from remote stacks when not explicitly configured, and provide direct handles for the organization `Platform` stack and explicit raw `--stack` references.
- Decode `openbaseManifest` outputs, filter resources by kind and alias, and mask secret-like attributes unless callers explicitly opt into revealing secrets.

### Non-Functional

- Never modify global developer Pulumi CLI login state when querying a backend URL.
- Propagate caller-provided `*slog.Logger` and `*http.Client` uniformly across registered backends so remote queries and probes are auditable in CI and E2E runs.
- Never read or couple to Premise configuration files (`premise.yaml`).

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Client["openbase.Client (Logger + HTTPClient)"] -->|"named / default"| Backend["openbase.Backend"]
    Backend --> Config["config.go (RepoConfig, BackendConfig)"]
    Backend --> Platform["Platform ({org}/platform/platform)"]
    Backend --> Stack["Stack (explicit / shared ref)"]
    Backend --> Manifest["manifest.go (Manifest, RedactAttributes)"]
    Backend --> Pulumix["libs/goutils/pulumix"]
    Pulumix --> OSX["libs/goutils/osx"]
```

- `Client` stores the map of named `*Backend` handles, default backend name, shared `*slog.Logger`, and shared `*http.Client`.
- `Backend` carries `Name`, `Tenant`, `URL`, `Org`, `WorkDir`, `Logger`, and `HTTPClient`, and coordinates remote stack listing, stack output reading, org inference, and HTTP transport construction.
- `Platform` and `Stack` provide typed read handles over `<org>/platform/platform` and explicit stack references.
- `config.go` discovers `RepoConfig` from `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, and `./Pulumi.yaml` up to the Git root and formats canonical stack references.
- `manifest.go` decodes `openbaseManifest` into `Manifest` / `ManifestResource`, filters via `FilterManifestResources`, and masks sensitive keys via `RedactAttributes`.

### Interfaces and Contracts

#### Repository config and stack references (`config.go`)

```go
repo := openbase.DiscoverRepoConfig("/path/to/repo")

// "difflab-io-shared" -> "difflab-io"
project := openbase.CanonicalProject(repo.Project)

// -> "cloudvoyant/platform/platform"
platRef := openbase.FormatStackRef("cloudvoyant", "platform", "platform")
// -> "cloudvoyant/difflab-io-shared/shared"
sharedRef := openbase.FormatStackRef("cloudvoyant", project, "shared")
// -> "cloudvoyant/difflab-io/preview-pr-42"
envRef := openbase.FormatStackRef("cloudvoyant", project, "preview-pr-42")
```

#### Multi-backend Client, Platform, and Stack reads (`backend.go`)

```go
client := openbase.NewClient(
	openbase.BackendConfig{Name: "primary", Tenant: "cloudvoyant", URL: backendURL},
	repoRoot,
	openbase.WithLogger(logger),
	openbase.WithHTTPClient(httpClient),
	openbase.WithBackend(openbase.BackendConfig{Name: "sandbox", Tenant: "e2e", URL: sandboxURL}),
)

b := client.DefaultBackend()
platOuts, err := b.Platform().Outputs(ctx)
rawOuts, err := b.Stack("cloudvoyant/difflab-io/dev").Outputs(ctx)
```

#### Manifest decoding and redaction (`manifest.go`)

```go
manifest := openbase.ParseManifest(platOuts.Raw[openbase.ManifestOutputKey])
matches := openbase.FilterManifestResources(manifest, "k8s-cluster", "")

// Masks secret-like keys with "<redacted>" unless showSecrets is true.
redacted := openbase.RedactAttributes(matches[0].Attributes, false)
```

## Implementation

### Strict Premise decoupling

`DiscoverRepoConfig` inspects only `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, and `./Pulumi.yaml` while walking up to the repository root (`.git`). OpenBase code never reads `premise.yaml` or depends on Premise abstractions.

### Secret redaction heuristics

`IsSecretAttrKey` flags attribute keys containing `secret`, `password`, `token`, `kubeconfig`, `privatekey`, `apikey`, `connectionstring`, `databaseurl`, or `dsn` (case-insensitive). Callers reading a specific `--attr` or setting `showSecrets: true` receive the raw value directly.

## References

- [OpenBase SDK Architecture](./index.md)
- [Projects](./projects.md)
- [Environments](./env.md)
- [Services, Gateway Auth, and Proxying](./services.md)
- [`based` CLI Architecture](../based/index.md)
- [Cross-Stack Lookups and Manifests](../scopes.md)
