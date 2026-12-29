---
title: GKE Cluster
order: 6
---

# GKE cluster - software architecture

## Overview

`gcp.NewGKECluster` (`core.AccountResource` in `libs/components/gcp/gke_cluster.go`) provisions an organization-level zonal Google Kubernetes Engine (GKE) Standard cluster in `infra/platform` with a dedicated `$0/mo` custom VPC and subnet, GKE Dataplane v2 (`ADVANCED_DATAPATH`), GKE Cost Allocation, `50 GB pd-standard` default node boot disks, Workload Identity Federation, an autoscaling general app node pool, an optional tainted scale-to-zero Spot gVisor sandbox pool (`minNodeCount: 0`), and an optional isolated Cloud DNS ACME challenge zone bound keylessly to `cert-manager`.

## Requirement

- Provision a dedicated custom-mode GCP VPC and regional subnet with Private Google Access and isolated secondary Pod and Service CIDR ranges when `Network` is omitted, or attach to an existing VPC with optional private nodes (`Network.PrivateNodes`).
- Qualify for GCP's free zonal GKE control-plane tier (`Zone`, defaulting to `us-east1-b`) while enforcing explicit `AppPool.MaxNodes` and `SandboxPool.MaxNodes` autoscaling caps, `50 GB pd-standard` default boot disks, GKE Cost Allocation (`costManagementConfig.enabled: true`), and lean telemetry (Managed Service for Prometheus disabled).
- Isolate coding-agent sandboxes on an optional tainted scale-to-zero Spot gVisor node pool (`SandboxPool`, `minNodeCount: 0`, `sandboxType: gvisor`, GKE-managed `sandbox.gke.io/runtime=gvisor:NoSchedule` taint).
- Eliminate static JSON service-account keys via GKE Workload Identity Federation (`<gcp-project>.svc.id.goog`) for both application workloads and optional `cert-manager` DNS-01 ACME challenges (`ACMEDNSZoneName`, scoped strictly to the isolated challenge zone via `dns.DnsManagedZoneIamMember`).
- Export a secret exec-plugin kubeconfig (`gke-gcloud-auth-plugin`), `WorkloadIdentityPool`, `GCPProjectNumber`, `ACMEClusterIssuer`, and `IdentityBroker()` (`GKEWorkloadIdentityBroker`) for cloud-agnostic `k8s.NewCluster` and `k8s.ServiceArgs.IdentityFederations` composition.

## Design

```mermaid
flowchart TD
  subgraph Platform["infra/platform (gcp.NewGKECluster)"]
    APIs["projects.Service\ncompute, container, optional dns"]
    VPC["Custom GCP VPC + Subnet ($0/mo)\nPrivate Google Access + Pod/Service CIDRs"]
    GKE["Zonal GKE Standard Cluster\nDataplane v2 + Cost Allocation + WIF"]
    AppPool["App Node Pool\n50 GB pd-standard, bounded autoscaling"]
    GVisorPool["Optional gVisor Sandbox Pool\nSpot VMs, min=0, tainted, COS_CONTAINERD"]
    ACME["Optional Isolated Cloud DNS Zone\nZone-scoped roles/dns.admin + WIF to cert-manager"]
    K8s["k8s.NewCluster (peer resource)\nEnvoy Gateway + Knative + agent-sandbox"]

    APIs --> VPC --> GKE
    GKE --> AppPool
    GKE --> GVisorPool
    APIs --> ACME
    GKE -->|"Kubeconfig"| K8s
    ACME -.->|"ACMEClusterIssuer"| K8s
  end
```

### Cost and security invariants

| Area | Default | Rationale |
| --- | --- | --- |
| Control plane | Zonal (`us-east1-b`) | Qualifies for GCP free zonal GKE control plane (`$0/mo` for the first zonal cluster per billing account). |
| Networking | Custom VPC + subnet (`10.20.0.0/20`, Pods `10.24.0.0/14`, Services `10.28.0.0/20`, Private Google Access) | `$0/mo` isolation without auto-mode subnets; `ADVANCED_DATAPATH` enforces Kubernetes `NetworkPolicy` natively alongside gVisor. |
| Node disks | `50 GB pd-standard` (`30 GB` in E2E) | Avoids GKE's default `100 GB pd-balanced` per node. |
| Sandbox pool | `minNodeCount: 0`, `Spot: true`, `sandboxType: gvisor`, GKE-managed taint `sandbox.gke.io/runtime=gvisor:NoSchedule` | `$0` idle sandbox compute with kernel-level gVisor isolation. |
| Cost attribution | `costManagementConfig.enabled: true` | Pairs with OpenBase canonical Namespace/Pod labels and `LimitRange` requests for per-project BigQuery/Cloud Billing attribution. |
| Telemetry | `SYSTEM_COMPONENTS` + `WORKLOADS` logs; `managedPrometheus.enabled: false` | Keeps default telemetry spend bounded by convention. |
| Wildcard TLS | Isolated `dns.ManagedZone` + `dns.DnsManagedZoneIamMember` (`roles/dns.admin`) + `serviceaccount.IAMMember` (`roles/iam.workloadIdentityUser`) | Zero static DNS tokens and zero write access to primary production DNS zones (`_acme-challenge` CNAME delegation). |

### Interfaces

```go
gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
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
})

cluster, err := k8s.NewCluster(ctx, "k8s", gke.K8sClusterArgs(&k8s.ClusterArgs{
	BaseDomain: pulumi.String("based.cloudvoyant.io"),
	Gateway: &k8s.GatewayConfig{
		TLSClusterIssuer: "letsencrypt-dns",
	},
	InternalAuth: staffAuth,
}))
```

## References

- [GCP Account and Project](./index.md)
- [GCP API Reference](../../../api/gcp.md)
- [Deploying on Kubernetes](../../../user-guide/kubernetes.md)
- [Testing OpenBase Components](../../../user-guide/testing-components.md)
