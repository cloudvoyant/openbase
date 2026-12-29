---
title: Testing OpenBase Components
order: 9
---

# Testing OpenBase Components

OpenBase supports two complementary test layers: **fast offline `pulumi.WithMocks` tests** (run in seconds with no cloud credentials) and **live cloud sandbox E2E suites** (verify real provisioning, networking, branching, and teardown).

## 1. Fast offline tests with `pulumi.WithMocks` and `synthetic`

Use `pulumi.WithMocks` to test component validation, naming rules, tags, `BranchFrom` invariants, and `Links` wiring without calling cloud APIs. For tests that need deterministic stateless or stateful neighbors without cloud provider mocks, use `libs/components/synthetic` (`synthetic.NewService` and `synthetic.NewStorage`):

```go
func TestServiceLinks(t *testing.T) {
	t.Run("given a synthetic storage resource and a service linking to it", func(t *testing.T) {
		t.Run("when both are created in dev, then the service receives the storage grant", func(t *testing.T) {
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				store, err := synthetic.NewStorage(ctx, "uploads", &synthetic.StorageArgs{
					ProjectName: "demo",
					Environment: "dev",
				})
				if err != nil {
					return err
				}

				svc, err := synthetic.NewService(ctx, "api", &synthetic.ServiceArgs{
					ProjectName: "demo",
					Environment: "dev",
					Links:       []core.Resource{store},
				})
				if err != nil {
					return err
				}

				if len(svc.Granted) == 0 {
					t.Fatalf("expected link grant to be recorded")
				}
				return nil
			}, pulumi.WithMocks("demo", "dev", &testMocks{}))
			if err != nil {
				t.Fatalf("pulumi.RunErr failed: %v", err)
			}
		})
	})
}
```

Run the full unit + local `kind` integration suite, or pass `--fast` to skip `kind`-labeled tests (`OPENBASE_SKIP_LABELS=kind`) while keeping all other unit and non-`kind` integration tests active:

```sh
mise run format:check
mise run lint
mise run test          # Full unit + live local kind integration tests
mise run test --fast   # Fast inner loop (skips kind-labeled tests via OPENBASE_SKIP_LABELS=kind)
mise run e2e:offline
```

## 2. Co-located local `kind` Kubernetes integration tests and `based` CLI probing

`libs/components/k8s/*_test.go` places live local `kind` integration tests at the top of each resource test file (`cluster_test.go`, `service_test.go`, `sandbox_pool_test.go`) above minimal security/robustness unit tests. Running `mise run test` (or `go test -v ./libs/components/k8s`) boots one shared disposable `kind` cluster running Calico CNI, Envoy Gateway, Knative Serving (`net-gateway-api`), and `kubernetes-sigs/agent-sandbox`, and runs inline Pulumi Automation API stacks directly against the public `k8s` API:

- `TestClusterIntegration`: `openbase-gateway` Namespace, Accepted `PublicGateway`, un-tainted `LookupCluster` (`clusterId`, `baseDomain`, `OIDCRedirectURL`, `OIDCCookieDomain`), secret `protectionBypassSecret`, and multi-cluster aliases.
- `TestServiceIntegration`: memoized stack-root Namespace/`LimitRange`/RBAC, Envoy Gateway `302` OIDC (fixed `OIDCRedirectURL` + `cookieDomain`) / `401` invalid bypass vs `200` valid bypass, RS256 Bearer JWT, and `PublicPaths`, `preview-*` auto-protection & `minScale=0` wake-up, `VisibilityAuthenticated` (`h2c` + RS256 JWKS JWT returning `401` unauth/invalid vs `200` valid/`PublicPaths`), `VisibilityPrivate`, `DisableKnative` plain `Deployment`, `Protocol: "h2c"`, the 5-case cross-project linking matrix, and cross-cluster `Links` (`ErrCrossClusterPrivateLink`).
- `TestSandboxPoolIntegration`: isolated sandbox Namespace + `SandboxTemplate` + `SANDBOX_*` `Links`, live `Sandbox` execution, `169.254.169.254` and internal namespace egress timeouts, `kubectl auth can-i` secret denial, and `ResourceQuota` cap enforcement.

Pass `OPENBASE_KIND_REUSE=1` (paired with `OPENBASE_KIND_KEEP=1`) locally to reuse a warm `kind` cluster across repeated runs (~60–90s), or pass `--fast` to skip `"kind"`-labeled tests (~2s).

You can also inspect platform clusters and probe deployed services directly with the [`based` CLI](./cli.md):

```sh
# Check platform cluster Gateway and controller readiness
based k8s status

# Verify Gateway auth blocks unauthenticated requests and permits bypass tokens
based service curl ops /healthz --project my-app --env preview-pr-42 --unauth
based service curl ops /healthz --project my-app --env preview-pr-42

# Proxy an internal or private service onto localhost for local E2E runs
based service proxy worker --project my-app --env dev --port 8081
```

