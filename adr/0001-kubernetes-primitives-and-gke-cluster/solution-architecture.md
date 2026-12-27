---
title: 'OpenBase Kubernetes and GKE - solution architecture'
status: proposed
date: '2026-12-26'
---

# OpenBase Kubernetes and GKE - solution architecture

This guide explains how OpenBase runs applications on Kubernetes in plain terms. It shows how the platform stack, shared app stack, and per-environment stacks fit together, and includes full Go blueprints for each Pulumi program.

## How the three tiers fit together

OpenBase splits cloud infrastructure into three Pulumi programs. You deploy the platform tier once for your whole organization. You deploy the shared tier once per application repository. You deploy the environment tier once for every environment (`dev`, `stage`, `prod`, and `preview-<slug>`).

```mermaid
flowchart LR
  subgraph Tier1["Tier 1: infra/platform (once per org)"]
    VPC["Custom GCP VPC + Subnet ($0/mo)"]
    GKE["gcp.NewGKECluster\nZonal Standard + Spot gVisor Pool (min=0)\nWorkload Identity + Cost Allocation"]
    K8s["k8s.NewCluster\nEnvoy Gateway + cert-manager\nKnative Serving + agent-sandbox"]
    ACME["Isolated Cloud DNS Zone\nacme.gcp.cloudvoyant.io ($0.20/mo)"]
    VPC --> GKE --> K8s
    ACME -.->|"Workload Identity DNS-01"| K8s
  end

  subgraph Tier2["Tier 2: infra/shared (once per app repo)"]
    AR["gcp.NewProject\nDocker Artifact Registry"]
    NeonP["neon.NewProject\nShared Postgres Project"]
    KindeP["kinde.NewProject\nNonProd + Prod OIDC Apps"]
    Sec["GCP Secret Manager\nShared Integration Shells"]
  end

  subgraph Tier3A["Tier 3A: premise-io infra/env (dev, stage, prod, preview-*)"]
    PNS["Auto Namespace: premise-io-<env>"]
    PDB["neon.NewDatabase"]
    Ops["k8s.NewService: premise-web\nVisibility: internal"]
    API["k8s.NewService: premise-api\nProtocol: h2c, AllowedProjects: difflab-io"]
    Pool["k8s.NewSandboxPool\ngVisor Namespace + SandboxTemplate"]
    PNS -.-> Ops
    PNS -.-> API
    PDB --> API
    Pool --> API
  end

  subgraph Tier3B["Tier 3B: difflab-io infra/env (dev, stage, prod, preview-*)"]
    DNS2["Auto Namespace: difflab-io-<env>"]
    DDB["neon.NewDatabase"]
    Bkt["gcp.NewBucket (Workload Identity)"]
    Web["k8s.NewService: difflab-web\nVisibility: public"]
    DNS2 -.-> Web
    DDB --> Web
    Bkt --> Web
  end

  K8s -->|"openbase.LookupPlatform"| Tier2
  K8s -->|"openbase.LookupPlatform"| API
  K8s -->|"openbase.LookupPlatform"| Web
  Tier2 -->|"openbase.LookupShared"| Tier3B
  API -->|"openbase.LookupEnv + k8s.LookupService\n(dev->dev, preview-*->dev)"| Web
```

| Tier | Pulumi Program | Stacks | Runs When | What It Owns |
| --- | --- | --- | --- | --- |
| Organization Platform | `infra/platform/main.go` | `platform` | Rare platform changes | Custom VPC, GKE cluster, Envoy Gateway, `cert-manager`, Knative, `agent-sandbox`, org-wide environment policies, cloud accounts, billing alerts |
| Application Shared | `infra/shared/main.go` | `shared` | App onboarding or shared config changes | Docker Artifact Registry, Neon project, Kinde NonProd and Prod OIDC apps, shared integration secret shells |
| Application Environment | `infra/env/main.go` | `dev`, `stage`, `prod`, `preview-<slug>` | Every merge (`dev`), release (`stage`, `prod`), or PR push (`preview-*`) | Auto-provisioned Kubernetes Namespace, Neon DB branch, GCS bucket, app services, sandbox pool, Workload Identity IAM bindings |

## Traffic, visibility, and auth

