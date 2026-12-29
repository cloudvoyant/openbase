---
title: Resource Links and Identity Federation
order: 3
---

# Resource links and identity federation - software architecture

## Overview

OpenBase `Links` (`Links: []core.Resource{...}`) connects compute services (`gcp.CloudRunService`, `vercel.WebApp`, `synthetic.Service`, and custom stateless consumers) to upstream resources within the same stack, from `infra/shared`, or across project boundaries via `openbase.LookupEnv`. A single link declaration wires both least-privilege access grants (`GrantAccess`) and default runtime environment variables and secrets (`LinkBindings`), while translating cross-cloud OIDC workload identities through `core.IdentityBroker` without static credentials.

## Requirement

### Functional

- Wire least-privilege access permissions and standard runtime environment/secret bindings from one `Links` declaration on a compute service.
- Resolve cross-cloud workload identities once per consumer through `core.IdentityBroker` so services on one cloud authenticate to resources on another cloud using short-lived OIDC federation.
- Disambiguate multiple linked resources of the same kind deterministically without silent key overwrites, and fail fast during `pulumi preview` when two linked resources collide on the same name and binding key.
- Guarantee explicit caller `Env` and `Secrets` entries always take precedence over linked defaults, and prevent any key from appearing in both plain `Env` and `Secrets`.
- Support linking resources across stack boundaries through typed `<pkg>.Lookup<Resource>(scope, name)` handles backed by `openbaseManifest`.

### Non-Functional

- Keep `libs/components/core` and every provider package decoupled from unrelated cloud SDKs (`vercel` imports zero `pulumi-gcp` packages).
- Keep secret bindings (`DATABASE_URL`, `DIRECT_URL`, `BLOB_READ_WRITE_TOKEN`, `OIDC_CLIENT_SECRET`) encrypted as Pulumi secret outputs throughout resolution and merge.
- Resolve every `IdentityBroker` at most once per consumer resource so linking multiple upstream resources on the same target cloud shares one federated principal.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    Consumer["Consumer Service\n(CloudRunService / WebApp)"] -->|"Subject + Brokers + Links"| Resolve["core.ResolveLinks"]
    Resolve -->|"1. ResolvePrincipal once per cloud"| Broker["core.IdentityBroker\n(e.g. gcp.WIFBroker)"]
    Broker -->|"Principals[provider]"| Grant["2. desc.GrantAccess\n(IAM / Invoker bindings)"]
    Resolve -->|"3. desc.Bindings"| Defaults["core.LinkBindings\n(Env + Secrets)"]
    Defaults -->|"4. core.MergeLinkBindings"| Merge["Caller Env / Secrets\n(always win on conflict)"]
    Merge --> Runtime["Container / Deployment\nEnv & Secret Mounts"]
```

- `libs/components/core/links.go` owns `Subject`, `PrincipalGrant`, `IdentityBroker`, `LinkGrantContext`, `LinkBindings`, `LinkDescriptor`, `LinkResolution`, `ResolveLinks`, `MergeLinkBindings`, `EnvVarPrefix`, `PeerServiceBindings`, and `ErrDuplicateLinkBinding`.
- `libs/components/core/scope.go` owns `ScopeRef`, `ManifestAttr`, `RemoteResource`, `RegisterRemoteGrantHandler`, and `RecordStackExports` so cross-stack lookups resolve from `openbaseManifest`.
- Provider packages (`gcp`, `vercel`, `neon`, `kinde`, `synthetic`) publish `LinkDescriptor` via `res.PublishLink(ctx, desc)` and expose typed `<pkg>.Lookup<Resource>(scope, name)` handles implementing `core.Resource`.

### Data and Control Flow

```mermaid
sequenceDiagram
    participant Consumer as "Compute Service (e.g. vercel.WebApp)"
    participant Resolver as "core.ResolveLinks"
    participant Broker as "gcp.WIFBroker"
    participant Producer as "Linked Resource (e.g. gcp.Bucket / neon.Database)"

    Consumer->>Resolver: 1. ResolveLinks(LinkGrantContext{Subject, Brokers}, Links)
    Resolver->>Broker: 2. ResolvePrincipal(ctx, consumerMeta, Subject)
    Broker-->>Resolver: 3. PrincipalGrant{Provider: "gcp", Member: "serviceAccount:..."}
    loop For each resource in Links
        Resolver->>Producer: 4. desc.GrantAccess(grantCtx with Principals)
        Resolver->>Producer: 5. desc.Bindings(grantCtx)
        Resolver->>Resolver: 6. Disambiguate colliding keys via EnvVarPrefix(name)
    end
    Resolver-->>Consumer: 7. LinkResolution{Principals, Bindings}
    Consumer->>Consumer: 8. MergeLinkBindings(Bindings, callerEnv, callerSecrets)
```

1. **Identity brokering:** Each `IdentityBroker` runs once per consumer to translate external OIDC claims (`Subject`) into a target-cloud IAM member stored in `LinkGrantContext.Principals[provider]`.
2. **Access grants:** `ResolveLinks` executes `GrantAccess` on every linked resource (or invokes a registered remote grant handler for untyped `ScopeRef.Resource(...)` handles).
3. **Runtime binding collection:** `ResolveLinks` invokes `Bindings` in slice order and merges `Env` and `Secrets` maps with deterministic collision handling.
4. **Caller overlay:** Consumers pass the resolved `LinkBindings` into `core.MergeLinkBindings(resolved.Bindings, args.Env, args.Secrets)` so explicit caller entries always win.

### Interfaces and Contracts

```go
type LinkBindings struct {
	Env     map[string]pulumi.StringOutput
	Secrets map[string]pulumi.StringOutput
}