## 3. Live cloud sandbox E2E tests (including GKE + cross-repo linking)

Before merging K8s/GKE PRs or releasing provider changes, run live end-to-end suites against dedicated OpenBase cloud sandboxes (`cloudvoyant-openbase` on GCP — **never** `devops-466002` or `neokit`). Skipped live runs never count as passing validation:

```sh
mise run e2e:gke      # Live Spot zonal GKE + K8s + gVisor + cross-project linking on cloudvoyant-openbase
mise run e2e:gcp      # Live GCP Bucket, CloudRunService, VM, and GKE suites
mise run e2e:neon     # Live Neon Database branching suite
mise run e2e:kinde    # Live Kinde OidcApp suite
mise run e2e:vercel   # Live Vercel BlobStore and WebApp suites
mise run e2e:apps     # Full-stack Vercel+Neon+Kinde and GCP+Neon+Kinde apps
mise run e2e:live     # All live cloud suites
```

### Live GKE Spot sizing, cross-repo testing, and coordinated preview overrides

`TestGCPGKE` (`e2e/components/gcp_gke_test.go`) hoists one shared zonal GKE Standard cluster in `cloudvoyant-openbase` using the smallest viable Spot instances (`e2-medium` app pool, `e2-standard-2` gVisor pool, max 1 node per pool, `30 GB pd-standard` boot disks) and verifies:

- `gcloud container clusters describe` confirming custom VPC, GKE Cost Allocation (`costManagementConfig.enabled: true`), `30 GB pd-standard` disks, and scale-to-zero Spot gVisor pool (`minNodeCount: 0`).
- `public`, `internal`, and `private` services, Knative `0 -> 1` preview wake-up, and keyless Workload Identity GCS read/write (`staticKeys: 0`, zero static JSON keys).
- **Cross-repo live infra testing & coordinated preview overrides:** separate OpenBase projects (`provider-app`, `consumer-app`, `unauthorized-app`) sharing one Pulumi backend and GKE cluster prove `dev -> dev`, `preview-pr-42 -> dev` default fallback, coordinated cross-repo PR override (`openbase.WithEnv("preview-pr-99")` targeting `provider-app/preview-pr-99`), Dataplane v2 `NetworkPolicy` blocking of `unauthorized-app`, and clean preview teardown leaving `dev` healthy.
- Live gVisor `SandboxPool` isolation (`0 -> 1` Spot node scale-up, `dmesg` showing `Starting gVisor...`, blocked GCP metadata `169.254.169.254` and internal app namespaces, `kubectl auth can-i` denying secret reads, and `ResourceQuota` cap rejection).

### Zero-orphan teardown, TTL labels, and `e2e:clean-orphaned-sandboxes`

- `LiveStackHarness` enforces a **20-minute destroy timeout** (`testutils.GKEDestroyTimeout`) for GKE stacks, destroys K8s workload/Gateway/Namespace stacks and waits for GCP Forwarding Rules and Persistent Disks to finish deprovisioning *before* destroying the GKE cluster, and runs `OnCleanupVerify` `gcloud` absence assertions (`clusters`, `forwarding-rules`, `addresses`, `disks`, and custom `networks` all `[]`).
- Every E2E GCP resource is stamped with `openbase-e2e=true`, `openbase-e2e-run=<slug>`, and `openbase-expires-at=<unix-epoch>` (default 90-minute TTL via `testutils.E2ETTLLabels`).
- Run `mise run e2e:clean-orphaned-sandboxes` (a lightweight bash Mise task in `e2e/components/mise.toml`) to delete any expired sandbox resources left by crashed or `SIGKILL`ed runs. It hard-refuses `devops-466002`, `*neokit*`, and `*prod*` projects:

```sh
mise run e2e:clean-orphaned-sandboxes --dry-run
mise run e2e:clean-orphaned-sandboxes
```

Pass `--keep` (`mise run e2e gcp --keep`) to retain stacks for debugging, and clean them up afterward with `mise run e2e:cleanup`.

> **TODO (`CLO-293` live GKE E2E):** Once `e2e/components/gcp_gke_test.go` lands against live GKE (`cloudvoyant-openbase`), add an end-to-end live check verifying a public HTTPS/gRPC (`Protocol: k8s.ProtocolH2C`, `Visibility: k8s.VisibilityAuthenticated`) service authenticated against a real `kinde.NewOidcApp` JWKS issuer (proving missing/invalid Bearer JWT → `401`, real Kinde M2M/user JWT → `200`, and `PublicPaths` → `200` over public TLS).
