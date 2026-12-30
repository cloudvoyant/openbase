---
title: Client and Manifests
order: 1
---

# Client, Configuration, and Manifests: software architecture

## Overview

The client, configuration, and manifest modules inside `libs/openbase` (`client.go`, `config.go`, `manifest.go`) model an org-scoped OpenBase SDK `Client` connected to one Pulumi state backend. Multi-org or multi-backend callers simply instantiate one `*openbase.Client` per organization/backend, giving each tenant isolated configuration, credentials, structured logging, and HTTP transport. Project grouping and environment tier enforcement live in dedicated sibling modules ([Projects](./projects.md) and [Environments](./env.md)).

## Requirement

### Functional

- Infer default project names and optional backend URLs from repository Pulumi project metadata without requiring separate OpenBase config files.
- Scope each SDK client cleanly to one organization and state backend so callers invoke domain operations directly without managing nested backend handles.
- Resolve organization slugs automatically from remote stacks when not explicitly configured, and provide direct handles for the organization `Platform` stack and explicit raw `--stack` references.
- Decode `openbaseManifest` outputs, filter resources by kind and alias, and mask secret-like attributes unless callers explicitly opt into revealing secrets.

### Non-Functional

- Never modify global developer Pulumi CLI login state when querying a backend URL.
- Propagate caller-provided `*slog.Logger` and `*http.Client` uniformly across remote backend calls, OS commands, and HTTP probes so operations are auditable in CI and E2E runs.
- Keep multi-org and multi-tenant consumers isolated by construction (one `*Client` per org/backend) with zero shared mutable backend state.
- Never read or couple to Premise configuration files (`premise.yaml`).

## Design

### Components and Responsibilities

```mermaid
flowchart TD
    Client["openbase.Client (1 Client = 1 Org/Backend, Logger + HTTPClient)"] --> Config["config.go (ClientConfig, RepoConfig)"]
    Client --> Platform["Platform ({org}/platform/platform)"]
    Client --> Stack["Stack (explicit / shared ref)"]
    Client --> Manifest["manifest.go (Manifest, RedactAttributes)"]
    Client --> Pulumix["libs/goutils/pulumix"]
    Pulumix --> OSX["libs/goutils/osx"]
```

- `Client` (`client.go`) carries `BackendURL`, `Org`, `WorkDir`, `Logger`, `HTTPClient`, and `EnvLookup`, and exposes `Platform()`, `Project(name)`, `CurrentProject()`, `ListProjects(ctx)`, `Stack(rawRef)`, stack queries, and HTTP transport construction directly.
- `Platform` and `Stack` provide typed read handles over `<org>/platform/platform` and explicit stack references.
- `config.go` defines `ClientConfig`, discovers `RepoConfig` from `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, and `./Pulumi.yaml` up to the Git root, and formats canonical stack references.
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

#### Org-scoped Client, Platform, and Stack reads (`client.go`)

```go
client := openbase.NewClient(openbase.ClientConfig{
	BackendURL: os.Getenv("PULUMI_BACKEND_URL"),
	Org:        "cloudvoyant",
	WorkDir:    repoRoot,
	Logger:     logger,
	HTTPClient: httpClient,
})

// Need a second org or sandbox backend? Construct a separate Client.
sandbox := openbase.NewClient(openbase.ClientConfig{
	BackendURL: "gs://cloudvoyant-openbase-e2e-state",
	Org:        "cloudvoyant-e2e",
	Logger:     logger.With("org", "cloudvoyant-e2e"),
})

platOuts, err := client.Platform().Outputs(ctx)
accounts, err := client.Platform().Accounts(ctx)
providers, err := client.Platform().Providers(ctx)
rawOuts, err := client.Stack("cloudvoyant/difflab-io/dev").Outputs(ctx)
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
- [Services and Gateway Auth](./services.md)
- [Kubernetes Clusters](./k8s.md)
- [`based` CLI Architecture](../based/index.md)
- [Cross-Stack Lookups and Manifests](../scopes.md)
