# Repository Guidance

## Hard Rules

- Prefer the repository Mise tasks in [mise.toml](./mise.toml), [libs/components/mise.toml](./libs/components/mise.toml), and [e2e/components/mise.toml](./e2e/components/mise.toml).
- Manage monorepo projects and Go Git-tag releases through [premise.yaml](./premise.yaml).
- Keep `libs/components` as a pure Go library inside the single root [go.mod](./go.mod) with `GOWORK=off`, no nested `go.mod` files, and no committed local `replace` directives.
- Refresh Terraform-bridged Go bindings with `mise run generate` and make sure that `mise run generate:check` reports zero drift ([libs/internal/pulumi-neon-go-sdk/mise.toml](./libs/internal/pulumi-neon-go-sdk/mise.toml), [libs/internal/pulumi-kinde-go-sdk/mise.toml](./libs/internal/pulumi-kinde-go-sdk/mise.toml)).
- Run live cloud end-to-end tests only against dedicated OpenBase cloud sandboxes (`cloudvoyant-openbase` on GCP and isolated `openbase-e2e-*` resources on Vercel, Neon, and Kinde). Never use or mutate `neokit` projects.

## Documentation

- Keep public `docs/` free of internal batch or wave planning terminology and avoid touching `docs/roadmap.md` unless product roadmap horizons actually change.

## Organization

### Repository layout

- Place CLI-independent OpenBase SDK primitives in `libs/openbase` split by domain entity (`config.go`, `client.go`, `env.go`, `manifest.go`, `projects.go`, `services.go`, `k8s.go`), scoping one `*openbase.Client` per organization/backend with injectable `*slog.Logger` and `*http.Client` and enforcing `Platform > Project > Shared/Env` scopes; keep `apps/based` thin with `BasedContext` CLI wiring only.
- Place cross-stack lookup helpers (`LookupPlatform`, `LookupShared`, and `LookupEnv`) in the root `libs/components` package, shared lifecycle contracts in `libs/components/core` ([Proposed] consolidate `libs/components/core` into `libs/openbase` in a dedicated follow-up), provider packages in `libs/components/{openbase,gcp,vercel,neon,kinde,synthetic}`, flat general Go helpers in `libs/goutils`, OS/process extensions with optional `*slog.Logger` tracing in `libs/goutils/osx`, single-file generic Pulumi SDK/remote-backend extensions (`ListRemoteStacks`, `ReadRemoteStackOutputs`, etc.) in `libs/goutils/pulumix`, and flat test-only helpers in `libs/testutils`. See [docs/architecture/index.md](./docs/architecture/index.md).
- Keep OpenBase libraries and `apps/based` decoupled from Premise: never read `premise.yaml` or depend on Premise-specific config inside OpenBase code.
- Keep `libs/goutils/pulumix` as a single file (`pulumix.go`) with pure generic Pulumi extensions only (never couple `pulumix` to CLI abstractions or command-runner mocks, and name remote-backend operations `ListRemote*` / `ReadRemote*`).
- Do not mock `libs/goutils/osx` in integration tests; run real processes against temporary local backends and use injectable `*slog.Logger` for E2E verifiability.
- Maintain architecture docs under `docs/architecture/openbase/` and `docs/architecture/based/` alongside `docs/architecture/index.md` using the Difflab `software-architecture-design.md` template structure.
- Keep top-level `e2e/` organized by target suite, with component end-to-end suites and consumer fixtures under [e2e/components](./e2e/README.md).
- Keep `apps/based` focused on end-user platform CLI commands; keep repo-internal E2E and maintenance tasks as lightweight shell tasks in Mise (`mise.toml`, `e2e/components/mise.toml`) instead of shipping Go commands in the CLI.

### File layout

- Keep each component resource and its private helpers in one `<resource>.go` file and its tests (including `kind`-based integration tests) in one `<resource>_test.go` file; place typed package-private Kubernetes CRD wrappers one-per-file under `<provider>/internal/crds/`, reusable test harness utilities in `libs/testutils`, general Go helpers in `libs/goutils`, OS/process extensions in `libs/goutils/osx`, and single-file generic Pulumi extensions in `libs/goutils/pulumix` (`pulumix.go`) (prefer Go standard library utilities over custom wrappers).
- Order declarations under `// Public API` as constants and errors, then all exported types/structs, then exported constructors, lookups, and methods, followed by unexported helpers under `// Private helpers` in handwritten Go files.

