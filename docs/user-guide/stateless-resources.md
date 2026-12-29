---
title: Defining Stateless Resources
order: 5
---

# Defining Stateless Resources

Stateless resources represent compute, routing, and identity bindings that hold no persistent user data and can be recreated safely across environments (`dev`, `stage`, `prod`, and `preview-<slug>`).

## Built-in stateless components

| Component | Package | What it provisions | `core.ServiceResource` |
| --- | --- | --- | --- |
| `gcp.NewCloudRunService` | `libs/components/gcp` | Cloud Run v2 container, bounded service account, Secret Manager mounts, IAM + runtime `Links` | Yes (`public`, `authenticated`, `internal`, `private`) |
| `gcp.NewCloudLoadBalancer` | `libs/components/gcp` | Global HTTPS Load Balancer + Serverless NEG wildcard routing | No |
| `gcp.NewVMTemplate` | `libs/components/gcp` | Reusable GCE `InstanceTemplate`, runtime SA, IAP SSH firewall, optional dynamic runner SA | No |
| `vercel.NewWebApp` | `libs/components/vercel` | Vercel deployment, scoped env vars, preview/custom domain aliases, OIDC + runtime `Links` | Yes (`public`, `authenticated`, `internal`, `private`) |
| `kinde.NewOidcApp` | `libs/components/kinde` | Per-environment OIDC tier routing, callback/logout URLs, and `OIDC_*` link bindings | No |
| `k8s.NewService` | `libs/components/k8s` | Auto stack-root Namespace, Knative `ksvc` (or `Deployment`), Envoy Gateway `HTTPRoute` + `SecurityPolicy`, `AllowedProjects` `NetworkPolicy`, cluster-aware `Links` | Yes (`public`, `authenticated`, `internal`, `private`) |
| `k8s.NewSandboxPool` | `libs/components/k8s` | Isolated sandbox Namespace, `agent-sandbox` `SandboxTemplate` (gVisor/Kata), `ResourceQuota`, least-privilege RBAC, egress-restricted `NetworkPolicy` | No |
| `synthetic.NewService` | `libs/components/synthetic` | Deterministic offline service double for unit tests | Yes (`public`, `authenticated`, `internal`, `private`) |

## 4-tier service visibility (`core.Visibility`)

Every OpenBase compute service implements `core.ServiceResource` (`ServiceURL()` and `ServiceVisibility()`) with one shared 4-tier visibility contract (`core.Visibility`):

| Constant | Value | Meaning |
| --- | --- | --- |
| `core.VisibilityPublic` | `"public"` | Public internet exposure (default when omitted; `preview-*` auto-protected on `k8s`). |
| `core.VisibilityAuthenticated` | `"authenticated"` | Public URL behind mandatory service-level Gateway authentication (such as Kinde Bearer JWTs on HTTP/1.1 or gRPC `h2c`). |
| `core.VisibilityInternal` | `"internal"` | Exposed only behind org/staff platform auth (GCP Cloud Run IAM or Envoy Gateway `Cluster.InternalAuth`). |
| `core.VisibilityPrivate` | `"private"` | Internal network / cluster-local traffic only (`INGRESS_TRAFFIC_INTERNAL_ONLY` on Cloud Run, no `HTTPRoute` on `k8s`). |

## Automatic `Links` wiring (IAM + runtime bindings)

Passing upstream resources in `Links: []core.Resource{...}` wires **both** least-privilege IAM / Workload Identity permissions **and** standard runtime `Env` and `Secrets` bindings (`core.LinkBindings`):

| Linked resource kind | Default `Env` bindings | Default `Secrets` bindings |
| --- | --- | --- |
| `neon-database` | — | `DATABASE_URL`, `DIRECT_URL` |
| `gcp-bucket` | `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, `GCP_PROJECT_ID` | — |
| `vercel-blob` | `BLOB_BASE_URL` | `BLOB_READ_WRITE_TOKEN` |
| `kinde-oidc-app` | `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_REDIRECT_URL` | `OIDC_CLIENT_SECRET` |
| `k8s-sandbox-pool` | `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, `SANDBOX_MAX_COUNT` | — |
| Peer `ServiceResource` (`premise-api`) | `PREMISE_API_URL` | — |

- **Multiple resources of the same kind:** The first linked resource claims the canonical key (for example `DATABASE_URL`), and subsequent resources of the same kind are disambiguated automatically by normalized resource name (for example `ANALYTICS_DATABASE_URL`).
- **Explicit caller precedence:** Any key passed in `Env` or `Secrets` always overrides the linked default (and removes any opposite-visibility entry for the same key).

See [Resource Links and Identity Federation](../architecture/links.md) for the `Links`, `LinkBindings`, `IdentityBroker`, and collision-resolution architecture.

## Wrapping a custom stateless resource

When you need a cloud resource that OpenBase does not ship yet—such as a Cloudflare Worker, GCP Pub/Sub push subscriber, or internal microservice—wrap it with `core.NewCustomStateless` so it still gets canonical naming, `openbase.io/*` tags, `openbaseManifest` exports, and `Links` support:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func registerWorker(ctx *pulumi.Context, env string, upstream core.Resource) (*core.CustomStateless, error) {
	endpoint := pulumi.Sprintf("https://worker-%s.internal.acme.io", env)
	return core.NewCustomStateless(ctx, "email-worker", &core.CustomStatelessArgs{
		ProjectName: "storefront",
		Repo:        "acme/storefront",
		Environment: env,
		Kind:        "worker",
		Links:       []core.Resource{upstream},
		Attributes: map[string]pulumi.StringInput{
			"endpoint": endpoint,
		},
		GrantAccess: func(grant core.LinkGrantContext) error {
			// Provision provider-specific IAM bindings using grant.Principals
			return nil
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.PeerServiceBindings("email-worker", endpoint), nil
		},
	})
}
```

## Contract requirements for custom stateless components

If you author a reusable Go component package instead of using `NewCustomStateless`:

1. Embed `pulumi.ResourceState` and `core.StatelessMeta` on your component struct and assert `var _ core.StatelessResource = (*MyService)(nil)` (or `core.ServiceResource` for compute services).
2. Call `core.InitStateless(...)` in `NewMyService(ctx, name, args, opts...)` to validate `Environment`, compute `CanonicalName`, and build `openbase.io/*` tags.
3. Merge resolved `Links` defaults with caller `Env`/`Secrets` via `core.MergeLinkBindings(resolved.Bindings, args.Env, args.Secrets)`.
4. Call `res.PublishLink(ctx, desc)` with `GrantAccess` and `Bindings` so downstream services can consume your component through `Links` and `openbaseManifest`.
