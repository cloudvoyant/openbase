---
title: Deploying on Kubernetes
order: 10
---

# Deploying on Kubernetes

`libs/components/k8s` runs OpenBase web apps, HTTP/gRPC APIs, WebSocket/SSE services, and isolated coding-agent sandboxes on any CNCF Kubernetes cluster (GKE, EKS, AKS, k3s, or local `kind`) with 100% commercially permissive licenses (`Apache-2.0`, `MIT`, `BSD`, `ISC`) and zero third-party VPN or mesh SaaS dependencies.

```mermaid
flowchart LR
  subgraph Platform["infra/platform (once per org)"]
    Cluster["k8s.NewCluster\nPublicGateway + optional InternalGateway\nInternalAuth + LimitRange defaults"]
  end

  subgraph Env["infra/env (dev, stage, prod, preview-*)"]
    AutoNS["Auto Stack-Root Namespace\n<project>-<env> + LimitRange + RBAC"]
    Svc["k8s.NewService\nKnative ksvc (or Deployment)\npublic | authenticated | internal | private\nLinks"]
    Pool["k8s.NewSandboxPool\nIsolated Sandbox Namespace\nSandboxTemplate + Quota + Egress NetworkPolicy"]
  end

  Cluster -->|"k8s.LookupCluster(plat, alias)"| AutoNS
  AutoNS --> Svc
  Cluster -->|"k8s.LookupCluster(plat, alias)"| Pool
```

## 1. Provision GKE (`gcp.NewGKECluster`) or register any cluster (`k8s.NewCluster`)

On Google Cloud, provision a dedicated `$0/mo` custom VPC, zonal GKE Standard cluster (free control-plane tier), GKE Cost Allocation, `50 GB pd-standard` boot disks, Workload Identity Federation, scale-to-zero Spot gVisor sandbox pool, and optional keyless ACME Cloud DNS challenge zone in `infra/platform/main.go`:

```go
gkeCluster, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
	Account:         gcpAcc,
	Zone:            "us-east1-b",
	ACMEDNSZoneName: "acme.gcp.cloudvoyant.io",
	AppPool: &gcp.GKENodePoolConfig{
		MachineType: "e2-standard-4",
		MinNodes:    1,
		MaxNodes:    3,
	},
	SandboxPool: &gcp.GKENodePoolConfig{
		MachineType: "e2-standard-4",
		MaxNodes:    4,
	},
}, pulumi.Protect(true))
```

Then register `k8s.NewCluster` (either using `gkeCluster.K8sClusterArgs(...)` or passing any external cluster kubeconfig) to configure `PublicGateway`, optional `InternalGateway`, org-wide CPU/memory `LimitRange` defaults, and cluster-default `InternalAuth` (`oidc`, `jwt`, and `x-openbase-protection-bypass`):

```go
cluster, err := k8s.NewCluster(ctx, "k8s", gkeCluster.K8sClusterArgs(&k8s.ClusterArgs{
	Org:        "cloudvoyant",
	BaseDomain: pulumi.String("based.cloudvoyant.io"),
	Gateway: &k8s.GatewayConfig{
		TLSClusterIssuer: "letsencrypt-dns",
		ExtraDomains:     []string{"difflab.io", "*.difflab.io"},
	},
	InternalAuth: &k8s.AuthConfig{
		OIDC: &k8s.OIDCAuthConfig{
			IssuerURL:    pulumi.String(cfg.Require("staffOidcIssuerUrl")),
			ClientID:     pulumi.String(cfg.Require("staffOidcClientId")),
			ClientSecret: cfg.RequireSecret("staffOidcClientSecret"),
			RedirectURL:  pulumi.String("https://auth.based.cloudvoyant.io/oauth2/callback"),
			CookieDomain: pulumi.String("based.cloudvoyant.io"),
		},
		Bypass: &k8s.BypassAuthConfig{
			HeaderName: "x-openbase-protection-bypass",
		},
	},
}))
```