## Style

### Go

- Follow standard Pulumi Go constructors (`New<Resource>(ctx, name, &<Resource>Args{...}, opts...) (*<Resource>, error)`) and explicit-alias typed lookups (`<provider>.LookupAccount(plat, name)` and `<provider>.LookupProject(shared, name)`) across organization accounts (`<provider>.NewAccount` in `infra/platform/main.go` on a dedicated `platform` stack), shared project resources (`<provider>.NewProject` in `infra/shared/main.go` on `shared`, omitting `env` from canonical naming), and environment resources (concrete products in `infra/env/main.go` across `dev`, `stage`, `prod`, and `preview-<slug>`).
- Document every exported function, type, and struct field in handwritten Go packages with a short comment explaining its purpose and cloud-provider mapping.
- Keep `libs/components/openbase` decoupled from cloud provider SDKs: attach cloud clusters via `core.ClusterTarget` and wire cloud identity through `core.IdentityBroker`.
- Target every application-scoped GCP resource (`gcp.NewBucket`, `gcp.NewCloudRunService`, `gcp.NewVMTemplate`, `gcp.NewVM`) at the product's own GCP project via `Project: gcp.LookupProject(shared, "gcp")`, failing fast rather than silently falling back to the platform account's GCP project (only shared-cluster Kubernetes pods run in the platform host GCP project).
- Group optional component `*Args` settings into nested config structs (e.g., `core.BranchConfig`, `openbase.AuthConfig`) and keep `*Args` minimal and convention-driven.
- Write Pulumi component constructors (`New<Resource>`) linearly from top to bottom with direct SDK calls (`corev1.NewNamespace`, `apiextensions.NewCustomResource`, etc.) so every child resource is immediately visible without indirection; keep only non-trivial logic in private helpers.
- [Proposed] Track every temporary compatibility fallback with a deprecation comment and an explicit removal item in the active cleanup ticket.

### Pulumi

- Embed `pulumi.ResourceState` directly on concrete component structs alongside `core.AccountMeta`, `core.StatelessMeta`, or `core.StatefulMeta`.

## Testing

- Co-locate fast offline `pulumi.WithMocks` integration and unit tests (`*_test.go`) beside each component package and keep standalone consumer E2E suites in `e2e/components`.
- Make sure that every component module passes live against cloud sandboxes with `mise run e2e:live` (`//e2e/components:e2e:live`) for regression testing (whenever shared packages like `libs/components/core`, `libs/goutils`, `go.mod`, `mise.toml`, or provider code change) and before release. Skipped live suites do not count as passing verification or release validation.
- Structure Go tests with inline nested `given`/`when`/`then` `t.Run` subtests separated by blank lines (never extracting leaf subtests into standalone `run*Spec` helper functions), explicit `Arrange`/`Act`/`Assert` sections, immutable shared fixtures hoisted to enclosing `given` scopes, fresh mocks and one `pulumi.RunErr` per `when` expanded into focused child `then` subtests whenever asserting multiple distinct outcomes, and redacted output artifacts under `e2e/outputs/components/`.
- Keep one unified inline BDD `Test<Resource>Unit` suite (and `Test<Resource>Integration` when co-located live integration tests exist) per resource file (separating only dedicated regression or contract-parity suites when justified), name subtests for timeless domain behavior rather than temporary migration or unification wording, and exclude `*_test.go` from `gocognit` in [.golangci.yml](./.golangci.yml) so nested BDD trees are not split across extra `Test*` functions.
- Emit paired structured JSONL (`.log`) and emoji-formatted pretty (`.pretty.log`) logs in E2E suites (matching Difflab's `LEVEL|timestamp: [logger] message` format) and assert structured debug/info log events in addition to HTTP/cloud assertions.
- Measure and record wall-clock Pulumi plan (`pulumi preview`) and apply (`pulumi up`) runtimes in OpenBase verification reports (and in downstream `cloudvoyant/platform` stack verification reports) so state bloat, checkpoint latency, or slow resource steps are caught immediately.
