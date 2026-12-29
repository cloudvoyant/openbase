# based (`ob`)

The OpenBase command-line interface for shared-backend discovery, `openbaseManifest` lookups, authenticated service probing and proxying, and local `kind` Kubernetes clusters.

`based` reads `PULUMI_BACKEND_URL` (or your logged-in Pulumi backend / `Pulumi.yaml`) and `openbaseManifest` stack outputs directly, so developers and CI jobs can inspect and reach `public`, `authenticated`, `internal`, and `private` services across repositories without extra config files.

## Install

```sh
# Build locally from the OpenBase workspace (creates dist/based and dist/ob)
mise run //apps/based:build

# Or install a released binary
go install github.com/cloudvoyant/openbase/apps/based@latest
```

The workspace build task creates both `dist/based` and the short `dist/ob` symlink alias.

## Backend and context resolution

- **Backend URL:** Resolved in order from `--backend`, `PULUMI_BACKEND_URL`, `Pulumi.yaml` (`backend.url`), or the currently logged-in Pulumi backend.
- **Organization:** Resolved from `--org`, auto-detected from stacks in the backend, or defaults to `organization` for self-hosted `file://`/`gs://` backends.
- **Project (`--project` / `-p`):** Inside an application repository, `based` walks upward and reads `infra/env/Pulumi.yaml`, `infra/shared/Pulumi.yaml` (stripping `-shared`), `Pulumi.yaml`, or `premise.yaml`. Outside a repository, pass `--project <name>`.
- **Environment (`--env` / `-e`):** Uses `--env`, `OPENBASE_ENV`, `"platform"` when `--project platform`, the active Git branch if it starts with `preview-`, or defaults to `dev`.

## Commands

### `based projects ls`

List all OpenBase projects and active environment stacks in the shared Pulumi backend:

```sh
based projects ls
based projects ls --json
```

### `based lookup`

CLI counterpart to `openbase.LookupPlatform`, `openbase.LookupShared`, and `openbase.LookupEnv` over `openbaseManifest`:

```sh
based lookup --project difflab-io --env dev --json
based lookup --project platform --kind k8s-cluster k8s --attr baseDomain
based lookup --project difflab-io --env shared --kind neon-project db
based lookup --project platform --show-secrets --json
```

Secret-like attributes (`kubeconfig`, `*secret*`, `*password*`, `*token*`, `connectionString`) are masked as `<redacted>` in broad table and JSON listings unless `--show-secrets` is passed or a single attribute is requested explicitly via `--attr`.

### `based service` (`svc` alias)

Inspect, curl, and proxy deployed OpenBase services:

```sh
# List services with visibility, namespace, Gateway auth status, and URL
based service ls --project difflab-io --env preview-pr-42

# Verify Envoy Gateway blocks unauthenticated traffic on authenticated, internal, or preview-* routes
based service curl ops /healthz --project difflab-io --env preview-pr-42 --unauth

# Send an authenticated request (auto-injects x-openbase-protection-bypass from openbaseManifest)
based service curl ops /healthz --project difflab-io --env preview-pr-42

# Authenticate with a Bearer JWT (e.g. VisibilityAuthenticated API or gRPC service)
ob svc curl grpc-api /healthz --project difflab-io --env dev --jwt "$TOKEN"

# Expose an internal or preview-protected service on localhost (auto-injects bypass header)
based service proxy ops --project difflab-io --env preview-pr-42 --port 8080

# Expose a private cluster-local service on localhost via kubectl port-forward
based service proxy worker --project difflab-io --env preview-pr-42 --port 8081
```

When targeting a local `kind` cluster whose `*.openbase.local` hostname is not in public DNS, pass `--gateway-addr 127.0.0.1:<port>` (or set `OPENBASE_GATEWAY_ADDR`) so `curl` and `proxy` dial the port-forwarded Envoy Gateway while preserving the `Host` header.

### `based k8s`

Manage disposable local `kind` clusters pre-wired with Envoy Gateway and inspect local or platform clusters:

```sh
# Start a local kind cluster with Envoy Gateway (GatewayClass: eg)
based k8s up

# Start with Calico CNI, Knative Serving, and agent-sandbox enabled
based k8s up --all

# Check node, GatewayClass, Gateway, and controller readiness
based k8s status --local
based k8s status --platform

# Export kubeconfig from local kind or platform openbaseManifest
based k8s kubeconfig --local --write /tmp/local.kubeconfig
based k8s kubeconfig --platform --write /tmp/platform.kubeconfig

# Tear down the local kind cluster
based k8s down
```

## Develop

```sh
mise run //apps/based:build
mise run //apps/based:test
mise run format:check
mise run lint
```

Formatting and lint tasks use the workspace's root `.golangci.yml`.
