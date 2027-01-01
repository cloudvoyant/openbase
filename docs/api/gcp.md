---
title: GCP
order: 2
---

# GCP API Reference

```go
import "github.com/cloudvoyant/openbase/libs/components/gcp"
```

---

## `NewAccount` / `LookupAccount`

```go
func NewAccount(ctx *pulumi.Context, name string, args *AccountArgs, opts ...pulumi.ResourceOption) (*Account, error)
func LookupAccount(plat *core.ScopeRef, name string) *AccountRef
```

Provisions account-level GCP prerequisites in `infra/platform`: required APIs, Workload Identity Pool, linked OIDC providers, KMS KeyRing, and optional wildcard HTTPS Load Balancer.

### `AccountArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug used in naming and labels. |
| `GCPProject` | `pulumi.StringPtrInput` | No | Target GCP project ID (falls back to Pulumi `gcp:project` config). |
| `GCPProjectNumber` | `string` | No | *Deprecated (`DIFF-453`):* Omit to auto-resolve from `GCPProject` via `organizations.LookupProjectOutput`. |
| `OrgID` | `string` | No | Numeric GCP organization ID (e.g., `"835144495"`) inherited by managed per-product `gcp.Project` stacks. |
| `Billing` | `*BillingConfig` | No | Optional GCP Cloud Billing account ID (`AccountID`, auto-enables `cloudbilling.googleapis.com`), declarative billing IAM members (`UserMembers` for `roles/billing.user`, `ViewerMembers` for `roles/billing.viewer`), and protected BigQuery billing export dataset config (`ExportDatasetID`, `ExportLocation` default `"US"`, `ImportExportDatasetID`). |
| `Budgets` | `[]BudgetSpec` | No | Optional monthly Google Cloud Billing alert budgets (50%/80%/100% spend thresholds) attached to `Billing.AccountID`. |
| `ArtifactRegistry` | `*ArtifactRegistryConfig` | No | Optional shared platform-level Docker Artifact Registry (`RepositoryID`, `Location` default `AccountArgs.Location`, `Description`, `ImportRepositoryID`) always guarded with `Protect(true)` and `RetainOnDelete(true)` so GKE nodes in the platform project pull images natively with zero cross-project IAM. |
| `Location` | `string` | No | Default GCP region (for example `"us-central1"`). |
| `PoolSuffix` | `string` | No | Optional suffix appended to the Workload Identity Pool ID. |
| `Links` | `[]core.OIDCProviderSource` | No | External OIDC issuers (such as `vercel.Account` or `core.GitHubActionsOIDC`) registered on the WIF pool. |
| `BaseDomain` | `string` | No | Base wildcard domain for Cloud Run / Load Balancer routing (e.g., `"gcp.acme.io"`). |
| `EnableLoadBalancer` | `bool` | No | Provisions an account-level wildcard `CloudLoadBalancer` when `true`. |
| `Services` | `[]string` | No | Overrides the default set of enabled GCP APIs. |
| `SkipKeyRing` | `bool` | No | Skips KMS KeyRing creation when `true`. |
| `ImportWorkloadIdentityPoolID` | `string` | No | Existing WIF pool ID to import instead of creating new. |
| `ImportKeyRingID` | `string` | No | Existing KMS KeyRing ID to import. |
| `ExtraLabels` | `map[string]string` | No | Additional GCP resource labels merged with `openbase.io/*` labels. |

