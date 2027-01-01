---
title: Configuring Providers
order: 2
---

# Configuring Providers

OpenBase wraps five cloud, SaaS, and container Pulumi providers: **Google Cloud Platform (`gcp`)**, **Vercel (`vercel`)**, **Neon (`neon`)**, **Kinde (`kinde`)**, and **Kubernetes (`k8s`)**. Each provider authenticates through standard environment variables, kubeconfigs, or Pulumi stack config before you run `pulumi preview` or `pulumi up`.

## Quick reference

| Provider | Environment variables | Pulumi config alternative | Notes |
| --- | --- | --- | --- |
| **GCP** | `GOOGLE_APPLICATION_CREDENTIALS` or Application Default Credentials (`gcloud auth application-default login`), `GOOGLE_PROJECT` | `gcp:project`, `gcp:region` | In CI, prefer Workload Identity Federation (`google-github-actions/auth`) over static JSON keys. |
| **Vercel** | `VERCEL_API_TOKEN` (also falls back to `VERCEL_TOKEN`) | `vercel:apiToken` (secret) | Create a team-scoped token in Vercel Account Settings → Tokens. |
| **Neon** | `NEON_API_KEY` | `neon:apiKey` (secret) | Organization or personal API key from Neon Console → Account Settings → API keys. |
| **Kinde** | Passed into `kinde.AccountArgs.Environments` (commonly via `KINDE_NONPROD_*` / `KINDE_PROD_*` or Pulumi secrets) | `kindeNonProdClientId`, `kindeNonProdClientSecret`, `kindeProdClientId`, `kindeProdClientSecret` | Requires separate M2M Management API credentials for `NonProd` and `Prod` Kinde environments. |
| **Kubernetes** | `KUBECONFIG` (or kubeconfig passed to `k8s.ClusterArgs.Kubeconfig`) | `k8sKubeconfig` (secret) | Works with any CNCF cluster (GKE, EKS, AKS, k3s, or local `kind`) running Envoy Gateway, Knative Serving, and `agent-sandbox`. |

## Google Cloud Platform (`gcp`)

Locally, authenticate with Application Default Credentials:

```sh
gcloud auth application-default login
```

In CI (GitHub Actions), authenticate via GCP Workload Identity Federation so no static service-account JSON keys are stored in secrets.

In `infra/platform/main.go`, register your platform GCP account with `gcp.NewAccount`. Supply optional `OrgID` and `Billing` values so application `infra/shared` stacks can create or adopt dedicated per-product GCP projects without repeating billing metadata (`GCPProjectNumber` auto-resolves from `GCPProject`):

```go
gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
	Org:        "cloudvoyant",
	GCPProject: pulumi.String("devops-466002"),
	OrgID:      "835144495",
	Billing: &gcp.BillingConfig{
		AccountID:       "012DEE-8FDFF0-2C02F1",
		UserMembers:     []string{"github-actions@devops-466002.iam.gserviceaccount.com"}, // optional: grants roles/billing.user for CI-managed product projects
		ViewerMembers:   []string{"github-actions@devops-466002.iam.gserviceaccount.com"}, // optional: grants roles/billing.viewer for CI refresh/preview
		ExportDatasetID: "billing_export", // optional: manages protected BigQuery dataset for Cloud Billing + GKE Cost Allocation
	},
	Location:   "us-east1",
	BaseDomain: "gcp.cloudvoyant.io",
})
```

> **1-click BigQuery Billing Export setup:** Google Cloud does not expose an API for toggling Cloud Billing Export to BigQuery. When you set `Billing.ExportDatasetID` (or `Billing.ImportExportDatasetID`, such as `"devops-466002:billing_export"`), OpenBase enables `bigquery.googleapis.com`, provisions or adopts the protected BigQuery dataset with `pulumi.Protect(true)` and `pulumi.RetainOnDelete(true)`, and exports `billingExportSetupUrl` (`https://console.cloud.google.com/billing/<Billing.AccountID>/export`) so an operator can finish the 1-click Console binding.

### Per-product GCP projects (`infra/shared`)