Every service chooses one of three visibility modes. OpenBase uses standard Kubernetes Gateway API and Envoy Gateway `SecurityPolicy` objects for all routing and edge auth. OpenBase does not depend on any third-party VPN or mesh vendor.

```mermaid
flowchart TD
  Browser["Human Browser"] --> GW["Shared Envoy Gateway LB\n*.gcp.cloudvoyant.io (~$18/mo)"]
  TestCI["Local E2E / GitHub Actions CI\n(x-openbase-protection-bypass or Bearer JWT)"] --> GW
  Pod["Peer Pod in Cluster"] --> LocalDNS["Cluster-Local DNS\n*.svc.cluster.local"]

  GW -->|"Visibility: public (prod)"| PubSvc["Customer App Service\n(App owns Kinde customer login)"]
  GW -->|"Visibility: public (preview-*)\nor Visibility: internal"| Gate{"Envoy Gateway\nDual HTTPRoute Rules"}

  Gate -->|"Rule 1: Bypass header or Bearer JWT"| APIKey["SecurityPolicy: apiKeyAuth / jwt\n(Validates K8s Secret or JWKS)"]
  Gate -->|"Rule 2: Browser fallback"| StaffOIDC["SecurityPolicy: oidc\n(Internal staff IdP, separate from customer auth)"]
  Gate -->|"Rule 3: Optional PublicPaths"| Webhook["App Webhook / Health Path\n(e.g. /api/webhooks/*, /healthz)"]

  APIKey --> IntSvc["Internal or Preview Service\n(Knative ksvc)"]
  StaffOIDC --> IntSvc
  Webhook --> IntSvc

  LocalDNS -->|"NetworkPolicy allows peer namespace"| PrivSvc["Visibility: private Service\n(No HTTPRoute, zero external exposure)"]
```

- A `public` service accepts direct internet traffic in `prod`, and the app enforces customer Kinde login. In `preview-*` stacks, OpenBase attaches the cluster edge gate automatically (the Kubernetes equivalent of Vercel Deployment Protection).
- An `internal` service routes through Envoy Gateway and always requires edge auth. Browsers sign in with a separate internal staff OIDC provider. Local scripts and CI tests send `x-openbase-protection-bypass` or a Bearer JWT to pass Rule 1 without triggering a browser login redirect. If no edge auth policy exists, Pulumi fails closed.
- A `private` service creates no `HTTPRoute` at all. Only allowed pods inside the cluster can reach it through cluster-local DNS (`http://<name>.<namespace>.svc.cluster.local`).
- If an organization wants network-dark internal endpoints, it passes an internal `GatewayClass` into `InternalGatewayClassName` in `infra/platform` and connects its own VPN, WireGuard, IAP, or mesh outside OpenBase.

## Keyless wildcard DNS and TLS

One wildcard DNS record covers every environment and every pull request preview. You never create a new DNS record when a developer opens a PR.

```mermaid
sequenceDiagram
  participant DNS as "Primary DNS (cloudvoyant.io)"
  participant ACMEZone as "Isolated Cloud DNS Zone (acme.gcp.cloudvoyant.io)"
  participant CM as "cert-manager Pod (GKE Workload Identity)"
  participant LE as "Let's Encrypt ACME"
  participant EG as "Envoy Gateway"

  Note over DNS: One static A record: *.gcp.cloudvoyant.io -> Envoy static LB IP
  Note over DNS: One static CNAME: _acme-challenge.gcp.cloudvoyant.io -> gcp.acme.gcp.cloudvoyant.io
  CM->>LE: 1. Request wildcard cert for *.gcp.cloudvoyant.io
  LE-->>CM: 2. Return DNS-01 TXT challenge token
  CM->>ACMEZone: 3. Write TXT record via Workload Identity (zero static API keys)
  LE->>DNS: 4. Query _acme-challenge.gcp.cloudvoyant.io
  DNS-->>LE: 5. Follow CNAME to acme.gcp.cloudvoyant.io and verify TXT
  LE-->>CM: 6. Issue wildcard certificate
  CM->>EG: 7. Store TLS Secret for Gateway listeners
```