- **Bypass secret:** If `InternalAuth.Bypass.Secret` is omitted, OpenBase generates a persistent 32-character secret via `pulumi-random` and exports it as `protectionBypassSecret` in `openbaseManifest`.
- **Keyless GCP Workload Identity (`IdentityFederations`):** On GKE, pass `IdentityFederations: []core.IdentityBroker{gcp.LookupGKECluster(plat, "platform-gke").IdentityBroker()}` on `k8s.ServiceArgs` to grant linked `gcp.Bucket` or `gcp.CloudRunService` IAM permissions without static JSON keys.
- **Open by default, opt-in project restriction:** By default (`AllowedProjects` empty), any OpenBase project sharing the backend can deploy services onto the cluster. Set `ClusterArgs.AllowedProjects` to restrict a cluster (for example a dedicated production or billing cluster) to specific project names.

## 2. Deploy application services (`k8s.NewService`)

Application stacks never construct a separate Kubernetes environment resource. Pass `Cluster: k8s.LookupCluster(plat, "k8s")` directly into `k8s.NewService`. The first workload in a stack registers one memoized stack-root `Namespace` (`<project>-<env>`), `LimitRange`, and least-privilege baseline RBAC with canonical OpenBase labels (`openbase-project`, `openbase-environment`, `openbase-ephemeral`, `openbase-repo`, `openbase-preview-id`):

```go
web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster:    k8s.LookupCluster(plat, "k8s"),
	Image:      pulumi.String(cfg.Require("webImage")),
	Port:       3000,
	Visibility: k8s.VisibilityPublic,
	Resources: &k8s.ResourceLimits{
		CPURequest:    "200m",
		MemoryRequest: "512Mi",
	},
	Auth: &k8s.AuthConfig{
		PublicPaths: []string{"/api/webhooks/", "/healthz"},
	},
	Links: []core.Resource{db, artifacts, auth, premiseAPI},
	Secrets: map[string]pulumi.StringInput{
		"SESSION_SECRET": cfg.RequireSecret("sessionSecret"),
	},
})
```

### Visibility and Envoy Gateway protection

| Visibility | Gateway attachment | Gateway auth | Cluster-local DNS |
| --- | --- | --- | --- |
| `k8s.VisibilityPublic` | `PublicGateway` | None on `dev`/`stage`/`prod`; auto-protected on `preview-*` (`ProtectPreviews: true` default) | Available via `Links` |
| `k8s.VisibilityAuthenticated` | `PublicGateway` | Mandatory explicit `ServiceArgs.Auth` (such as Kinde `JWT` on HTTP/1.1 or gRPC `h2c`; fails closed with `ErrAuthRequired`; never inherits staff `Cluster.InternalAuth`) | Available via `Links` |
| `k8s.VisibilityInternal` | `InternalGateway` (or shared `PublicGateway`) | Mandatory Envoy `SecurityPolicy` inheriting `Cluster.InternalAuth` (fails closed with `ErrInternalAuthRequired` if unconfigured) | Available via `Links` |
| `k8s.VisibilityPrivate` | None (zero `HTTPRoute`) | Cluster-local only (unreachable from external Gateways) | Primary `URL` and `Links` target |

For public gRPC or API services that require end-user or CLI Bearer JWT validation (for example Kinde) at the Gateway, use `VisibilityAuthenticated` with `Auth.JWT`:

```go
grpcAPI, err := k8s.NewService(ctx, "grpc-api", &k8s.ServiceArgs{
	Cluster:    k8s.LookupCluster(plat, "k8s"),
	Image:      pulumi.String(cfg.Require("grpcImage")),
	Protocol:   k8s.ProtocolH2C,
	Visibility: k8s.VisibilityAuthenticated,
	Auth: &k8s.AuthConfig{
		JWT: &k8s.JWTAuthConfig{
			IssuerURL: kindeApp.IssuerURL,
			Audiences: []string{"https://api.difflab.io"},
		},
		PublicPaths: []string{"/grpc.health.v1.Health/"},
	},
})
```

