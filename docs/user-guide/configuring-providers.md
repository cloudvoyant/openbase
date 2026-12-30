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

In `infra/platform/main.go`, register each GCP project/account with `gcp.NewAccount`:

```go
gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
	Org:        "acme",
	Project:    "acme-cloud",
	Region:     "us-central1",
	BaseDomain: "gcp.acme.io",
})
```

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
