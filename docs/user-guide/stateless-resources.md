---
title: Defining Stateless Resources
order: 5
---

# Defining Stateless Resources

Stateless resources represent compute, routing, and identity bindings that hold no persistent user data and can be recreated safely across environments (`dev`, `stage`, `prod`, and `preview-<slug>`).

## Built-in stateless components

| Component | Package | What it provisions |
| --- | --- | --- |
| `gcp.NewCloudRunService` | `libs/components/gcp` | Cloud Run v2 container, bounded service account, Secret Manager mounts, IAM links |
| `gcp.NewCloudLoadBalancer` | `libs/components/gcp` | Global HTTPS Load Balancer + Serverless NEG wildcard routing |
| `gcp.NewVMTemplate` | `libs/components/gcp` | Reusable GCE `InstanceTemplate`, runtime SA, IAP SSH firewall, optional dynamic runner SA |
| `vercel.NewWebApp` | `libs/components/vercel` | Vercel deployment, environment variables, preview/custom domain aliases |
| `kinde.NewOidcApp` | `libs/components/kinde` | Per-environment OIDC tier routing and callback/logout URLs |

## Wrapping a custom stateless resource

When you need a cloud resource that OpenBase does not ship yet—such as a Cloudflare Worker, GCP Pub/Sub push subscriber, or internal microservice—wrap it with `core.NewCustomStateless` so it still gets canonical naming, `openbase.io/*` tags, `openbaseManifest` exports, and `Links` support:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func registerWorker(ctx *pulumi.Context, env string, upstream core.Resource) (*core.CustomStateless, error) {
	return core.NewCustomStateless(ctx, "email-worker", &core.CustomStatelessArgs{
		ProjectName: "storefront",
		Repo:        "acme/storefront",
		Environment: env,
		Kind:        "worker",
		Links:       []core.Resource{upstream},
		Attributes: map[string]pulumi.StringInput{
			"endpoint": pulumi.Sprintf("https://worker-%s.internal.acme.io", env),
		},
		GrantAccess: func(grant core.LinkGrantContext) error {
			// Provision provider-specific IAM bindings using grant.Principals
			return nil
		},
	})
}
```

## Contract requirements for custom stateless components

If you author a reusable Go component package instead of using `NewCustomStateless`:

1. Embed `pulumi.ResourceState` and `core.StatelessMeta` on your component struct and assert `var _ core.StatelessResource = (*MyService)(nil)`.
2. Call `core.InitStateless(...)` in `NewMyService(ctx, name, args, opts...)` to validate `Environment`, compute `CanonicalName`, and build `openbase.io/*` tags.
3. Ensure every cloud resource name includes the environment (or preview slug) so `preview-<slug>` stacks never collide with `dev` or `prod`.
4. Call `res.PublishLink(ctx, desc)` so downstream services can consume your component through `Links` and `openbaseManifest`.