When Gateway auth is active, OpenBase emits ordered `HTTPRoute` rules targeting Envoy Gateway `SecurityPolicy` resources:

1. **`PublicPaths` rules** (for example `/healthz`, `/grpc.health.v1.Health/`, `/api/webhooks/`): pass directly to the backend without Gateway auth.
2. **`bypass` rule** (when `Bypass` is configured): matches `x-openbase-protection-bypass` header via `apiKeyAuth` validated against a namespace-scoped Kubernetes `Secret`.
3. **`jwt` rule** (when `JWT` is configured): validates `Authorization: Bearer <token>` against remote JWKS (for JWT-only services without `OIDC`, `jwt` is the catch-all `/` rule so missing or invalid tokens return `401` with zero `302` browser redirects).
4. **`browser` rule** (when `OIDC` is configured): enforces browser OIDC login.

### Knative Serving defaults and `Deployment` fallback

- **Default (`DisableKnative: false`):** Renders a `serving.knative.dev/v1` `Service` (`ksvc`) with `minScale: 1` on `dev`/`stage`/`prod`, `minScale: 0` with `300s` (5-minute) idle retention on `preview-*`, `3600s` streaming/WebSocket timeout, and `http1` or `h2c` (gRPC/ConnectRPC) port protocol.
- **Escape hatch (`DisableKnative: true`):** Renders a standard `apps/v1` `Deployment` and `ClusterIP` `v1` `Service` for clusters without Knative Serving.
- **Direct escape hatches:** Every `*k8s.Service` exports `.Provider` and `.Namespace` so raw `pulumi-kubernetes` resources can live beside it in the same stack.

## 3. Calling services from outside the cluster

### One-time cluster DNS setup

`k8s.NewCluster` creates `PublicGateway`, which causes Envoy Gateway to provision a Kubernetes `LoadBalancer` Service with an external IP. Point a wildcard DNS `A` record for `*.<BaseDomain>` (for example `*.based.cloudvoyant.io`, plus any fixed `OIDC.RedirectURL` host such as `auth.based.cloudvoyant.io`) at that Gateway IP. When `Gateway.TLSClusterIssuer` or `Gateway.TLSSecretName` is set, HTTPS is terminated automatically for every service hostname.

> **Keeping provider domains cleanly separated:** Keep `*.gcp.cloudvoyant.io` for GCP-native Cloud Run (`gcp.CloudLoadBalancer`), `*.vercel.cloudvoyant.io` for Vercel, and `*.based.cloudvoyant.io` for OpenBase Kubernetes clusters so each runtime owns its own wildcard DNS without colliding.

### Vanity domains and downstream CDN (`difflab.io`)

Customer-facing services do not need to expose `*.based.cloudvoyant.io`:

1. Register the vanity apex or wildcard domain in `ClusterArgs.Gateway.ExtraDomains` (for example `[]string{"difflab.io", "*.difflab.io"}`). When `TLSClusterIssuer` is set, `k8s.NewCluster` automatically mints per-domain `cert-manager` `Certificate`s and adds SNI HTTPS listeners on `PublicGateway`.
2. Set `Hostname` (and optional `ExtraHostnames`) on `k8s.NewService` for production:

```go
var prodHost pulumi.StringInput
var extraHosts []string
if ctx.Stack() == "prod" {
	prodHost = pulumi.String("difflab.io")
	extraHosts = []string{"www.difflab.io"}
}
web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster:        k8s.LookupCluster(plat, "k8s-prod"),
	Image:          webImage,
	Hostname:       prodHost,
	ExtraHostnames: extraHosts,
})
```

3. Point `difflab.io` / `www.difflab.io` DNS directly at the cluster's `PublicGateway` IP — or put a downstream CDN/proxy (such as Cloudflare) in front of `PublicGateway` for edge caching and WAF while keeping cluster migrations a simple DNS target swap.

