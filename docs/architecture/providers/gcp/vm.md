---
title: VM
order: 5
---

# GCP VM - software architecture

## Overview

`gcp.VM` (`core.StatelessResource`) provisions reusable Google Compute Engine VM infrastructure with opinionated defaults: cost-effective `e2-standard-2` compute, `30 GiB` `pd-standard` boot disk, IAP SSH access with optional `TrustedUserCAKeys`, declarative `mise` and `fnox` bootstrap, a Herdr-aware idle auto-shutdown watchdog, and an optional dynamic runner service account for spawning ephemeral VMs from the generated `InstanceTemplate`.

## Requirements

### Functional

- Always provision a runtime VM service account (`roles/secretmanager.secretAccessor`), a tagged SSH firewall (IAP `35.235.240.0/20` by default), and a reusable `compute.InstanceTemplate`.
- Support dynamic VM spawning (`EnableDynamicRunner: true`) by creating a dedicated runner service account with `roles/compute.instanceAdmin.v1` and `roles/iam.serviceAccountUser`.
- Support static single-VM deployments (`ProvisionInstance: true`) alongside the template.
- Apply `MiseToml`, `FnoxToml`, and `ExtraStartupScript` on boot via GCE instance metadata.

### Non-Functional

- Bound generated GCP identifiers to platform limits (30-char service account IDs, 36-char `InstanceTemplate` `NamePrefix`, 63-char labels) so create-before-replace updates do not collide.
- Keep idle auto-shutdown enabled by default (`30` minutes) and prevent shutdown while SSH users, active `tmux` sessions, or Herdr agents (`"agent_status":"working"`) are active.
- Never place plaintext secrets in `FnoxToml` or instance metadata; resolve secrets at runtime through VM ADC using `roles/secretmanager.secretAccessor`.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    Runner["Runner SA (optional)\ncompute.instanceAdmin.v1\niam.serviceAccountUser"] -->|"creates VMs from"| Template["GCE InstanceTemplate\ne2-standard-2 / 30 GiB pd-standard"]
    Template -->|"attaches"| VMSA["VM Runtime SA\nsecretmanager.secretAccessor"]
    VMSA -->|"VM ADC"| SM[("GCP Secret Manager")]
    IAP["IAP / AllowedCIDRs"] -->|"tcp:22 (tagged)"| FW["GCE SSH Firewall"]
    FW --> Template
```

- `libs/components/gcp/vm.go` owns `NewVM`, `RenderVMStartupScript`, resource provisioning, and GCP identifier bounding.
- `images/vm/build-image.sh` and `images/vm/startup-bootstrap.sh` build optional golden Debian 12 GCE images without Packer.

### Defaults

| Setting | Default |
| :--- | :--- |
| `Zone` | `us-central1-a` |
| `MachineType` | `e2-standard-2` |
| `DiskSizeGB` / `DiskType` | `30` / `pd-standard` |
| `ImageFamily` | `debian-cloud/debian-12` |
| `Idle.ShutdownMinutes` | `30` (`<= 0` disables) |
| `SSH.User` / `SSH.Port` | `openbase` / `22` (IAP enabled) |

### Usage

```go
vm, err := gcp.NewVM(ctx, "runner", &gcp.VMArgs{
	Account:             gcpAcc,
	EnableDynamicRunner: true,
	Bootstrap: gcp.VMBootstrapConfig{
		ExtraStartupScript: pulumi.String("echo ready"),
	},
})
```

## References

- [GCP API Reference](../../../api/gcp.md#newvm)
- [GCP Account and Project](./index.md)
- [Cloud Run Service](./cloud-run-service.md)
- [GCS Bucket](./bucket.md)