type LinkDescriptor struct {
	Name         string
	Kind         string
	Attributes   map[string]pulumi.StringOutput
	StackExports map[string]pulumi.Input
	GrantAccess  func(LinkGrantContext) error
	Bindings     func(LinkGrantContext) (LinkBindings, error)
}

func ResolveLinks(grantCtx LinkGrantContext, links []Resource) (LinkResolution, error)
func MergeLinkBindings(bindings LinkBindings, callerEnv, callerSecrets map[string]pulumi.StringInput) (plain, secrets map[string]pulumi.StringOutput)
```

#### Default `LinkBindings` and `GrantAccess` matrix

| Resource (`Kind`) | Default `Env` bindings | Default `Secrets` bindings | `GrantAccess` effect |
| :--- | :--- | :--- | :--- |
| `neon.Database` (`neon-database`) | — | `DATABASE_URL`, `DIRECT_URL` | None (connection-string auth) |
| `gcp.Bucket` (`gcp-bucket`) | `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, `GCP_PROJECT_ID`\* | — | `roles/storage.objectAdmin` to `Principals["gcp"]` |
| `vercel.BlobStore` (`vercel-blob`) | `BLOB_BASE_URL` | `BLOB_READ_WRITE_TOKEN` | Vercel project store connection |
| `kinde.OidcApp` (`kinde-oidc-app`) | `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URL` | `OIDC_CLIENT_SECRET` | None |
| Peer `ServiceResource` (`premise-api`) | `PREMISE_API_URL` (`<UPPER_NAME>_URL`) | — | `roles/run.invoker` on internal/private Cloud Run services |
| `synthetic.Storage` (`synthetic-storage`) | `STORAGE_BUCKET`, `STORAGE_FALLBACK_BUCKET` (when branched) | — | Appends consumer to `GrantedConsumers` |

\*`GCP_PROJECT_ID` is emitted when the bucket has a configured `GCPProject`.

#### `Links` vs. `BranchConfig` boundary

| Mechanism | Scope | Responsibility |
| :--- | :--- | :--- |
| `Links` (`[]core.Resource`) | Same stack, `shared`, or cross-project `LookupEnv` | Access grants (`GrantAccess`) and runtime `Env`/`Secrets` bindings (`LinkBindings`). |
| `Branch` (`*core.BranchConfig`) | Cross-environment (`prod -> stage`, `dev -> preview-*`) | Stateful data lineage (CoW database branching or eager storage seeding). |

## Implementation

### Collision resolution and caller precedence

- **First-resource canonical claim:** When multiple linked resources emit the same key (for example two `neon.Database` instances named `"db"` and `"analytics"`), the first resource in `Links` claims the unprefixed key (`DATABASE_URL`, `DIRECT_URL`).
- **Automatic name prefixing:** Subsequent resources colliding on an existing key receive `<EnvVarPrefix(name)>_<KEY>` (`ANALYTICS_DATABASE_URL`, `ANALYTICS_DIRECT_URL`), where `EnvVarPrefix` uppercases ASCII letters/digits and normalizes non-alphanumeric separators to `_`.
- **Duplicate collision guardrail:** Linking two resources whose normalized names also collide on the same key returns `core.ErrDuplicateLinkBinding` during `pulumi preview`.
- **Cross-visibility override:** In `core.MergeLinkBindings`, a caller `Env` entry overwrites any linked `Env` key and deletes any linked `Secrets` key of the same name; a caller `Secrets` entry overwrites any linked `Secrets` key and deletes any linked `Env` key of the same name.

### Cross-cloud OIDC federation (`IdentityBroker`)

`gcp.Account` registers external OIDC issuers (such as `vercel.Account` or `core.GitHubActionsOIDC`) on its Workload Identity Pool in `infra/platform`. Downstream consumers on another cloud pass `gcpAcc.WIFBroker("vercel")` in `Brokers` alongside GCP targets in `Links`. `ResolveLinks` calls `WIFBroker.ResolvePrincipal` once to mint a bounded federated GCP service account bound to the consumer's OIDC claims, then supplies that single service account to every linked GCP resource's `GrantAccess` hook.

### Cross-stack typed `Lookup<Resource>` handles

Cross-stack linking avoids global mutable binding registries by exposing typed ref structs (`gcp.LookupBucket`, `gcp.LookupCloudRunService`, `vercel.LookupWebApp`, `vercel.LookupBlobStore`, `neon.LookupDatabase`, `kinde.LookupOidcApp`, `synthetic.LookupService`). Each handle reads its attributes from `scope.ManifestAttr(...)` on `openbase.LookupShared` or `openbase.LookupEnv` and implements `core.Resource` directly (`GrantAccess` + `Bindings`). Untyped custom resources continue to work via `scope.Resource(name)` and `core.NewCustomStateless` / `core.NewCustomStateful`.

## References

- [OpenBase Architecture Overview](./index.md)
- [Core Resources and Account Contracts](./resources.md)
- [Cross-Stack Lookups and Manifests](./scopes.md)
- [Component Lookups Guide](../user-guide/component-lookups.md)
- [Defining Stateless Resources](../user-guide/stateless-resources.md)
