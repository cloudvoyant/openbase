---
title: Using the based CLI
order: 11
---

# Using the `based` CLI

Every OpenBase Pulumi stack exports a structured `openbaseManifest` into your organization's shared state backend. The `based` CLI (`apps/based`, short alias `ob`) reads that shared backend directly so developers and CI pipelines can discover projects, inspect resources, probe protected services, proxy cluster-local workloads, and manage local `kind` clusters without extra configuration files.

```mermaid
flowchart LR
  CLI["based / ob CLI"] -->|"PULUMI_BACKEND_URL\n+ openbaseManifest"| Backend["Shared Pulumi State Backend\n(platform, shared, dev, stage, prod, preview-*)"]
  CLI -->|"based service curl / proxy"| Svc["Public, Authenticated, Internal, and Private Services\n(Envoy Gateway SecurityPolicy / kubectl port-forward)"]
  CLI -->|"based k8s up / status / down"| Kind["Local kind Cluster\n(Envoy Gateway + optional Calico / Knative / agent-sandbox)"]
```

## 1. Installation and backend resolution

Build from source or install a released version:

```sh
# From the OpenBase repo (outputs apps/based/dist/based and apps/based/dist/ob)
mise run //apps/based:build

# Or install directly via Go
go install github.com/cloudvoyant/openbase/apps/based@latest
```

`based` resolves backend and stack context automatically:

| Input | Resolution order |
| --- | --- |
| Backend URL | `--backend` flag -> `PULUMI_BACKEND_URL` -> `Pulumi.yaml` (`backend.url`) -> active `pulumi login` backend |
| Organization | `--org` flag -> detected from stacks in the backend -> `organization` |
| Project (`-p` / `--project`) | `--project` flag -> `infra/env/Pulumi.yaml` -> `infra/shared/Pulumi.yaml` (strips `-shared`) -> `./Pulumi.yaml` -> `premise.yaml` |
| Environment (`-e` / `--env`) | `--env` flag -> `OPENBASE_ENV` -> `platform` (when `--project platform`) -> current Git branch if `preview-*` -> `dev` |

Inside an application repo, omit `--project` to target the current repo automatically. From any directory outside a repo, pass `--project` and `--env` (or `--stack <org>/<project>/<stack>`) to inspect any stack in the shared backend.

## 2. Discover projects and stacks (`based projects ls`)

List every OpenBase project in the shared backend grouped with its active environments in tier order (`platform`, `shared`, `dev`, `stage`, `prod`, `preview-*`):

```sh
based projects ls
```

```text
PROJECT     STACKS
platform    platform
difflab-io  shared, dev, prod, preview-pr-42
premise-io  shared, dev, prod
```

Pass `--json` for CI scripts and automation:

```sh
based projects ls --json
```

## 3. Query `openbaseManifest` (`based lookup`)

`based lookup` is the CLI counterpart to `openbase.LookupPlatform`, `openbase.LookupShared`, and `openbase.LookupEnv`:

```sh
# Inspect all resources in an environment stack (secrets redacted by default)
based lookup --project difflab-io --env dev --json

# Query the shared stack for a Neon project
based lookup --project difflab-io --env shared --kind neon-project db

# Extract one raw attribute for shell/CI scripting
based lookup --project platform --kind k8s-cluster k8s --attr baseDomain

# Reveal redacted secrets explicitly when needed
based lookup --project platform --show-secrets --json
```

If multiple resources match `--kind` (for example `k8s-nonprod` and `k8s-prod` in a multi-cluster platform stack) and you omit the resource `<name>` when requesting `--attr`, `based lookup` fails fast with an ambiguity error listing the matching aliases—mirroring `core.ErrAmbiguousResource`.

## 4. Inspect, curl, and proxy services (`based service` / `ob svc`)

### List services and Gateway auth status

```sh
based service ls --project difflab-io --env preview-pr-42
```

```text
SERVICE   VISIBILITY     NAMESPACE                 GATEWAY AUTH        URL
grpc-api  authenticated  difflab-io-preview-pr-42  gateway-auth        https://grpc-pr-42.based.cloudvoyant.io
ops       internal       difflab-io-preview-pr-42  internal-protected  https://ops-pr-42.based.cloudvoyant.io
web       public         difflab-io-preview-pr-42  preview-protected   https://difflab-io-pr-42.based.cloudvoyant.io
worker    private        difflab-io-preview-pr-42  cluster-only        http://worker.difflab-io-preview-pr-42.svc.cluster.local
```