### `Account` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `GCPProject` | `pulumi.StringOutput` | Resolved GCP project ID. |
| `GCPProjectNumber` | `pulumi.StringOutput` | Resolved GCP project number. |
| `OrgID` | `pulumi.StringOutput` | Normalized GCP organization ID exported to `openbaseManifest` and `AccountRef`. |
| `BillingAccount` | `pulumi.StringOutput` | Normalized GCP billing account ID exported to `openbaseManifest` and `AccountRef`. |
| `BillingIAMMembers` | `[]*billing.AccountIamMember` | Optional Cloud Billing IAM bindings provisioned from `Billing.UserMembers` and `Billing.ViewerMembers` (`Account` only). |
| `BillingExportDataset` | `*bigquery.Dataset` | Protected BigQuery billing export dataset (`Account` only; `nil` when omitted). |
| `BillingExportDatasetID` | `pulumi.StringOutput` | BigQuery billing export dataset ID exported to `openbaseManifest` and `AccountRef`. |
| `BillingExportSetupURL` | `pulumi.StringOutput` | 1-click Google Cloud Console billing export URL (`https://console.cloud.google.com/billing/<BillingAccount>/export`) because GCP has no API for enabling the billing export toggle itself. |
| `BaseDomain` | `pulumi.StringOutput` | Normalized base domain. |
| `Location` | `pulumi.StringOutput` | Default region. |
| `WorkloadIdentityPoolName` | `pulumi.StringOutput` | Full WIF pool resource name. |
| `OIDCProviderNames` | `map[string]pulumi.StringOutput` | Registered OIDC provider resource names keyed by issuer ID. |
| `KeyRingID` | `pulumi.StringOutput` | Provisioned KMS KeyRing ID. |
| `ArtifactRegistry` | `*artifactregistry.Repository` | Optional shared platform Docker Artifact Registry (`Account` only; `nil` when omitted). |
| `RepositoryID` | `pulumi.StringOutput` | Shared platform Docker Artifact Registry repository ID exported to `openbaseManifest` and `AccountRef`. |
| `RepositoryURL` | `pulumi.StringOutput` | Shared platform Docker registry URL (`<location>-docker.pkg.dev/<project>/<repo>`) exported to `openbaseManifest` and `AccountRef`. |
| `RepositoryLocation` | `pulumi.StringOutput` | GCP region hosting the shared platform Docker Artifact Registry exported to `openbaseManifest` and `AccountRef`. |
| `LoadBalancer` | `*CloudLoadBalancer` | Optional account-level wildcard Load Balancer. |

---

## `NewProject` / `LookupProject`

```go
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error)
func LookupProject(shared *core.ScopeRef, name string) *ProjectRef
```

Provisions a repository's shared Docker Artifact Registry repository in `infra/shared`, with opt-in dedicated per-product GCP project management (`organizations.Project` always guarded by `pulumi.Protect(true)` and `pulumi.RetainOnDelete(true)`), API enablement (`projects.Service`), and `$0/mo` cross-project K8s container log routing (`logging.ProjectSink` + target `roles/logging.bucketWriter` IAM + host `logging.ProjectExclusion`).