### Direct requests by `Visibility`

```bash
# Public service (dev/stage/prod)
curl https://difflab-io-dev.based.cloudvoyant.io/healthz

# Protected preview-* or internal service (CI / scripts using platform protectionBypassSecret)
curl -H "x-openbase-protection-bypass: $OPENBASE_BYPASS_SECRET" \
  https://difflab-io-pr-42.based.cloudvoyant.io/

# Authenticated public API or gRPC (h2c) service (Bearer JWT from Kinde or M2M issuer)
curl --http2 -H "Authorization: Bearer $ACCESS_TOKEN" \
  https://difflab-io-grpc-api-dev.based.cloudvoyant.io/

# Private service (local debugging only — unreachable from external Gateways)
kubectl port-forward -n difflab-io-dev svc/private-api 8080:80
```

- **Browser access (`preview-*` and `VisibilityInternal`):** Open the `https://<hostname>` URL in a browser to sign in through `InternalAuth.OIDC` (for example Google Workspace). When `OIDC.RedirectURL` and `OIDC.CookieDomain` are set, `openbase.NewManagedCluster` provisions the shared callback `HTTPRoute` + `SecurityPolicy` in `openbase-gateway` (serving `auth.<BaseDomain>/oauth2/callback`) and aligns `oidc.cookieNames.suffix` (default `"openbase"`) across the callback policy and every service `SecurityPolicy`, so one login covers all `*.<BaseDomain>` services.
- **External consumers via `Links`:** When a `vercel.WebApp` or a `k8s.Service` on a different cluster links a `public`, `authenticated`, or `internal` service, `Links` automatically injects its `ExternalURL` (`https://<hostname>`). Linking a `VisibilityPrivate` service from outside its cluster fails fast during `pulumi preview` with `k8s.ErrCrossClusterPrivateLink`.

### Calling and proxying with the `based` CLI

The `based` CLI (`apps/based`, adding `based service` and `based k8s` commands) automates external access using `openbaseManifest` so you do not have to copy kubeconfigs or bypass secrets manually:

```bash
# Inspect service URLs, visibility, namespace, and Gateway auth status
based service ls --project difflab-io --env dev

# Send an authenticated request (auto-injects protectionBypassSecret, or pass --jwt / --unauth)
based service curl web / --env preview-pr-42
based service curl grpc-api / --jwt "$ACCESS_TOKEN"

# Local proxy: auto port-forwards private services, or runs a local bypass-injecting proxy for internal/preview services
based service proxy private-api --env dev --port 8080
based service proxy ops-internal --env dev --port 8081

# Export the platform cluster kubeconfig for direct kubectl access
based k8s kubeconfig --platform
```

## 4. Cross-project linking

Separate OpenBase repositories sharing a Pulumi backend connect cleanly with `openbase.LookupEnv` and `k8s.LookupService`:

```go
// Provider repo (premise-io/infra/env/main.go)
premiseAPI, err := k8s.NewService(ctx, "premise-api", &k8s.ServiceArgs{
	Cluster:    cluster,
	Image:      image,
	Protocol:   k8s.ProtocolH2C,
	Visibility: k8s.VisibilityPublic,
})

// Consumer repo (difflab-io/infra/env/main.go)
premiseEnv, err := openbase.LookupEnv(ctx, "premise-io", openbase.WithEnv(cfg.Get("premiseEnv")))
premiseAPI := k8s.LookupService(premiseEnv, "premise-api")

web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster: cluster,
	Image:   webImage,
	Links:   []core.Resource{premiseAPI}, // binds PREMISE_API_URL automatically
})
```

- `openbase.LookupEnv` maps `prod -> prod`, `stage -> stage`, `dev -> dev`, and `preview-* -> dev` by default (with `openbase.WithEnv("preview-pr-99")` for coordinated cross-repo preview testing).
- When both services share a cluster, `Links` binds cluster-local DNS (`http://<name>.<namespace>.svc.cluster.local`); across different clusters, `Links` binds the external Gateway URL and rejects `VisibilityPrivate` targets with `ErrCrossClusterPrivateLink`.

