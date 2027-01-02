---
title: Creating New Projects
order: 1
---

# Creating New Projects

Every OpenBase application repository pairs with an organization `platform` stack and defines two repository-local Pulumi Go programs: `infra/shared/main.go` (run once per repo on stack `shared`) and `infra/env/main.go` (run on `dev`, `stage`, `prod`, and `preview-<slug>`).

```mermaid
flowchart TD
    OrgProg["Platform Repo (infra/platform/main.go)"] --> OrgStack["Stack: acme/platform/platform"]
    ProjProg["App Shared Program (infra/shared/main.go)"] --> ProjStack["Stack: acme/storefront-shared/shared"]
    EnvProg["App Environment Program (infra/env/main.go)"] --> Dev["Stack: dev"]
    EnvProg --> Stage["Stack: stage (BranchFrom: prod)"]
    EnvProg --> Prod["Stack: prod"]
    EnvProg --> Preview["Stack: preview-<slug> (BranchFrom: dev)"]
    OrgStack -->|"openbase.LookupPlatform + pkg.LookupAccount"| ProjStack
    ProjStack -->|"openbase.LookupShared + pkg.LookupProject"| Dev
    ProjStack -->|"openbase.LookupShared + pkg.LookupProject"| Stage
    ProjStack -->|"openbase.LookupShared + pkg.LookupProject"| Prod
    ProjStack -->|"openbase.LookupShared + pkg.LookupProject"| Preview
```

## 1. Organization platform (`infra/platform/main.go`)

Provision SaaS accounts once per organization (`vercel`, `neon`, `kinde`) and one `gcp.NewAccount` per GCP project/account:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		cfg := config.New(ctx, "")

		vercelAcc, err := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{
			Org:        "acme",
			TeamID:     "team_123",
			TeamSlug:   "acme",
			BaseDomain: "vercel.acme.io",
		})
		if err != nil {
			return err
		}

		gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
			Org:           "acme",
			Project:       "acme-cloud",
			Region:        "us-central1",
			BaseDomain:    "gcp.acme.io",
			OIDCProviders: []core.OIDCProviderSource{vercelAcc},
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

		kindeAcc, err := kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{
			Org: "acme",
			Environments: map[kinde.EnvironmentTier]kinde.EnvironmentCredentials{
				kinde.NonProd: {
					Domain:       "https://acme-dev.kinde.com",
					ClientID:     cfg.Require("kindeNonProdClientId"),
					ClientSecret: cfg.RequireSecret("kindeNonProdClientSecret"),
				},
				kinde.Prod: {
					Domain:       "https://acme.kinde.com",
					ClientID:     cfg.Require("kindeProdClientId"),
					ClientSecret: cfg.RequireSecret("kindeProdClientSecret"),
				},
			},
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, vercelAcc, gcpAcc, neonAcc, kindeAcc)
	})
}
```

## 2. Shared repository assets (`infra/shared/main.go`)

Provision cross-environment resources once per repository (`shared` stack), reading account handles via `openbase.LookupPlatform`:

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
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

		gcpProj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
			Account: gcp.LookupAccount(plat, "gcp"),
		})
		if err != nil {
			return err
		}

		webProj, err := vercel.NewProject(ctx, "web", &vercel.ProjectArgs{
			Account:        vercel.LookupAccount(plat, "vercel"),
			Framework:      "nextjs",
			RootDirectory:  "apps/web",
			WithBlobStore:  true,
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

		authProj, err := kinde.NewProject(ctx, "auth", &kinde.ProjectArgs{
			Account:      kinde.LookupAccount(plat, "kinde"),
			BaseDomain:   "vercel.acme.io",
			DevLocalhost: "http://localhost:3000",
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, gcpProj, webProj, dbProj, authProj)
	})
}
```

## 3. Environment stack (`infra/env/main.go`)

Deploy per-environment compute, databases, buckets, and OIDC bindings on `dev`, `stage`, `prod`, and `preview-<slug>`:

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/cloudvoyant/openbase/libs/components/vercel"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		env := ctx.Stack()
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		shared, err := openbase.LookupShared(ctx)
		if err != nil {
			return err
		}

		db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
			Project:     neon.LookupProject(shared, "db"),
			Environment: env,
		})
		if err != nil {
			return err
		}

		uploads, err := gcp.NewBucket(ctx, "uploads", &gcp.BucketArgs{
			Project:     gcp.LookupProject(shared, "gcp"),
			Environment: env,
		})
		if err != nil {
			return err
		}

		api, err := gcp.NewCloudRunService(ctx, "api", &gcp.CloudRunServiceArgs{
			Project:     gcp.LookupProject(shared, "gcp"),
			Environment: env,
			Image:       "us-central1-docker.pkg.dev/acme-cloud/storefront-gcp/api:latest",
			Visibility:  gcp.VisibilityInternal,
			Links:       []core.Resource{uploads},
			Env: pulumi.StringMap{
				"UPLOADS_BUCKET": uploads.BucketName,
			},
			Secrets: pulumi.StringMap{
				"DATABASE_URL": db.ConnectionString,
			},
		})
		if err != nil {
			return err
		}

		auth, err := kinde.NewOidcApp(ctx, "auth", &kinde.OidcAppArgs{
			Project:     kinde.LookupProject(shared, "auth"),
			Environment: env,
			AppURL:      pulumi.Sprintf("https://storefront-%s.vercel.acme.io", env),
		})
		if err != nil {
			return err
		}

		web, err := vercel.NewWebApp(ctx, "web", &vercel.WebAppArgs{
			Project:     vercel.LookupProject(shared, "web"),
			Environment: env,
			SourceDir:   "../../apps/web",
			Brokers:     []core.IdentityBroker{gcp.NewWIFBroker(gcp.LookupAccount(plat, "gcp"))},
			Links:       []core.Resource{api},
			Env: pulumi.StringMap{
				"API_URL":      api.URL,
				"KINDE_DOMAIN": auth.Domain,
			},
			Secrets: pulumi.StringMap{
				"KINDE_CLIENT_ID":     auth.ClientID,
				"KINDE_CLIENT_SECRET": auth.ClientSecret,
			},
		})
		if err != nil {
			return err
		}

		return core.RecordStackExports(ctx, db, uploads, api, auth, web)
	})
}
```

## Mixing raw Pulumi resources and Kubernetes

Because every OpenBase component is a standard Pulumi `ComponentResource`, you can instantiate any raw Pulumi resource (for example, `gcp/pubsub`, `cloudflare`, or `aws`) right beside OpenBase components on the same `*pulumi.Context` and pass its outputs into `Env` or `Secrets`.

To deploy applications onto Kubernetes instead of (or alongside) Vercel and Cloud Run, register `k8s.NewCluster` in `infra/platform/main.go` and pass `k8s.LookupCluster(plat, "k8s")` directly into `k8s.NewService` and `k8s.NewSandboxPool` in `infra/env/main.go` (no `infra/shared` Kubernetes resource or `k8s.NewEnvironment` wrapper is needed). See [Deploying on Kubernetes](./kubernetes.md).