### `ProjectArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Overrides `ctx.Project()` in canonical naming. |
| `Repo` | `string` | No | Source repository slug for tags. |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)` (supplies default `GCPProject`, `OrgID`, `BillingAccount`, `BaseDomain`, and log source host project). |
| `GCPProject` | `pulumi.StringPtrInput` | No | Explicit GCP project ID override when `ManagedProject` is `nil`. |
| `Location` | `string` | No | Artifact Registry region override (defaults to `"us-central1"`). |
| `BaseDomain` | `string` | No | Base domain override inherited by environment services. |
| `ImportRepositoryID` | `string` | No | Existing Artifact Registry repository ID to import. |
| `SkipArtifactRegistry` | `bool` | No | When `true`, skips creating a per-product Docker Artifact Registry (and omits `artifactregistry.googleapis.com` from default product APIs) and inherits the shared platform `RepositoryID` and `RepositoryURL` from `Account`. |
| `ManagedProject` | `*ManagedProjectConfig` | No | Opts in to creating or adopting a dedicated `organizations.Project` guarded with `pulumi.Protect(true)` and `pulumi.RetainOnDelete(true)`. Supports `ProjectID`, `DisplayName`, `ImportProjectID`, `OrgID`, `FolderID`, `BillingAccount`, and `Services` (short or full API names; defaults to `storage`, `secretmanager`, `artifactregistry`, `logging`, `iam`, omitting `artifactregistry` when `SkipArtifactRegistry` is `true`). |
| `ClusterLogs` | `*ClusterLogsConfig` | No | Enables a `$0/mo` host-project Cloud Logging sink filtering `resource.type="k8s_container" AND resource.labels.namespace_name=~"^<project>-"`, target `roles/logging.bucketWriter` IAM, and a matching host `logging.ProjectExclusion` (optional `SourceGCPProject` override defaults to `Account.GCPProject`). Fails with `ErrLogSourceProjectRequired` or `ErrLogTargetProjectRequired` if misconfigured. |
| `ExtraLabels` | `map[string]string` | No | Extra GCP labels. |

### `Project` & `ProjectRef` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `GCPProject` | `pulumi.StringOutput` | Effective product GCP project ID (also exported on `ProjectRef` and `openbaseManifest`). |
| `GCPProjectNumber` | `pulumi.StringOutput` | Numeric GCP project number from `ManagedProject` or inherited `Account` (also exported on `ProjectRef` and `openbaseManifest`). |
| `RepositoryID` | `pulumi.StringOutput` | Artifact Registry repository ID. |
| `RepositoryURL` | `pulumi.StringOutput` | Full Docker registry URL (`<location>-docker.pkg.dev/<project>/<repo>`). |
| `BaseDomain` | `pulumi.StringOutput` | Propagated base domain. |
| `LogSinkWriterIdentity` | `pulumi.StringOutput` | Cloud Logging sink writer service account identity (`Project` only; empty unless log routing is enabled). |
| `ManagedProject` | `*organizations.Project` | Managed or imported product GCP project (`Project` only; `nil` when `ProjectArgs.ManagedProject` is `nil`). |
| `EnabledServices` | `[]*projects.Service` | Enabled GCP API resources (`Project` only). |
| `LogSink` / `LogSinkWriterIAM` / `LogExclusion` | `*logging.ProjectSink` / `*projects.IAMMember` / `*logging.ProjectExclusion` | Cross-project K8s log routing resources (`Project` only; `nil` unless log routing is enabled). |

---

## `NewCloudRunService`

```go
func NewCloudRunService(ctx *pulumi.Context, name string, args *CloudRunServiceArgs, opts ...pulumi.ResourceOption) (*CloudRunService, error)
```

Provisions a per-environment Cloud Run v2 service satisfying `core.ServiceResource` with a dedicated service account, Secret Manager secret mounts, Artifact Registry pull IAM, 4-tier `core.Visibility` controls, automatic `Links` IAM + runtime env/secret bindings, and optional custom domain mappings.

### `CloudRunServiceArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)` targeting the product's dedicated GCP project (never falls back to `Account` when set; fails fast with `ErrProjectGCPProjectRequired` if empty). |
| `Account` | `AccountInput` | No | *Deprecated (`DIFF-453`):* Pass `Project: gcp.LookupProject(shared, "gcp")` instead. Used only when `Project` is `nil`. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`dev`, `stage`, `prod`, `preview-<slug>`). |
| `Image` | `pulumi.StringInput` | Yes | Container image URI to deploy. |
| `Visibility` | `core.Visibility` | No | `core.VisibilityPublic` (`"public"`), `core.VisibilityInternal` (`"internal"`), or `core.VisibilityPrivate` (`"private"`). |
| `Ingress` | `string` | No | Explicit Cloud Run ingress override. |
| `Port` | `int` | No | Container listening port (defaults to `8080`). |
| `MinInstances` / `MaxInstances` | `*int` | No | Autoscaling instance bounds. |
| `Command` / `ContainerArgs` | `[]string` | No | Container entrypoint and argument overrides. |
| `Links` | `[]core.Resource` | No | Linked producers (e.g., `neon.Database`, `gcp.Bucket`, `kinde.OidcApp`, peer `ServiceResource`) wired for IAM and default runtime bindings via `ResolveLinks`. |
| `Env` | `map[string]pulumi.StringInput` | No | Plain-text runtime environment variables (override matching `Links` bindings). |
| `Secrets` | `map[string]pulumi.StringInput` | No | Secret values stored in GCP Secret Manager and mounted via `SecretKeyRef` (override matching `Links` bindings). |
| `AllowedMembers` | `[]pulumi.StringInput` | No | Additional IAM members granted `roles/run.invoker`. |
| `BaseDomain` / `Domain` / `Domains` | `string` / `[]string` | No | Custom domain routing configuration. |
| `StartupProbe` / `LivenessProbe` | `*ProbeConfig` | No | HTTP/TCP container health probe settings. |
| `Revision` | `string` | No | Revision label exported as `OB_REVISION`. |
| `ExtraLabels` | `map[string]string` | No | Extra GCP labels. |

### `CloudRunService` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `URL` | `pulumi.StringOutput` | Primary service URL (custom domain if configured, otherwise Cloud Run URI). |
| `RegionalURL` | `pulumi.StringOutput` | Deterministic regional Cloud Run URL. |
| `CustomURL` | `pulumi.StringOutput` | Mapped custom domain URL when configured. |
| `URLs` | `pulumi.StringArrayOutput` | All reachable URLs for this service. |
| `ServiceAccountEmail` | `pulumi.StringOutput` | Dedicated service account email. |

---

## `NewBucket`

```go
func NewBucket(ctx *pulumi.Context, name string, args *BucketArgs, opts ...pulumi.ResourceOption) (*Bucket, error)
```

Provisions a `core.StatefulResource` Google Cloud Storage bucket with tier-aware deletion protection (`prod`/`stage`), unified `core.BranchConfig` eager object seeding (`preview-* <- dev` by default), and `STORAGE_BUCKET` / `STORAGE_BUCKET_URL` / `GCP_PROJECT_ID` link bindings.

### `BucketArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Account` | `AccountInput` | No | *Deprecated (`DIFF-453`):* Pass `Project: gcp.LookupProject(shared, "gcp")` instead. Used only when `Project` is `nil`. |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)` targeting the product's dedicated GCP project while supporting cross-project GKE Workload Identity bindings via `Links` (never falls back to `Account` when set; fails fast with `ErrProjectGCPProjectRequired` if empty). |
| `GCPProject` | `pulumi.StringPtrInput` | No | Explicit GCP project ID override (highest precedence over `Project` and `Account`). |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `Branch` | `*core.BranchConfig` | No | Cross-environment branching and eager seed config (`From`, `StageFrom`, `PreviewFrom`, `Disabled`, `StackRef`, `Source`, `Seed`). |
| `Seed` | `*core.SeedConfig` | No | Temporary deprecated shim for `difflab-io` (use `Branch` and `Branch.Seed`; tracked in `DIFF-451`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection. |
| `ForceDestroy` | `*bool` | No | Overrides bucket `ForceDestroy` behavior (true on `preview-*`, false on `prod`/`stage`). |
| `Location` | `string` | No | GCS bucket location (e.g., `"US"` or `"us-central1"`). |
| `StorageClass` | `string` | No | GCS storage class (defaults to `"STANDARD"`). |
| `BucketNamespace` | `string` | No | Optional global uniqueness namespace prefix. |
| `CORS` | `[]BucketCORSRule` | No | Bucket CORS rules. |
| `ExtraLabels` | `map[string]string` | No | Extra GCP labels. |

### `Bucket` Outputs

| Field | Type | Description |
| --- | --- | --- |
| `BucketName` | `pulumi.StringOutput` | Globally unique GCS bucket name. |
| `BucketURL` | `pulumi.StringOutput` | GCS bucket URL (`gs://<bucket>`). |
| `SeedSource` | `pulumi.StringOutput` | Parent bucket name seeded from (empty when not branched). |

---

## `NewCloudLoadBalancer`

```go
func NewCloudLoadBalancer(ctx *pulumi.Context, name string, args *CloudLoadBalancerArgs, opts ...pulumi.ResourceOption) (*CloudLoadBalancer, error)
```

| Field (`CloudLoadBalancerArgs`) | Type | Required | Description |
| --- | --- | --- | --- |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)`. |
| `BaseDomain` | `string` | Yes | Wildcard domain routed via Serverless NEG URL mask (`*.{BaseDomain}`). |
| `Environment` | `string` | No | Overrides `ctx.Stack()`. |
| `GCPProject` | `pulumi.StringPtrInput` | No | Explicit GCP project ID override. |
| `Location` | `string` | No | Serverless NEG region. |
| `ExtraLabels` | `map[string]string` | No | Extra GCP labels. |

Outputs: `IPAddress`, `DnsAuthRecordName`, `DnsAuthRecordData`, `URLMask`.

---

## `NewVMTemplate` & `NewVM`

```go
func NewVMTemplate(ctx *pulumi.Context, name string, args *VMTemplateArgs, opts ...pulumi.ResourceOption) (*VMTemplate, error)
func NewVM(ctx *pulumi.Context, name string, args *VMArgs, opts ...pulumi.ResourceOption) (*VM, error)
func RenderVMStartupScript(sshUser string, idleMinutes int, extraScript string) string
```

- `NewVMTemplate` (`core.StatelessResource`) provisions a reusable GCE `InstanceTemplate`, runtime service account (`roles/secretmanager.secretAccessor`), IAP SSH firewall, declarative `mise`/`fnox` bootstrap (with `DefaultVMMiseToml` when `MiseToml` is omitted), generic idle auto-shutdown watchdog, and optional dynamic runner service account (`EnableDynamicRunner`).
- `NewVM` (`core.StatefulResource`) provisions a concrete GCE `compute.Instance` with tier-aware deletion protection (`Backup`), reusing an existing `*VMTemplate` or creating one inline from `VMTemplateArgs`.

### `VMTemplateArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `ProjectName` | `string` | No | Logical application/project name for resource naming and labels. |
| `Repo` | `string` | No | Source repository identifier for labels. |
| `Environment` | `string` | No | Overrides `ctx.Stack()` (`dev`, `stage`, `prod`, `preview-<slug>`). |
| `Account` | `AccountInput` | No | *Deprecated (`DIFF-453`):* Pass `Project: gcp.LookupProject(shared, "gcp")` instead. Used only when `Project` is `nil`. |
| `Project` | `ProjectInput` | No | `*Project` or `LookupProject(shared, name)` targeting the product's dedicated GCP project (never falls back to `Account` when set; fails fast with `ErrProjectGCPProjectRequired` if empty). |
| `GCPProject` | `pulumi.StringPtrInput` | No | Explicit GCP project ID override. |
| `Zone` | `string` | No | GCE zone (defaults to `"us-central1-a"`). |
| `Network` / `Subnetwork` | `string` / `pulumi.StringPtrInput` | No | VPC network (defaults to `"default"`) and optional subnetwork. |
| `MachineType` | `string` | No | GCE machine type (defaults to `"e2-standard-2"`). |
| `DiskSizeGB` / `DiskType` | `int` / `string` | No | Boot disk size in GiB (defaults to `30`) and type (defaults to `"pd-standard"`). |
| `ImageFamily` | `pulumi.StringInput` | No | Source image or image family (defaults to `"debian-cloud/debian-12"`). |
| `SSH` | `VMSSHConfig` | No | SSH user (`"openbase"`), port (`22`), `CAPublicKey`, `DisableIAP`, and `AllowedCIDRs`. |
| `Idle` | `VMIdleConfig` | No | `ShutdownMinutes` (`nil` defaults to `30`; `<= 0` disables) and optional `ActiveCheckCommand` shell probe (exit `0` marks the VM active). |
| `Bootstrap` | `VMBootstrapConfig` | No | `MiseToml` (defaults to `DefaultVMMiseToml`), `FnoxToml` (secret refs resolved via VM ADC), and `ExtraStartupScript`. |
| `AssignExternalIP` | `*bool` | No | Assigns an ephemeral external IP (defaults to `true`). |
| `EnableDynamicRunner` | `bool` | No | Provisions a runner SA with `roles/compute.instanceAdmin.v1` and `roles/iam.serviceAccountUser`. |
| `ExtraLabels` | `map[string]string` | No | Additional GCP labels merged onto created resources. |