## 5. Isolated agent sandbox pools (`openbase.NewSandboxPool`)

Provision isolated agent execution namespaces backed by `kubernetes-sigs/agent-sandbox`:

```go
pool, err := openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
	RuntimeClassName: "gvisor",
	NodeSelector:     map[string]string{"openbase.io/pool": "sandbox"},
	Tolerations: []openbase.Toleration{
		{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
	},
	BaseImage: pulumi.String("us-east1-docker.pkg.dev/devops-466002/cloudvoyant-docker-registry/sandbox-runner:latest"),
	Env: map[string]pulumi.StringInput{
		"MISE_YES":                  pulumi.String("1"),
		"MISE_TRUSTED_CONFIG_PATHS": pulumi.String("/workspace"),
	},
	Resources: &openbase.ResourceLimits{
		EphemeralStorageRequest: "2Gi",
		EphemeralStorageLimit:   "10Gi",
	},
	MaxSandboxes: 10,
	IdleTTLSecs:  900,
})
```

Each `SandboxPool` bundles an isolated `Namespace`, `LimitRange` (defaulting to `250m`/`512Mi` requests and `2`/`4Gi` limits for toolchain bootstrapping), `ResourceQuota` (`pods: <MaxSandboxes>`), least-privilege `sandbox-runner` `ServiceAccount` (`automountServiceAccountToken: false`, zero access to `secrets`), default-deny ingress + egress-restricted `NetworkPolicy` blocking `169.254.0.0/16` (`169.254.169.254`) and RFC1918 cluster CIDRs while permitting public HTTPS egress, and an `extensions.agents.x-k8s.io/v1beta1` `SandboxTemplate`. Linking `pool` into a service binds `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, and `SANDBOX_MAX_COUNT`. For `mise`-bootstrapped repositories, build `BaseImage` on a Debian Slim (`glibc`) image with `mise` preinstalled so downloaded tool binaries execute cleanly under gVisor without Alpine `musl` incompatibilities.

## 6. Per-product GCP isolation and shared-cluster log routing

Products running on a shared platform GKE cluster (such as `devops-466002`) can still isolate storage, secrets, container images, and pod logs inside their own GCP project (such as `difflab-io`).

```mermaid
flowchart LR
  subgraph Host["Platform GCP Project: devops-466002"]
    GKE["Shared GKE Cluster\nNamespace: difflab-io-<env>"]
    Sink["Cloud Logging Sink ($0/mo)\nFilter: k8s_container ^difflab-io-\nHost ProjectExclusion"]
    GKE --> Sink
  end

  subgraph Product["Product GCP Project: difflab-io"]
    Proj["gcp.NewProject (infra/shared)\nManagedProject: &ManagedProjectConfig{}\nProtect(true) + RetainOnDelete(true)"]
    Bkt["gcp.NewBucket (infra/env)\nProject: gcp.LookupProject(shared, 'gcp')"]
    Logs["Cloud Logging _Default Bucket"]
    Proj --> Bkt
  end

  Sink -->|"roles/logging.bucketWriter"| Logs
  GKE -.->|"Cross-project Workload Identity\n(zero static JSON keys)"| Bkt
