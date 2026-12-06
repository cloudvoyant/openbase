---
title: Getting Started
order: 2
---

# Getting Started

OpenBase gives you a code-first, stage- and preview-friendly infrastructure workflow built on Go and [Pulumi](https://www.pulumi.com/)—somewhat inspired by [SST](https://sst.dev/), but designed around Go's type system, multi-provider cloud/SaaS resources, and strict stateless/stateful resource contracts.

This guide walks through creating an OpenBase project from scratch and deploying it with Pulumi.

## Prerequisites

- **Go 1.25+**
- **Pulumi CLI** (`pulumi version`) logged in to a shared state backend (for example, `pulumi login gs://<org>-pulumi-state` or Pulumi Cloud)
- Credentials for the providers you plan to use (GCP, Vercel, Neon, and/or Kinde)

## 1. Create the workspace layout

An OpenBase repository separates infrastructure into three small Pulumi Go programs:

```text
my-app/
├── go.mod
└── infra/
    ├── platform/     # Once per org (stack: platform)
    │   ├── Pulumi.yaml
    │   └── main.go
    ├── shared/       # Once per repo (stack: shared)
    │   ├── Pulumi.yaml
    │   └── main.go
    └── env/          # Per environment (stacks: dev, stage, prod, preview-<slug>)
        ├── Pulumi.yaml
        └── main.go
```

Initialize the Go module and install OpenBase:

```sh
mkdir -p infra/platform infra/shared infra/env
go mod init github.com/acme/my-app
go get github.com/cloudvoyant/openbase/libs/components@latest
```

Create a `Pulumi.yaml` in each of `infra/platform`, `infra/shared`, and `infra/env`:

```yaml
# infra/platform/Pulumi.yaml
name: acme-platform
runtime: go
```

```yaml
# infra/shared/Pulumi.yaml
name: my-app-shared
runtime: go
```

```yaml
# infra/env/Pulumi.yaml
name: my-app-env
runtime: go
```

## 2. Bootstrap organization accounts (`infra/platform`)

Run `infra/platform` once per organization to register your cloud and SaaS accounts and export typed handles for downstream repositories:

```go
// infra/platform/main.go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		vercelAcc, err := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{
			Org:        "acme",
			TeamID:     "team_123",
			TeamSlug:   "acme",
			BaseDomain: "vercel.acme.io",
		})
		if err != nil {
			return err
		}

		neonAcc, err := neon.NewAccount(ctx, "neon", &neon.AccountArgs{
			Org:             "acme",
			OrgID:           "org-123",
			DefaultRegionID: "aws-us-east-2",
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, vercelAcc, neonAcc)
	})
}
```

Deploy the `platform` stack:

```sh
cd infra/platform
pulumi stack init platform
pulumi up
```

## 3. Create shared repository resources (`infra/shared`)

Run `infra/shared` once per application repository. Use `openbase.LookupPlatform` to read account outputs from `platform`, then provision cross-environment project resources (such as a Vercel Project and a Neon PostgreSQL cluster):

```go
// infra/shared/main.go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}

		webProj, err := vercel.NewProject(ctx, "web", &vercel.ProjectArgs{
			Account:   vercel.LookupAccount(plat, "vercel"),
			Framework: "nextjs",
		})
		if err != nil {
			return err
		}

		dbProj, err := neon.NewProject(ctx, "db", &neon.ProjectArgs{
			Account: neon.LookupAccount(plat, "neon"),
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, webProj, dbProj)
	})
}
```

Point `infra/shared` at your platform stack and deploy:

```sh
cd infra/shared
pulumi stack init shared
pulumi config set openbase:platformStack acme/acme-platform/platform
pulumi up
```

## 4. Deploy an environment stack (`infra/env`)

Write `infra/env/main.go` once and run it across `dev`, `stage`, `prod`, and any `preview-<slug>` stack. Every component adapts its naming, domains, protection, and branching behavior to the active stack's `Environment`:

```go
// infra/env/main.go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		env := ctx.Stack() // dev, stage, prod, or preview-<slug>
		shared, err := openbase.LookupShared(ctx)
		if err != nil {
			return err
		}

		branchFrom := ""
		if env == "stage" {
			branchFrom = "prod"
		} else if core.IsPreviewEnvironment(env) {
			branchFrom = "dev"
		}

		db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
			Project:     neon.LookupProject(shared, "db"),
			Environment: env,
			BranchFrom:  branchFrom,
		})
		if err != nil {
			return err
		}

		web, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
			Project:     vercel.LookupProject(shared, "web"),
			Environment: env,
			SourceDir:   "../../apps/web",
			Secrets: pulumi.StringMap{
				"DATABASE_URL": db.ConnectionString,
			},
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, db, web)
	})
}
```

Deploy `dev`:

```sh
cd infra/env
pulumi stack init dev
pulumi config set openbase:sharedStack acme/my-app-shared/shared
pulumi up
```

## 5. Spin up an isolated preview environment

Because every OpenBase resource is branching-friendly, spinning up an isolated pull-request environment takes the exact same Pulumi program on a `preview-<slug>` stack:

```sh
cd infra/env
pulumi stack init preview-pr-42
pulumi config set openbase:sharedStack acme/my-app-shared/shared
pulumi preview
pulumi up
```

OpenBase automatically creates a copy-on-write Neon database branch from `dev` and deploys an isolated Vercel preview alias. When the pull request closes, tear the preview stack down cleanly without touching `dev` or `prod`:

```sh
pulumi destroy --yes
pulumi stack rm preview-pr-42 --yes
```

## Next steps

- [Key Concepts](./key-concepts.md) — Understand providers, stateless vs. stateful resources, environments, lookups, and links.
- [User Guide](./user-guide.md) — Explore full multi-cloud examples including GCP Cloud Run, GCS buckets, Kinde OIDC, and cross-cloud WIF.