This layout keeps zero static DNS API tokens inside Kubernetes. Even if an attacker compromised the `cert-manager` pod, it cannot edit `A`, `MX`, or `TXT` records on `cloudvoyant.io` or `difflab.io`. Fixed custom domains such as `difflab.io` use HTTP-01 through Envoy Gateway and need zero DNS permissions.

## Cost controls, billing attribution, and E2E orphan prevention

One shared cluster in `devops-466002` keeps the GCP free zonal control plane ($0/mo) and shares one external Load Balancer (~$18.25/mo). OpenBase makes sure that shared costs stay bounded and traceable per project.

```mermaid
flowchart LR
  subgraph ProdProject["GCP Project: devops-466002 (Shared Platform)"]
    GKEProd["GKE Cluster\nGKE Cost Allocation = ON\n50 GB pd-standard disks\nSpot gVisor pool (min=0)"]
    Labels["Canonical K8s Labels + Pod CPU/Mem Requests\nopenbase-project, openbase-environment"]
    BQ["Cloud Billing / BigQuery Export\nCost split by project and env"]
    Budget["GCP Billing Budget Alerts\n50% / 80% / 100%"]
    Labels --> GKEProd --> BQ
    GKEProd --> Budget
  end

  subgraph E2EProject["GCP Project: cloudvoyant-openbase (E2E Sandbox Only)"]
    E2EGKE["Hoisted Ephemeral Zonal GKE\nSmallest Spot nodes (e2-medium/e2-standard-2)\n30 GB pd-standard, max 1 node/pool\nLabels: openbase-e2e=true, openbase-expires-at"]
    Teardown["LiveStackHarness (20m timeout)\n1. Destroy K8s Gateways/Services/Namespaces\n2. Wait for GCP LBs and disks to clear\n3. Destroy GKE cluster\n4. Assert gcloud absence"]
    Reaper["Hourly CI Reaper + mise run e2e:sweep\nDeletes any expired E2E cluster, LB, or disk"]
    E2EGKE --> Teardown
    E2EGKE -.->|"If test crashes or SIGKILL"| Reaper
  end
```

## What each Pulumi stack looks like in Go

The three Go files below show the target developer experience across `cloudvoyant/platform` and a client app repo such as `cloudvoyant/difflab-io`.

### 1. Platform stack: `infra/platform/main.go` (once per org)