Products can isolate their GCS buckets, Secret Manager secrets, Artifact Registry repositories, and Cloud Logging buckets inside a dedicated GCP project while still sharing the platform GKE cluster in `devops-466002`.

```mermaid
flowchart LR
  subgraph Platform["Platform GCP Project: devops-466002"]
    Acc["gcp.NewAccount\nOrgID + BillingAccount"]
    GKE["Shared GKE Cluster\nNamespaces: difflab-io-*"]
    Sink["Cloud Logging Sink ($0/mo)\nFilter: k8s_container ^difflab-io-\nHost Exclusion (no double billing)"]
    GKE --> Sink
  end

  subgraph Product["Product GCP Project: difflab-io"]
    Proj["gcp.NewProject\nManagedProject: &ManagedProjectConfig{}\nProtect(true) + RetainOnDelete(true)\nAPIs: storage, secretmanager,\nartifactregistry, logging, iam"]
    AR["Artifact Registry"]
    Bkt["gcp.NewBucket\nProject: gcp.LookupProject(shared, 'gcp')"]
    Sec["Secret Manager"]
    Logs["Cloud Logging _Default Bucket"]
    Proj --> AR
    Proj --> Bkt
    Proj --> Sec
  end

  Acc -->|"Inherits OrgID + Billing.AccountID"| Proj
  Sink -->|"roles/logging.bucketWriter"| Logs
  GKE -.->|"Cross-project Workload Identity"| Bkt
```

Set `ManagedProject: &gcp.ManagedProjectConfig{}` to provision a new product project, or set `ManagedProject: &gcp.ManagedProjectConfig{ImportProjectID: "difflab-io"}` to adopt an existing GCP project. OpenBase always guards managed `organizations.Project` resources with `pulumi.Protect(true)` and `pulumi.RetainOnDelete(true)` so stack teardown can never delete a live GCP project.

```go
// infra/shared/main.go — adopt existing "difflab-io" GCP project, use the shared platform Docker registry, and route cluster pod logs
gcpProj, err := gcp.NewProject(ctx, "gcp", &gcp.ProjectArgs{
	Account:              gcp.LookupAccount(plat, "gcp"),
	ManagedProject:       &gcp.ManagedProjectConfig{ImportProjectID: "difflab-io"}, // or &gcp.ManagedProjectConfig{} for a brand-new project
	SkipArtifactRegistry: true, // inherit platform gcp.Account.RepositoryURL (devops-466002) instead of creating a per-product repo
	ClusterLogs:          &gcp.ClusterLogsConfig{}, // $0/mo sink + target bucketWriter IAM + host exclusion filter
}, pulumi.Protect(true))
```

- **Shared platform Docker registry:** Configure `ArtifactRegistry: &gcp.ArtifactRegistryConfig{...}` on `gcp.NewAccount` in `infra/platform` to provision or adopt a single protected Docker Artifact Registry in `devops-466002` (where GKE nodes pull images natively with zero cross-project IAM), and set `SkipArtifactRegistry: true` on `gcp.NewProject` so product `infra/shared` stacks inherit `Account.RepositoryURL` instead of creating per-product registries.
- **Default APIs:** When `ManagedProject` is set, `gcp.NewProject` enables `storage`, `secretmanager`, `artifactregistry` (omitted when `SkipArtifactRegistry` is `true`), `logging`, and `iam` automatically (override via `ManagedProject.Services`).
- **Adopting manually created resources:** Every non-idempotent GCP resource supports a dedicated `Import*ID` field (`ImportWorkloadIdentityPoolID`, `ImportKeyRingID`, `Billing.ImportExportDatasetID`, `ArtifactRegistry.ImportRepositoryID` on `gcp.AccountArgs`; `ManagedProject.ImportProjectID`, `ImportRepositoryID` on `gcp.ProjectArgs`), while API enablements (`projects.Service`) and IAM member bindings are idempotent in GCP.
- **Folder placement:** Pass `ManagedProject.FolderID` to place a new project under a GCP folder instead of the inherited `OrgID`.
- **Zero-cost log routing:** `ClusterLogs: &gcp.ClusterLogsConfig{}` creates a host-project `logging.ProjectSink` filtering `resource.type="k8s_container" AND resource.labels.namespace_name=~"^<project>-"`, grants the sink writer `roles/logging.bucketWriter` on the product project, and installs a matching host `logging.ProjectExclusion` so logs are billed only once in the product project.