### Probe endpoints with automatic Gateway auth or `--unauth`

`based service curl` resolves the target URL and `protectionBypassSecret` from `openbaseManifest` (checking `OPENBASE_PROTECTION_BYPASS`, the stack's outputs, and the owning `k8s-cluster` in `platform`) and injects `x-openbase-protection-bypass` automatically:

```sh
# 1. Confirm Envoy Gateway blocks unauthenticated traffic on authenticated, internal, or preview-* routes
based service curl ops /api/healthz --project difflab-io --env preview-pr-42 --unauth
# HTTP/2 302 Found (or 401 Unauthorized when OIDC is not attached)
# location: https://staff-oidc.cloudvoyant.io/oauth2/auth?...

# 2. Send an authenticated request using the platform bypass secret
based service curl ops /api/healthz --project difflab-io --env preview-pr-42
# HTTP/2 200 OK
# {"status":"ok","service":"ops","env":"preview-pr-42"}

# 3. Authenticate with a Bearer JWT (e.g. VisibilityAuthenticated API or gRPC service)
ob svc curl grpc-api /api/healthz --project difflab-io --env dev --jwt "$ACCESS_TOKEN"

# 4. Send POST payloads with custom headers and print all response headers (-i)
based service curl web /api/webhook --project difflab-io --env preview-pr-42 \
  -X POST -H "Content-Type: application/json" -d '{"ping":true}' -i
```

`based service curl` rejects `VisibilityPrivate` services immediately and directs you to `based service proxy`.

### Proxy `internal`, `preview-*`, and `private` services onto `localhost`

Use `based service proxy` to open a local endpoint for browser testing, local frontends, or cross-repo debugging:

```sh
# Internal or protected preview-* service: starts a local reverse proxy injecting x-openbase-protection-bypass
based service proxy ops --project difflab-io --env preview-pr-42 --port 8080
# Proxying ops (internal) -> http://127.0.0.1:8080 (upstream: https://ops-pr-42.based.cloudvoyant.io, auth: x-openbase-protection-bypass)

# Private cluster-local service: wraps kubectl port-forward automatically using platform kubeconfig
based service proxy worker --project difflab-io --env preview-pr-42 --port 8081
# Forwarding private service worker (ns=difflab-io-preview-pr-42, svc=worker-direct) -> http://127.0.0.1:8081
```

### Cross-repo live service testing example

When working in `difflab-io` against a live `premise-io` service in the same shared backend:

```sh
# Inspect premise-io services from inside the difflab-io repository
based service ls --project premise-io --env dev

# Proxy premise-api onto localhost:9000 so a local difflab-web dev server can talk to it
based service proxy premise-api --project premise-io --env dev --port 9000

# Or target a colleague's coordinated PR preview stack
based service curl premise-api /healthz --project premise-io --env preview-pr-99
```

When probing a local `kind` cluster whose `*.openbase.local` domains do not exist in public DNS, pass `--gateway-addr 127.0.0.1:<port>` (or export `OPENBASE_GATEWAY_ADDR=127.0.0.1:<port>`) to dial the port-forwarded Envoy Gateway while preserving the service `Host` header.

## 5. Manage local and platform Kubernetes clusters (`based k8s`)

Spin up a local `kind` cluster pre-wired with Envoy Gateway (`GatewayClass: eg` and `openbase-gateway` namespace) on any laptop or CI runner:

```sh
# Fast local cluster with Envoy Gateway
based k8s up

# Full OpenBase parity: Calico NetworkPolicy + Envoy Gateway + Knative Serving + agent-sandbox
based k8s up --all

# Check cluster nodes, GatewayClass acceptance, Gateways, and add-on controller readiness
based k8s status --local
based k8s status --platform

# Export kubeconfig to stdout or a 0600 file
based k8s kubeconfig --local --write /tmp/openbase-local.kubeconfig
based k8s kubeconfig --platform --cluster k8s --write /tmp/openbase-platform.kubeconfig

# Delete the local kind cluster when finished
based k8s down
```

## Related guides

- [Deploying on Kubernetes](./kubernetes.md) — Provision `k8s.Cluster`, `k8s.Service`, and `k8s.SandboxPool`.
- [Component Lookups](./component-lookups.md) — Understand `openbaseManifest`, `LookupPlatform`, `LookupShared`, and `LookupEnv`.
- [Testing OpenBase Components](./testing-components.md) — Combine `based k8s` and `based service` with offline and live E2E suites.