### `VMArgs`

Embeds `VMTemplateArgs` plus:

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Template` | `*VMTemplate` | No | Existing stateless `VMTemplate` to reuse (created inline when `nil`). |
| `Backup` | `*bool` | No | Overrides tier-default deletion protection (`Protect`) on the GCE instance. |

### Outputs (`VMTemplate` & `VM`)

| Field | Type | Description |
| --- | --- | --- |
| `InstanceTemplateSelfLink` | `pulumi.StringOutput` | Self-link of the reusable GCE `InstanceTemplate`. |
| `ServiceAccountEmail` | `pulumi.StringOutput` | Runtime VM service account email (granted `roles/secretmanager.secretAccessor`). |
| `RunnerServiceAccountEmail` | `pulumi.StringOutput` | Dynamic runner service account email (empty when `EnableDynamicRunner` is `false`). |
| `InstanceName` / `InstanceHost` | `pulumi.StringOutput` | Concrete GCE instance name and IP (`VM` only). |
| `Zone` / `Network` / `ImageFamily` | `pulumi.StringOutput` | Effective placement and image configuration. |
| `SSHUser` / `SSHPort` | `pulumi.StringOutput` / `pulumi.IntOutput` | Effective SSH login user and port. |
| `IdleShutdownMinutes` | `pulumi.IntOutput` | Effective idle auto-shutdown timeout in minutes (`0` means disabled). |

---

---

## `NewGKECluster` / `LookupGKECluster`

```go
func NewGKECluster(ctx *pulumi.Context, name string, args *GKEClusterArgs, opts ...pulumi.ResourceOption) (*GKECluster, error)
func LookupGKECluster(plat *core.ScopeRef, name ...string) *GKEClusterRef
```

Provisions an account-level zonal GKE Standard cluster (`core.AccountResource`) in `infra/platform` using OpenBase conventions: a dedicated `$0/mo` custom VPC and subnet (Private Google Access and isolated Pod/Service CIDRs), GKE Dataplane v2 (`ADVANCED_DATAPATH`), GKE Cost Allocation, lean telemetry (Managed Prometheus disabled), `50 GB pd-standard` default node boot disks, an autoscaling general app node pool, an optional tainted scale-to-zero Spot gVisor sandbox pool (`minNodeCount: 0`), Workload Identity Federation, and an optional isolated Cloud DNS ACME challenge zone bound keylessly to `cert-manager/cert-manager`.

### `GKEClusterArgs`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `Org` | `string` | No | Organization slug used in canonical naming and labels. |
| `Account` | `AccountInput` | No | `*Account` or `LookupAccount(plat, name)` supplying project ID, project number, and base domain defaults. |
| `GCPProject` / `GCPProjectNumber` | `pulumi.StringPtrInput` / `string` | No | Explicit GCP project ID and numeric project number overrides. |
| `Zone` | `string` | No | GCP zone for the zonal GKE Standard cluster (defaults to `"us-east1-b"`). |
| `Network` | `*GKENetworkConfig` | No | Optionally reuses an existing VPC (`NetworkName`, `SubnetworkName`) or enables `PrivateNodes`; omit to provision a dedicated `$0/mo` custom VPC + subnet with Private Google Access. |
| `ACMEDNSZoneName` | `string` | No | Optional isolated Cloud DNS challenge zone (e.g. `"acme.gcp.cloudvoyant.io"`) bound keylessly to `cert-manager/cert-manager` via Workload Identity (exports `ACMEClusterIssuer: "letsencrypt-dns"`). |
| `AppPool` | `*GKENodePoolConfig` | No | General app node pool sizing and Spot override (defaults: `"e2-standard-2"`, `MinNodes: 1`, `MaxNodes: max(min, 3)`, `DiskSizeGB: 50`, on-demand). |
| `SandboxPool` | `*GKENodePoolConfig` | No | Enables the tainted scale-to-zero gVisor sandbox node pool when non-nil (`minNodeCount: 0`; pass `&GKENodePoolConfig{}` for defaults: `"e2-standard-4"`, `MaxNodes: 4`, `DiskSizeGB: 50`, Spot `true`). |
| `ExtraLabels` | `map[string]string` | No | Additional GCP labels (such as `openbase-e2e` and `openbase-expires-at` TTL tags). |

### `GKENetworkConfig`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `NetworkName` | `string` | No | Existing VPC network name to attach instead of provisioning a dedicated custom VPC. |
| `SubnetworkName` | `string` | No | Existing subnetwork name inside `NetworkName`. |
| `PrivateNodes` | `bool` | No | Enables private node addressing (`privateClusterConfig`) using OpenBase's `/28` master CIDR (`172.16.0.0/28`). |

### `GKENodePoolConfig`

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `MachineType` | `string` | No | Compute Engine machine type (`"e2-standard-2"` for `AppPool`, `"e2-standard-4"` for `SandboxPool`). |
| `MinNodes` | `int` | No | Minimum nodes for `AppPool` (defaults to `1`; ignored on `SandboxPool`, which is always scale-to-zero). |
| `MaxNodes` | `int` | No | Maximum autoscaling nodes (`max(MinNodes, 3)` for `AppPool`, `4` for `SandboxPool`). |
| `DiskSizeGB` | `int` | No | `pd-standard` boot disk size in GiB (defaults to `50`; use `30` in compact E2E sandboxes). |
| `Spot` | `*bool` | No | Enables GCE Spot VMs (defaults to `false` for `AppPool` and `true` for `SandboxPool`). |

### `GKECluster` Outputs & Helpers

| Member | Type | Description |
| --- | --- | --- |
| `ClusterName` / `Zone` / `Region` | `pulumi.StringOutput` | Provisioned GKE cluster name, zone, and derived region. |
| `NetworkName` / `SubnetworkName` | `pulumi.StringOutput` | Dedicated custom or reused VPC network and subnetwork names. |
| `Endpoint` / `ClusterCACertificate` | `pulumi.StringOutput` | GKE API server endpoint and base64 CA certificate. |
| `Kubeconfig` | `pulumi.StringOutput` (secret) | Exec-plugin kubeconfig YAML (`gke-gcloud-auth-plugin`) ready for `k8s.NewCluster`. |
| `WorkloadIdentityPool` / `GCPProjectNumber` | `pulumi.StringOutput` | `<gcp-project>.svc.id.goog` pool and numeric project number for keyless GCP `Links`. |
| `ACMEClusterIssuer` / `ACMEDNSZoneName` / `ACMEDNSNameServers` / `ACMEServiceAccountEmail` | `pulumi.StringOutput` / `pulumi.StringArrayOutput` | Keyless ACME DNS-01 issuer metadata and NS delegation targets. |
| `K8sClusterArgs(overrides *k8s.ClusterArgs) *k8s.ClusterArgs` | method | Pre-populates `Kubeconfig` on a cloud-agnostic `k8s.ClusterArgs` for `k8s.NewCluster`. |
| `IdentityBroker() GKEWorkloadIdentityBroker` | method | Returns a `core.IdentityBroker` (also available on `*GKEClusterRef`) for `k8s.ServiceArgs.IdentityFederations`, translating Kubernetes ServiceAccounts into keyless GKE Workload Identity IAM principals for GCP `Links`. |

---

## `WIFBroker` & `NewFederatedIdentity`

```go
func NewFederatedIdentity(ctx *pulumi.Context, name string, args *FederatedIdentityArgs, opts ...pulumi.ResourceOption) (*FederatedIdentity, error)
```

Both implement `core.IdentityBroker` to broker external OIDC workloads (such as `vercel.WebApp`) into short-lived federated GCP service accounts without static JSON keys. Use `gcp.WIFBroker{Account: gcp.LookupAccount(plat, "gcp")}` (or `gcpAcc.WIFBroker()`) inside `vercel.WebAppArgs.Brokers`.