The platform stack creates the GCP account, custom VPC, shared zonal GKE cluster, keyless ACME Cloud DNS zone, cluster add-ons, and billing budget alerts once for the whole organization.

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		cfg := config.New(ctx, "")

		gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
			Org:              "cloudvoyant",
			GCPProject:       pulumi.String("devops-466002"),
			GCPProjectNumber: "486452932134",
			Location:         "us-east1",
			BaseDomain:       "gcp.cloudvoyant.io",
			Links:            []core.OIDCProviderSource{core.GitHubActionsOIDC("cloudvoyant")},
		}, pulumi.Protect(true))
		if err != nil {
			return err
		}

		// Provisions custom $0/mo VPC + zonal GKE Standard + Spot gVisor pool (min=0)
		// + GKE Cost Allocation + isolated acme.gcp.cloudvoyant.io Cloud DNS zone.
		gkeCluster, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
			Account:            gcpAcc,
			Zone:               "us-east1-b",
			ACMEDNSZoneName:    "acme.gcp.cloudvoyant.io",
			AppNodeMachineType: "e2-standard-4",
			AppMinNodes:        1,
			AppMaxNodes:        3,
			NodeDiskType:       "pd-standard",
			NodeDiskSizeGB:     50,
			SandboxMachineType: "e2-standard-4",
			SandboxMaxNodes:    4,
			EnableGVisorPool:   true,
		}, pulumi.Protect(true))
		if err != nil {
			return err
		}

		// Installs Envoy Gateway, cert-manager (keyless Workload Identity DNS-01),
		// Knative Serving, and agent-sandbox controller once for the cluster,
		// and sets org-wide environment defaults (LimitRange, preview protection).
		if _, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
			Kubeconfig:           gkeCluster.Kubeconfig,
			BaseDomain:           gcpAcc.BaseDomain,
			TLSClusterIssuer:     gkeCluster.ACMEClusterIssuer,
			DefaultCPURequest:    "100m",
			DefaultMemoryRequest: "256Mi",
			InternalAuth: &k8s.EdgeAuthConfig{
				OIDCIssuerURL:    pulumi.String(cfg.Require("staffOidcIssuerUrl")),
				OIDCClientID:     pulumi.String(cfg.Require("staffOidcClientId")),
				OIDCClientSecret: cfg.RequireSecret("staffOidcClientSecret"),
				BypassHeaderName: "x-openbase-protection-bypass",
			},
		}, pulumi.Protect(true)); err != nil {
			return err
		}

		if _, err := neon.NewAccount(ctx, "neon", &neon.AccountArgs{
			Org:             "cloudvoyant",
			OrgID:           cfg.Require("neonOrgId"),
			DefaultRegionID: "aws-us-east-2",
		}, pulumi.Protect(true)); err != nil {
			return err
		}

		_, err = kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{
			Org: "cloudvoyant",
			Environments: map[string]kinde.EnvironmentCredentials{
				"non-prod": {
					Domain:       cfg.Require("kindeNonProdDomain"),
					ClientID:     pulumi.String(cfg.Require("kindeNonProdClientId")),
					ClientSecret: cfg.RequireSecret("kindeNonProdClientSecret"),
				},
				"prod": {
					Domain:       cfg.Require("kindeProdDomain"),
					ClientID:     pulumi.String(cfg.Require("kindeProdClientId")),
					ClientSecret: cfg.RequireSecret("kindeProdClientSecret"),
				},
			},
		}, pulumi.Protect(true))
		return err
	})
}
```

### 2. Client app shared stack: `infra/shared/main.go` (once per app repo)

The shared stack stays small. It provisions only cross-environment app assets: one Docker Artifact Registry repo, one Neon project for copy-on-write branching, one Kinde project (NonProd plus Prod OIDC apps), and shared integration secret shells. It creates zero Kubernetes namespaces and zero Vercel projects.

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		cfg := config.New(ctx, "")
		plat, err := openbase.LookupPlatform(ctx, cfg.Get("platformStack"))
		if err != nil {
			return err
		}

		gcpAcc := gcp.LookupAccount(plat, "gcp")

		// Shared Docker image repository for difflab-web (and premise-api in premise-io).
		if _, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
			Account: gcpAcc,
		}, pulumi.Protect(true)); err != nil {
			return err
		}

		// Shared Neon project; infra/env creates dev, stage, prod, and preview-* branches inside it.
		if _, err := neon.NewProject(ctx, "db", &neon.ProjectArgs{
			Account: neon.LookupAccount(plat, "neon"),
		}, pulumi.Protect(true)); err != nil {
			return err
		}

		// Shared Kinde NonProd (dev + preview-*) and Prod (stage + prod) OIDC apps.
		// NonProd automatically registers https://difflab-*.gcp.cloudvoyant.io/api/auth/callback/oidc.
		if _, err := kinde.NewProject(ctx, "auth", &kinde.ProjectArgs{
			Account:          kinde.LookupAccount(plat, "kinde"),
			BaseDomain:       "gcp.cloudvoyant.io",
			ProdDomain:       "difflab.io",
			StageDomain:      "stage.difflab.io",
			ExtraProdDomains: []string{"premise.difflab.io"},
			CallbackPath:     "/api/auth/callback/oidc",
		}, pulumi.Protect(true)); err != nil {
			return err
		}

		// Optional: shared GCP Secret Manager shells (github-app, linear-app, openrouter)
		// kept out of Pulumi state and read by pods via Workload Identity.
		return provisionIntegrationSecrets(ctx, gcpAcc.GCPProject)
	})
}
```

### 3. Separate SaaS environment stacks and cross-project lookups

Each SaaS repository owns its own `infra/shared` and `infra/env` stacks. For example, `cloudvoyant/premise-io` deploys `premise-api` (which serves the static `@sveltejs/adapter-static` `premise-web` console via `//go:embed` — zero separate Node SSR pod) and `SandboxPool`, while `cloudvoyant/difflab-io` deploys `difflab-web` and connects to `premise-api` through `openbase.LookupEnv(ctx, "premise-io")` and `k8s.LookupService`. (For standalone static sites like docs or marketing pages, the planned `k8s.NewStaticSite` follow-up uploads `dist/` to GCS/VersityGW and serves all sites + previews through a single shared lightweight nginx/static-origin pod + Envoy `HTTPRoute`.)

