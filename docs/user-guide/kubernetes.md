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
    Svc["k8s.NewService\nKnative ksvc (or Deployment)\npublic | authenticated | internal | private\nAllowedProjects + Links"]
    Pool["k8s.NewSandboxPool\nIsolated Sandbox Namespace\nSandboxTemplate + Quota + Egress NetworkPolicy"]
  end

  Cluster -->|"k8s.LookupCluster(plat, alias)"| AutoNS
  AutoNS --> Svc
  Cluster -->|"k8s.LookupCluster(plat, alias)"| Pool
```

## 1. Register a cluster in `infra/platform`

Register your cluster once in `infra/platform/main.go`. `k8s.NewCluster` configures the Pulumi Kubernetes provider, provisions `PublicGateway` (and an optional separate `InternalGateway`), stores org-wide CPU/memory request defaults (`LimitRange`), and publishes cluster-default `InternalAuth` (`oidc`, `jwt`, and `x-openbase-protection-bypass`):

```go
cluster, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
	Org:                  "cloudvoyant",
	Kubeconfig:           cfg.RequireSecret("kubeconfig"),
	BaseDomain:           pulumi.String("gcp.cloudvoyant.io"),
	TLSClusterIssuer:     "letsencrypt-dns",
	DefaultCPURequest:    "100m",
	DefaultMemoryRequest: "256Mi",
	InternalAuth: &k8s.AuthConfig{
		OIDC: &k8s.OIDCAuthConfig{
			IssuerURL:    pulumi.String(cfg.Require("staffOidcIssuerUrl")),
			ClientID:     pulumi.String(cfg.Require("staffOidcClientId")),
			ClientSecret: cfg.RequireSecret("staffOidcClientSecret"),
			RedirectURL:  pulumi.String("https://auth.gcp.cloudvoyant.io/oauth2/callback"),
			CookieDomain: pulumi.String("gcp.cloudvoyant.io"),
		},
		Bypass: &k8s.BypassAuthConfig{
			HeaderName: "x-openbase-protection-bypass",
		},
	},
})
```

- **Bypass secret:** If `InternalAuth.Bypass.Secret` is omitted, OpenBase generates a persistent 32-character secret via `pulumi-random` and exports it as `protectionBypassSecret` in `openbaseManifest`.
- **Optional add-on bootstrap:** Set `InstallAddons: true` to install pinned Apache-2.0 Envoy Gateway, `cert-manager`, Knative Serving (`net-gateway-api`), and `kubernetes-sigs/agent-sandbox` manifests directly through Pulumi. Leave `false` (default) when cluster controllers are managed separately.

## 2. Deploy application services (`k8s.NewService`)

Application stacks never construct a separate Kubernetes environment resource. Pass `Cluster: k8s.LookupCluster(plat, "k8s")` directly into `k8s.NewService`. The first workload in a stack registers one memoized stack-root `Namespace` (`<project>-<env>`), `LimitRange`, and least-privilege baseline RBAC with canonical OpenBase labels (`openbase-project`, `openbase-environment`, `openbase-ephemeral`, `openbase-repo`, `openbase-preview-id`):

```go
web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
	Cluster:       k8s.LookupCluster(plat, "k8s"),
	Image:         pulumi.String(cfg.Require("webImage")),
	Port:          3000,
	Visibility:    k8s.VisibilityPublic,
	CPURequest:    "200m",
	MemoryRequest: "512Mi",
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
| `k8s.VisibilityPrivate` | None (zero `HTTPRoute`) | Ingress `NetworkPolicy` only | Primary `URL` and `Links` target |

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

## 3. Cross-project linking and `AllowedProjects`

Separate OpenBase repositories sharing a Pulumi backend connect cleanly with `openbase.LookupEnv` and `k8s.LookupService`:

```go
// Provider repo (premise-io/infra/env/main.go)
premiseAPI, err := k8s.NewService(ctx, "premise-api", &k8s.ServiceArgs{
	Cluster:         cluster,
	Image:           image,
	Protocol:        k8s.ProtocolH2C,
	Visibility:      k8s.VisibilityPublic,
	AllowedProjects: []string{"difflab-io"},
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

- `AllowedProjects` generates a label-based Kubernetes `NetworkPolicy` matching `openbase-project` and environment tier (`dev` allows both `dev` and `openbase-ephemeral: "true"` for `preview-* -> dev` fallback; `preview-*` allows peer previews for coordinated `WithEnv("preview-pr-99")` testing; `prod`/`stage` allow only their own tier).
- Unauthorized projects not listed in `AllowedProjects` are dropped at L3/L4 by the cluster CNI (`NetworkPolicy`).

## 4. Isolated agent sandbox pools (`k8s.NewSandboxPool`)

Provision isolated agent execution namespaces backed by `kubernetes-sigs/agent-sandbox`:

```go
pool, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
	Cluster:          cluster,
	RuntimeClassName: "gvisor",
	NodeSelector:     map[string]string{"cloud.google.com/gke-sandbox": "true"},
	Tolerations: []k8s.Toleration{
		{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
	},
	BaseImage:    pulumi.String("ghcr.io/cloudvoyant/agent-sandbox:v1"),
	MaxSandboxes: 10,
	IdleTTLSecs:  900,
})
```

Each `SandboxPool` bundles an isolated `Namespace`, `LimitRange`, `ResourceQuota` (`pods: <MaxSandboxes>`), least-privilege `sandbox-runner` `ServiceAccount` (`automountServiceAccountToken: false`, zero access to `secrets`), default-deny ingress + egress-restricted `NetworkPolicy` blocking `169.254.0.0/16` (`169.254.169.254`) and RFC1918 cluster CIDRs, and an `extensions.agents.x-k8s.io/v1beta1` `SandboxTemplate`. Linking `pool` into a service binds `SANDBOX_NAMESPACE`, `SANDBOX_TEMPLATE_NAME`, `SANDBOX_IDLE_TTL_SECS`, and `SANDBOX_MAX_COUNT`.

## 5. Multi-cluster management and graduation path

Start with one shared cluster in `infra/platform` to share control-plane and Load Balancer costs, then scale out without rewriting application stacks:

```mermaid
flowchart LR
  S1["Stage 1: Shared Cluster\ninfra/platform exports 'k8s'\nNamespace isolation + Cost Allocation"] --> S2["Stage 2: Platform Cluster Aliases\ninfra/platform exports 'k8s-nonprod' + 'k8s-prod'\nExplicit k8s.LookupCluster(plat, alias)"]
  S2 --> S3["Stage 3: Dedicated Project Cluster\nApp infra/shared owns k8s.NewCluster\nIdentical k8s.NewService code"]
```

1. **Multiple platform aliases:** Register separate `k8s.NewCluster` calls in `infra/platform` (for example `"k8s-nonprod"` and `"k8s-prod"`, or `"k8s-billing"` in an isolated cloud account) and resolve each explicitly via `k8s.LookupCluster(plat, "k8s-prod")`. Omitting the alias when multiple clusters exist fails fast with `core.ErrAmbiguousResource`.
2. **Project-owned clusters:** Large products or enterprise tenants can call `k8s.NewCluster` directly in `infra/shared` and pass the returned `*k8s.Cluster` into `k8s.NewService` with zero API changes.
3. **Automatic cluster-aware `Links`:** Every `k8s.Service` exports its owning `clusterId` in `openbaseManifest`. When two linked services share the same `clusterId`, `Links` injects cluster-local DNS (`$0` egress). When they run on different clusters, `Links` automatically switches to the target service's HTTPS Gateway URL and rejects cross-cluster links to `VisibilityPrivate` services with `k8s.ErrCrossClusterPrivateLink` during `pulumi preview`.
