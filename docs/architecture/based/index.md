---
title: based CLI (apps/based)
order: 6
---

# `based` CLI (`apps/based`) - software architecture

`apps/based` builds the `based` binary (and short `ob` symlink alias) as a thin Cobra presentation layer over `libs/openbase`. All backend discovery, manifest decoding, auth header resolution, HTTP probing, and platform Kubernetes inspection live in `libs/openbase`; `apps/based` owns only flag binding, `BasedContext`, terminal table/JSON formatting, and process signal handling.

```mermaid
flowchart LR
  User["Developer / CI"] --> Root["main.go\nRootCommand / NewRootCommand\n--backend, --org, --verbose"]
  Root --> Ctx["context.go\nBasedContext (*openbase.Client, Verbose)"]
  Ctx --> Projects["projects.go\nbased projects ls"]
  Ctx --> Lookup["lookup.go\nbased lookup [name]"]
  Ctx --> Service["service.go\nbased service (svc) ls | curl | proxy"]
  Ctx --> K8s["k8s.go\nbased k8s status | kubeconfig"]

  Projects --> SDK["libs/openbase (SDK Layer)"]
  Lookup --> SDK
  Service --> SDK
  K8s --> SDK
```

## Design boundaries

- **Read, inspect, probe, proxy only:** `based` never duplicates stack deployment orchestration (`pulumi up` / `pulumi destroy`) or imperative local `kind` / `kubectl apply` cluster bootstrapping.
- **`BasedContext` wiring:** `BasedContext` holds a single `*openbase.Client` (whose active `*openbase.Backend` carries `URL`, `Org`, `Logger`, and `HTTPClient`). Passing `--verbose` attaches a `slog.TextHandler` at debug level to `stderr` so every `osx` command and HTTP probe emits structured traces.
- **Modular command registration:** Each command group registers through a dedicated `new<Group>Command(*BasedContext)` constructor in `main.go` so additional commands (such as sandbox reaper subcommands) plug in cleanly without touching existing command files.

## References

- [OpenBase SDK Architecture](../openbase/index.md)
- [Using the `based` CLI](../../user-guide/cli.md)