```mermaid
flowchart LR
  subgraph PremiseRepo["cloudvoyant/premise-io (infra/env)"]
    PDev["premise-io/dev\nNamespace: premise-io-dev\npremise-api (AllowedProjects: difflab-io)"]
    PPR["premise-io/preview-pr-99\nNamespace: premise-io-preview-pr-99"]
    PProd["premise-io/prod\nNamespace: premise-io-prod"]
  end

  subgraph DifflabRepo["cloudvoyant/difflab-io (infra/env)"]
    DDev["difflab-io/dev"]
    DPR["difflab-io/preview-pr-42"]
    DProd["difflab-io/prod"]
  end

  DDev -->|"default: dev -> dev"| PDev
  DPR -->|"default: preview-* -> dev"| PDev
  DPR -.->|"WithEnv(preview-pr-99) for cross-repo PR test"| PPR
  DProd -->|"default: prod -> prod"| PProd
```

| Caller Stack (`difflab-io`) | Default Target (`openbase.LookupEnv(ctx, "premise-io")`) | Coordinated Cross-Repo Override |
| --- | --- | --- |
| `prod` | `premise-io/prod` | None |
| `stage` | `premise-io/stage` | None |
| `dev` | `premise-io/dev` | None |
| `preview-pr-42` | `premise-io/dev` | `openbase.WithEnv("preview-pr-99")` (for example from Pulumi config `premiseEnv`) |

#### Provider repo: `premise-io/infra/env/main.go`

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		cfg := config.New(ctx, "")
		plat, err := openbase.LookupPlatform(ctx, cfg.Get("platformStack"))
		if err != nil {
			return err
		}
		shared, err := openbase.LookupShared(ctx)
		if err != nil {
			return err
		}

		cluster := k8s.LookupCluster(plat, "k8s")

		db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
			Project: neon.LookupProject(shared, "db"),
			APIKey:  cfg.RequireSecret("neonApiKey"),
		})
		if err != nil {
			return err
		}

		sandboxPool, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
			Cluster:          cluster,
			RuntimeClassName: "gvisor",
			BaseImage:        pulumi.String(cfg.Require("sandboxImage")),
			MaxSandboxes:     10,
			IdleTTLSecs:      900,
		})
		if err != nil {
			return err
		}

		// Label-based NetworkPolicy lets difflab-io pods in the matching tier
		// (plus difflab-io previews when running in dev) reach premise-api over cluster-local DNS.
		// Serves ConnectRPC on /premise.v1.* and the embedded static premise-web SPA on /*.
		premiseAPI, err := k8s.NewService(ctx, "premise-api", &k8s.ServiceArgs{
			Cluster:         cluster,
			Image:           pulumi.String(cfg.Require("premiseApiImage")),
			Port:            8080,
			Protocol:        "h2c",
			Visibility:      k8s.VisibilityPublic,
			AllowedProjects: []string{"difflab-io"},
			CPURequest:      "150m",
			MemoryRequest:   "256Mi",
			Links:           []core.Resource{db, sandboxPool},
			Secrets: map[string]pulumi.StringInput{
				"PREMISE_JWT_SECRET": cfg.RequireSecret("premiseJwtSecret"),
			},
		})
		if err != nil {
			return err
		}

		ctx.Export("premiseApiUrl", premiseAPI.URL)
		return nil
	})
}
```

#### Consumer repo: `difflab-io/infra/env/main.go`

One Go program drives `dev`, `stage`, `prod`, and `preview-*` without declaring a separate environment resource and without re-declaring Premise services. It resolves `premise-api` from `premise-io`'s matching environment stack through `openbase.LookupEnv` and `k8s.LookupService`.

```go
package main