```

1. **Manage or adopt the product GCP project in `infra/shared`:** Set `ManagedProject: &gcp.ManagedProjectConfig{}` (new project) or `ManagedProject: &gcp.ManagedProjectConfig{ImportProjectID: "difflab-io"}` (existing project) plus `ClusterLogs: &gcp.ClusterLogsConfig{}`. OpenBase inherits `OrgID` and `Billing.AccountID` from `gcp.LookupAccount(plat, "gcp")`, protects the project with `pulumi.Protect(true)` and `pulumi.RetainOnDelete(true)`, enables default product APIs (`storage`, `secretmanager`, `artifactregistry`, `logging`, `iam`), and routes `<project>-*` container logs into the product's `_Default` log bucket while excluding them from the host project to prevent double billing.
2. **Target the product project from `infra/env`:** Pass `Project: gcp.LookupProject(shared, "gcp")` into `gcp.NewBucket` and link the bucket into `k8s.NewService` using cloud-agnostic `ServiceAccountAnnotations` (`iam.gke.io/gcp-service-account`) and `IdentityFederations` (`core.IdentityBroker`). OpenBase binds `roles/storage.objectAdmin` onto the product bucket and injects `STORAGE_BUCKET`, `STORAGE_BUCKET_URL`, and `GCP_PROJECT_ID` automatically with zero static JSON keys.

## 7. Multi-cluster management and graduation path

Start with one shared cluster in `infra/platform` to share control-plane and Load Balancer costs, then graduate any product to a dedicated cluster with a 1-line change in `infra/env/main.go` and zero rewrites to services or `Links`.

```mermaid
flowchart LR
  S1["Stage 1: Shared Platform Cluster\ninfra/platform exports 'k8s' (devops-466002)\nProduct GCP project + ClusterLogs enabled\nSame-cluster Links -> cluster-local DNS ($0)"] --> S2["Stage 2: Named Platform Cluster Alias\ninfra/platform exports 'k8s-difflab'\n1-line swap: k8s.LookupCluster(plat, 'k8s-difflab')\nCross-cluster Links -> HTTPS Gateway URL"]
  S2 --> S3["Stage 3: Project-Owned GKE Cluster\ninfra/shared owns GKE inside product GCP project\nSet ClusterLogs: nil (native logs)\nIdentical k8s.NewService + Links code"]
```

### Graduating a product step by step

1. **Option A — Named cluster alias in `infra/platform`:** Register separate `k8s.NewCluster` calls in `infra/platform/main.go` (for example `"k8s-nonprod"` on `nonprod.based.cloudvoyant.io` and `"k8s-prod"` on `prod.based.cloudvoyant.io`, or `"k8s-difflab"`, each with its own wildcard `A` record pointing to its `PublicGateway` IP while sharing `OIDC.CookieDomain: "based.cloudvoyant.io"`). In the product's `infra/env/main.go`, change one line:
   ```go
   // Before (shared platform cluster):
   cluster := k8s.LookupCluster(plat, "k8s")

   // After (dedicated named platform cluster alias):
   cluster := k8s.LookupCluster(plat, "k8s-difflab")
   ```
   Omitting the alias when multiple clusters exist fails fast with `core.ErrAmbiguousResource`.
2. **Option B — Project-owned GKE cluster inside the product's GCP project:** Provision a dedicated GKE cluster inside `infra/shared/main.go` targeting the product's `gcp.NewProject`, and export it via `k8s.NewCluster(ctx, "k8s", ...)`. Switch `infra/env/main.go` to `k8s.LookupCluster(shared, "k8s")`.
3. **Remove the cross-project log sink once logs are native:** When a product runs on a GKE cluster inside its own GCP project, pod logs land natively in the product's Cloud Logging `_Default` bucket. Remove `ClusterLogs` (`ClusterLogs: nil`) on `gcp.NewProject` in `infra/shared/main.go` to cleanly remove the host-project sink, writer IAM binding, and host exclusion filter.
4. **Automatic same-cluster vs. cross-cluster `Links` routing:** Every `k8s.Service` publishes its `clusterId` in `openbaseManifest`.
   - **Same `clusterId`:** `Links` injects cluster-local DNS (`http://<svc>.<ns>.svc.cluster.local`, zero egress cost).
   - **Different `clusterId`:** `Links` automatically switches to the target service's HTTPS Gateway URL without touching application code, and fails fast with `k8s.ErrCrossClusterPrivateLink` during `pulumi preview` if you attempt to link a `k8s.VisibilityPrivate` service across clusters.
