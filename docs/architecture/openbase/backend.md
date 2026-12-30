---
title: Backends and Manifests
order: 1
---

# Backends, Multi-Tenancy, and Manifests

`libs/openbase` models each Pulumi state backend as an explicit `*openbase.Backend` registered on an `*openbase.Client`. This keeps single-backend usage simple while preparing for multiple backends and tenants without changing caller signatures.

```mermaid
sequenceDiagram
  participant Caller as "Caller (CLI / SDK Consumer)"
  participant Client as "openbase.Client"
  participant Backend as "openbase.Backend (tenant/url/org)"
  participant Pulumix as "pulumix (remote helpers)"
  participant State as "Remote Pulumi State Backend"

  Caller->>Client: Backend("primary") / DefaultBackend()
  Caller->>Backend: ResolveStackCoordinate(project, env, stack)
  Backend->>Pulumix: ListRemoteStacks(ctx, url, logger)
  Pulumix->>State: pulumi stack ls --all --json
  State-->>Backend: Remote stack list -> org + canonical ref
  Caller->>Backend: ReadStackOutputs(ctx, stackRef)
  Backend->>Pulumix: ReadRemoteStackOutputs(ctx, url, stackRef, logger)
  Pulumix->>State: pulumi stack output --json --show-secrets
  State-->>Backend: Raw outputs + parsed openbaseManifest
```

## Key invariants

- **Strict Premise decoupling:** `DiscoverRepoConfig` reads only `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml`, and `./Pulumi.yaml` up to the Git root. OpenBase never inspects `premise.yaml`.
- **Canonical stack coordinates:** `FormatStackRef` maps `platform` to `<org>/platform/platform`, `shared` to `<org>/<project>-shared/shared`, and environment tiers to `<org>/<project>/<env>`.
- **Safe secret redaction:** `RedactAttributes` masks attribute keys containing `secret`, `password`, `token`, `kubeconfig`, `privatekey`, `apikey`, `connectionstring`, `databaseurl`, or `dsn` with `<redacted>` unless `showSecrets` is true.
- **Ambiguity safety:** Platform cluster selection (`SelectClusterFromManifest`) fails fast with `ErrAmbiguousResource` whenever multiple `k8s-cluster` entries exist and neither an explicit alias nor `clusterId` is provided.