import (
	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
	"github.com/cloudvoyant/openbase/libs/components/kinde"
	"github.com/cloudvoyant/openbase/libs/components/neon"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi/config"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		cfg := config.New(ctx, "")
		plat, err := openbase.LookupPlatform(ctx, cfg.Get("platformStack"))
		if err != nil {
			return err
		}
		shared, err := openbase.LookupShared(ctx)
		if err != nil {
			return err
		}

		// Cross-project env lookup: prod->prod, stage->stage, dev->dev, preview-*->dev
		// (override via Pulumi config "premiseEnv" for coordinated cross-repo PR tests).
		premiseEnv, err := openbase.LookupEnv(ctx, "premise-io", openbase.WithEnv(cfg.Get("premiseEnv")))
		if err != nil {
			return err
		}
		premiseAPI := k8s.LookupService(premiseEnv, "premise-api")

		cluster := k8s.LookupCluster(plat, "k8s")
		gcpAcc := gcp.LookupAccount(plat, "gcp")

		db, err := neon.NewDatabase(ctx, "db", &neon.DatabaseArgs{
			Project: neon.LookupProject(shared, "db"),
			APIKey:  cfg.RequireSecret("neonApiKey"),
		})
		if err != nil {
			return err
		}

		artifacts, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
			Account: gcpAcc,
		})
		if err != nil {
			return err
		}

		auth, err := kinde.NewOidcApp(ctx, "auth", &kinde.OidcAppArgs{
			Project:      kinde.LookupProject(shared, "auth"),
			CallbackPath: "/api/auth/callback/oidc",
		})
		if err != nil {
			return err
		}

		// Main customer web app (public in prod; auto-protected on preview-*).
		// Links bind DATABASE_URL, GCS Workload Identity IAM, Kinde OIDC, and cross-project PREMISE_API_URL.
		web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
			Cluster:       cluster,
			Image:         pulumi.String(cfg.Require("webImage")),
			Port:          3000,
			Visibility:    k8s.VisibilityPublic,
			CPURequest:    "200m",
			MemoryRequest: "512Mi",
			EdgeAuth: &k8s.EdgeAuthConfig{
				PublicPaths: []string{"/api/webhooks/", "/api/healthz"},
			},
			Links: []core.Resource{db, artifacts, auth, premiseAPI},
			Secrets: map[string]pulumi.StringInput{
				"SESSION_SECRET": cfg.RequireSecret("sessionSecret"),
			},
		})
		if err != nil {
			return err
		}

		ctx.Export("webUrl", web.URL)
		ctx.Export("premiseApiUrl", premiseAPI.URL)
		ctx.Export("protectionBypassSecret", cluster.ProtectionBypassSecret)
		return nil
	})
}
```

### How one `infra/env/main.go` behaves across every environment

| Stack | Namespace | `difflab-web` Hostname | Scaling (`minScale`) | Edge Protection | Neon DB Branch |
| --- | --- | --- | --- | --- | --- |
| `dev` | `difflab-dev` | `difflab-dev.gcp.cloudvoyant.io` | `1` (warm) | Optional (configurable) | Persistent `dev` |
| `stage` | `difflab-stage` | `stage.difflab.io` (or `difflab-stage.gcp.cloudvoyant.io`) | `1` (warm) | Optional (configurable) | Branched from `prod` |
| `prod` | `difflab-prod` | `difflab.io` | `1` (warm) | None (customer Kinde auth) | Persistent `prod` (protected) |
| `preview-pr-42` | `difflab-preview-pr-42` | `difflab-pr-42.gcp.cloudvoyant.io` | `0` ($0 idle, 5m window) | On by default (staff OIDC + `x-openbase-protection-bypass`) | Branched from `dev` (destroyed on PR close) |

## Growing from one shared cluster to multiple clusters

Teams start with one shared zonal cluster in `infra/platform` to keep the free GCP control plane and one shared Load Balancer. As traffic, blast-radius rules, or billing isolation requirements grow, OpenBase scales to multiple clusters without rewriting application stacks.

```mermaid
flowchart LR
  S1["Stage 1: One Shared Cluster\ninfra/platform exports k8s\nNamespace isolation + GKE Cost Allocation"] --> S2["Stage 2: Multi-Cluster Platform Aliases\ninfra/platform exports k8s-nonprod + k8s-prod\n(or k8s-premise + k8s-difflab in separate GCP projects)"]
  S2 --> S3["Stage 3: Project-Owned or BYO Cluster\nProject infra/shared calls gcp.NewGKECluster\nor k8s.NewCluster directly"]
