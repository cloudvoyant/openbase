<p align="left">
  <img src="docs/assets/logo.svg" alt="OpenBase logo" width="72" height="72" />
</p>

# OpenBase

[![Go Reference](https://pkg.go.dev/badge/github.com/cloudvoyant/openbase/libs/components.svg)](https://pkg.go.dev/github.com/cloudvoyant/openbase/libs/components)
[![GitHub tag](https://img.shields.io/github/v/tag/cloudvoyant/openbase)](https://github.com/cloudvoyant/openbase/tags)
[![CI](https://github.com/cloudvoyant/openbase/actions/workflows/on-merge.yml/badge.svg)](https://github.com/cloudvoyant/openbase/actions/workflows/on-merge.yml)
[![Docs](https://img.shields.io/badge/docs-cloudvoyant.github.io-blue)](https://cloudvoyant.github.io/openbase/)
[![License: Apache-2.0](https://img.shields.io/github/license/cloudvoyant/openbase)](LICENSE)

OpenBase is a Go Pulumi component library for multi-provider Infrastructure as Code (GCP, Vercel, Neon, and Kinde). It enforces strict interfaces that separate stateless and stateful resources, requires every resource to be branching-friendly for standard and preview environments (`dev`, `stage`, `prod`, `preview-<slug>`), and gives every stateful resource a well-defined lifecycle.

Long term, OpenBase aims to expand provider coverage and serve as a flexible, code-first platform engineering toolkit supporting custom resource abstractions and internal UIs for platform and service teams.

Learn more at our docs: [cloudvoyant.github.io/openbase](https://cloudvoyant.github.io/openbase/).

## Why OpenBase

- **Strict stateless vs. stateful interfaces** — Explicit `AccountResource`, `StatelessResource`, and `StatefulResource` contracts instead of ad-hoc IaC wiring.
- **Branchable by default** — Every component supports `dev`, `stage`, `prod`, and ephemeral `preview-<slug>` environments out of the box.
- **Safe stateful lifecycles** — Deletion protection on `prod` and `stage`, deterministic branching (`prod → stage`, `dev → preview-<slug>`), and clean teardown on preview close.
- **Unified multi-provider abstractions** — Consistent conventions for services, storage, databases, and identity across GCP, Vercel, Neon, and Kinde.

## Getting started

### Install the Go library

```sh
go get github.com/cloudvoyant/openbase/libs/components@latest
```

### Three-tier stack model

1. **Platform (`infra/platform/main.go`)** — Runs once per organization on stack `platform` to provision provider accounts (`gcp.NewAccount`, `vercel.NewAccount`, `neon.NewAccount`, `kinde.NewAccount`).
2. **Shared (`infra/shared/main.go`)** — Runs once per application repository on stack `shared`, reading account outputs via `openbase.LookupPlatform` to provision shared projects (`<pkg>.NewProject`).
3. **Environment (`infra/env/main.go`)** — Runs per stack (`dev`, `stage`, `prod`, `preview-<slug>`), reading project outputs via `openbase.LookupShared` to deploy compute, storage, databases, and OIDC bindings.

Read the [Introduction](docs/introduction.md), [Getting Started](docs/getting-started.md), and [User Guide](docs/user-guide/index.md) for the full design and complete program examples.

## Packages

| Package | Purpose |
| :--- | :--- |
| `apps/based` | `based` CLI entrypoint |
| `libs/components` | Core Pulumi component library (`core`, `gcp`, `vercel`, `neon`, `kinde`, `synthetic`) and cross-stack lookups (`LookupPlatform`, `LookupShared`) |
| `libs/goutils` | General Go helpers (`RunCommand`, Pulumi retry destroy) and provider HTTP clients |
| `libs/testutils` | Test fixture materialization and live sandbox credential checks |

All import paths are rooted under `github.com/cloudvoyant/openbase/`.

## Development

```sh
mise run install          # Install pinned Go, Pulumi, and golangci-lint tools
mise run generate:check   # Verify bridged Go SDKs have zero drift
mise run format:check     # Check Go formatting via golangci-lint
mise run lint             # Run golangci-lint across libs/components and e2e/components
mise run test             # Run fast offline WithMocks and synthetic tests
mise run docs             # Start the local Diffbook docs dev server
```

For live cloud end-to-end suites against dedicated OpenBase sandboxes (`mise run e2e:live`), see [e2e/README.md](e2e/README.md).

## Publishing and releases

`libs/components` publishes from the repository's `vX.Y.Z` Git tags via [Premise](premise.yaml):

- Include `[publish-rc]` in a PR commit message to tag a release candidate (`vX.Y.Z-rc.N`).
- Merge to `main` to tag and publish the next semantic version, and deploy updated docs to GitHub Pages.

## Documentation

- [Live documentation site](https://cloudvoyant.github.io/openbase/)
- [Introduction](docs/introduction.md)
- [Getting started](docs/getting-started.md)
- [Key concepts](docs/key-concepts.md)
- [User guide](docs/user-guide/index.md)
- [Software architecture](docs/architecture/index.md)
- [API reference](docs/api/index.md)
- [Roadmap](docs/roadmap.md)
- [End-to-end test suite](e2e/README.md)
