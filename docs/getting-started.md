---
title: Getting Started
order: 2
---

# Getting Started

OpenBase gives you a code-first, stage- and preview-friendly infrastructure workflow built on Go and [Pulumi](https://www.pulumi.com/)—somewhat inspired by [SST](https://sst.dev/), adapted to Go's type system, multi-provider cloud/SaaS resources, and strict stateless/stateful resource contracts.

This quickstart deploys a **Vercel web app** across `dev` and an ephemeral `preview-pr-42` branch.

## Prerequisites

- **Go 1.25+**
- **Pulumi CLI** (`pulumi version`) logged into a state backend (for example, `pulumi login gs://<org>-pulumi-state` or Pulumi Cloud)
- A **Vercel API token** (`VERCEL_API_TOKEN`) and team ID/slug

## 1. Initialize the Go module and Pulumi programs

```sh
mkdir -p infra/platform infra/shared infra/env
go mod init github.com/acme/storefront
go get github.com/cloudvoyant/openbase/libs/components@latest
```

Add a `Pulumi.yaml` in each directory (`infra/platform`, `infra/shared`, and `infra/env`) with `runtime: go` and standard names (`platform`, `storefront-shared`, and `storefront`):

```yaml
# infra/platform/Pulumi.yaml
name: platform
runtime: go
```

## 2. Register your Vercel account (`infra/platform/main.go`)

Run once per organization on the `platform` stack:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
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
		return core.RecordStackExports(ctx, vercelAcc)
	})
}
```

```sh
cd infra/platform
pulumi stack init platform
pulumi up
```

## 3. Create the shared Vercel project (`infra/shared/main.go`)

Run once per repository on the `shared` stack:

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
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
		return core.RecordStackExports(ctx, webProj)
	})
}
```

```sh
cd infra/shared
pulumi stack init shared
pulumi up
```

## 4. Deploy `dev` and a preview branch (`infra/env/main.go`)

Write `infra/env/main.go` once and run it on any standard environment (`dev`, `stage`, `prod`, or `preview-<slug>`):

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		shared, err := openbase.LookupShared(ctx)
		if err != nil {
			return err
		}

		web, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
			Project:     vercel.LookupProject(shared, "web"),
			Environment: ctx.Stack(),
			SourceDir:   "../../apps/web",
		})
		if err != nil {
			return err
		}
		return core.RecordStackExports(ctx, web)
	})
}
```

Deploy `dev`:

```sh
cd infra/env
pulumi stack init dev
pulumi up
```

Spin up an isolated pull-request preview environment from the exact same program, then tear it down cleanly when the PR closes:

```sh
pulumi stack init preview-pr-42
pulumi up

# When the PR closes:
pulumi destroy --yes
pulumi stack rm preview-pr-42 --yes
```

## 5. Inspect stacks and probe services with `based`

Once stacks are deployed into your shared Pulumi backend, use the `based` (or `ob`) CLI to discover projects, query `openbaseManifest`, and probe protected preview environments:

```sh
based projects ls
based lookup --project storefront --env preview-pr-42 --json
based service ls --project storefront --env preview-pr-42
based service curl web / --project storefront --env preview-pr-42
```

## Next steps

- [Key Concepts](./key-concepts.md) — Understand providers, stateless vs. stateful resources, environments, lookups, and links.
- [Using the `based` CLI](./user-guide/cli.md) — Full CLI reference for `projects ls`, `lookup`, `service ls/curl/proxy`, and `k8s up/status/kubeconfig/down`.
- [User Guide](./user-guide/index.md) — Deep-dive guides for multi-cloud projects (GCP Cloud Run, Neon, Kinde, Kubernetes), shared org backends, custom resources, secrets, and testing.