```

- **Named cluster aliases in `infra/platform`:** Register multiple `gcp.NewGKECluster` and `k8s.NewCluster` pairs under distinct names (for example `"k8s-nonprod"` and `"k8s-prod"`, or `"k8s-difflab"` in its own GCP project for hard billing isolation). App stacks switch one line from `k8s.LookupCluster(plat, "k8s")` to `k8s.LookupCluster(plat, "k8s-prod")`. If multiple clusters exist and a caller omits the alias, OpenBase fails fast with `core.ErrAmbiguousResource`.
- **Dedicated project-owned clusters:** A large product or enterprise deployment can create its own `gcp.NewGKECluster` or `k8s.NewCluster` inside `infra/shared` (or a dedicated project platform stack) and pass that `*k8s.Cluster` handle into `k8s.NewService` using the exact same code.
- **Automatic same-cluster vs. cross-cluster `Links`:** Every `k8s.Service` writes its `clusterId` into `openbaseManifest`. When two linked services share the same `clusterId`, `Links` injects cluster-local DNS (`http://<svc>.<ns>.svc.cluster.local`, zero egress). When they live on different clusters, `Links` automatically switches to the target service's HTTPS Gateway URL, and rejects cross-cluster links to a `VisibilityPrivate` service during `pulumi preview`.

## Developer and CI CLI (`based` / `ob`)

Every OpenBase stack writes an `openbaseManifest` output into the shared Pulumi state backend. The `based` CLI (`apps/based`, optional alias `ob`) reads that shared backend directly so developers and CI jobs can inspect stacks, run local clusters, hit protected services, and sweep expired E2E resources without extra configuration files.

```mermaid
flowchart LR
  CLI["based CLI (local laptop or CI)"] -->|"Reads PULUMI_BACKEND_URL\nand openbaseManifest"| State["Shared Pulumi State Backend\n(platform, shared, dev, stage, prod, preview-*)"]
  CLI -->|"based k8s up/down"| Kind["Local kind Cluster\n(Envoy Gateway + optional Knative/agent-sandbox)"]
  CLI -->|"based service curl/proxy\n(auto x-openbase-protection-bypass / port-forward)"| Svc["Public, Internal, or Private K8s Services"]
  CLI -->|"based sweep"| Cloud["cloudvoyant-openbase\nExpired E2E Clusters, LBs, Disks"]
```

| Command | Purpose |
| --- | --- |
| `based projects ls` | Lists all OpenBase projects and active environment stacks in the shared Pulumi backend. |
| `based lookup [--project <p>] [--env <e>] [--kind <k>] [<name>] [--attr <key>] [--json]` | Queries `openbaseManifest` across `platform`, `shared`, or environment stacks from the command line. |
| `based service ls [--project <p>] [--env <e>]` | Prints each service URL, visibility (`public`, `internal`, or `private`), Namespace, and edge-auth status. |
| `based service curl <svc> <path> [--env <e>] [--unauth]` | Sends an authenticated HTTP request using `protectionBypassSecret` from `openbaseManifest`, or omits auth with `--unauth` to test edge blocking. |
| `based service proxy <svc> [--env <e>] [--port 8080]` | Runs `kubectl port-forward` for `private` services, or runs a local reverse proxy that injects `x-openbase-protection-bypass` for `internal` and protected `preview-*` services. |
| `based k8s up \| down \| status \| kubeconfig` | Starts, stops, checks, or prints kubeconfig for a local `kind` cluster (or exports kubeconfig from the platform `k8s.Cluster`). |
| `based sweep [--gcp-project <p>] [--dry-run]` | Deletes expired `openbase-e2e=true` resources in `cloudvoyant-openbase` and leftover E2E manifests; powers both `mise run e2e:sweep` and the hourly CI reaper. |

Inside an application repository, `--project` defaults from `infra/env/Pulumi.yaml` or `infra/shared/Pulumi.yaml` and `--env` defaults to `dev` (or the current branch preview). Outside a repository, pass `--project` and `--env` to inspect any stack in the organization backend.

## References

- [ADR 0001: Kubernetes-native Pulumi components, agent sandbox pools, and GKE cluster primitive](./ADR.md)
- [OpenBase Cross-Stack Lookups and Manifests](../../docs/architecture/scopes.md)
- [OpenBase Architecture Overview](../../docs/architecture/index.md)
