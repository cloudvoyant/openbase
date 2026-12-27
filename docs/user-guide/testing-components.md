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

Run the full offline test and lint suite:

```sh
mise run format:check
mise run lint
mise run test
mise run e2e:offline
```

## 2. Live local `kind` Kubernetes E2E tests

Verify `libs/components/k8s` locally with zero cloud billing using a disposable `kind` cluster running Calico CNI (real `NetworkPolicy` enforcement), Envoy Gateway, Knative Serving (`net-gateway-api`), and `kubernetes-sigs/agent-sandbox`:

```sh
mise run e2e:k8s
```

The `TestK8sKind` suite deploys four separate OpenBase stacks (`platform`, `provider-app`, `consumer-app`, `unauthorized-app`) against a shared local Pulumi backend and verifies:

- Auto-provisioned stack-root Namespaces, `LimitRange`, Knative `ksvc`, `HTTPRoute`, `SecurityPolicy`, and `NetworkPolicy`.
- Envoy Gateway edge auth blocking unauthenticated `internal` and `preview-*` requests (`302`/`401`) while permitting `x-openbase-protection-bypass` and RS256 Bearer JWT (`200`).
- Full 5-case cross-project linking matrix (`dev -> dev`, `preview-* -> dev`, coordinated `WithEnv("preview-pr-99")`, `unauthorized-app` blocked by `NetworkPolicy`, and clean preview teardown leaving `dev` healthy).
- `k8s.NewSandboxPool` isolation (`SandboxTemplate`/`Sandbox` running, `169.254.169.254` and internal namespace egress timeouts, `kubectl auth can-i` denying secret reads, and `ResourceQuota` cap enforcement).

## 3. Live cloud sandbox E2E tests

Before releasing provider changes, run live end-to-end suites against dedicated OpenBase cloud sandboxes (`e2e/components`):

```sh
mise run e2e:gcp      # Live GCP Bucket and CloudRunService suites
mise run e2e:neon     # Live Neon Database branching suite
mise run e2e:kinde    # Live Kinde OidcApp suite
mise run e2e:vercel   # Live Vercel BlobStore and WebApp suites
mise run e2e:apps     # Full-stack Vercel+Neon+Kinde and GCP+Neon+Kinde apps
mise run e2e:live     # All live cloud suites
```

Pass `--keep` (`mise run e2e gcp --keep`) to retain stacks for debugging, and clean them up afterward with `mise run e2e:cleanup`.