## Vercel (`vercel`)

Export your Vercel API token (or store it in Pulumi config):

```sh
export VERCEL_API_TOKEN="vcp_..."
# or:
pulumi config set --secret vercel:apiToken "vcp_..."
```

> `libs/components/vercel` checks `vercel:apiToken` first, then `VERCEL_API_TOKEN`, then `VERCEL_TOKEN`.

Register your team once in `infra/platform/main.go`:

```go
vercelAcc, err := vercel.NewAccount(ctx, "vercel", &vercel.AccountArgs{
	Org:        "acme",
	TeamID:     "team_123",
	TeamSlug:   "acme",
	BaseDomain: "vercel.acme.io",
})
```

## Neon (`neon`)

Export your Neon API key:

```sh
export NEON_API_KEY="napi_..."
```

Register your Neon organization defaults once in `infra/platform/main.go`:

```go
neonAcc, err := neon.NewAccount(ctx, "neon", &neon.AccountArgs{
	Org:             "acme",
	OrgID:           "org-123",
	DefaultRegionID: "aws-us-east-2",
})
```

## Kinde (`kinde`)

Kinde isolates environments inside a Business account using separate **NonProd** (`dev` + `preview-*`) and **Prod** (`stage` + `prod`) M2M Management API applications. Store the credentials as Pulumi stack secrets on `infra/platform`:

```sh
pulumi config set kindeNonProdDomain "https://acme-dev.kinde.com"
pulumi config set kindeNonProdClientId "<client-id>"
pulumi config set --secret kindeNonProdClientSecret "<client-secret>"

pulumi config set kindeProdDomain "https://acme.kinde.com"
pulumi config set kindeProdClientId "<client-id>"
pulumi config set --secret kindeProdClientSecret "<client-secret>"
```

Wire them into `kinde.NewAccount`:

```go
cfg := config.New(ctx, "")
kindeAcc, err := kinde.NewAccount(ctx, "kinde", &kinde.AccountArgs{
	Org: "acme",
	Environments: map[kinde.EnvironmentTier]kinde.EnvironmentCredentials{
		kinde.NonProd: {
			Domain:       cfg.Require("kindeNonProdDomain"),
			ClientID:     cfg.Require("kindeNonProdClientId"),
			ClientSecret: cfg.RequireSecret("kindeNonProdClientSecret"),
		},
		kinde.Prod: {
			Domain:       cfg.Require("kindeProdDomain"),
			ClientID:     cfg.Require("kindeProdClientId"),
			ClientSecret: cfg.RequireSecret("kindeProdClientSecret"),
		},
	},
})
```

## Kubernetes (`k8s`)

Register one shared cluster or multiple named clusters (`"k8s-nonprod"`, `"k8s-prod"`) in `infra/platform/main.go` using `k8s.NewCluster`:

```go
k8sCluster, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
	Org:        "acme",
	Kubeconfig: cfg.RequireSecret("k8sKubeconfig"),
	BaseDomain: pulumi.String("based.acme.io"),
	InternalAuth: &k8s.AuthConfig{
		OIDC: &k8s.OIDCAuthConfig{
			IssuerURL:    pulumi.String(cfg.Require("staffOidcIssuerUrl")),
			ClientID:     pulumi.String(cfg.Require("staffOidcClientId")),
			ClientSecret: cfg.RequireSecret("staffOidcClientSecret"),
		},
	},
})
```

See [Deploying on Kubernetes](./kubernetes.md) for Gateway, Knative Serving, `agent-sandbox`, and multi-cluster setup.

## Pulumi state backend

Set `PULUMI_BACKEND_URL` (or run `pulumi login`) before running `pulumi` commands:

```sh
export PULUMI_BACKEND_URL="gs://acme-pulumi-state"
# For self-hosted backends with passphrase or KMS secrets:
export PULUMI_CONFIG_PASSPHRASE="..."
```

See [Setting Up an Org Shared Backend](./org-shared-backend.md) for team backend and KMS setup.
