---
title: VM
order: 5
---

# GCP VM and VMTemplate - software architecture

## Overview

OpenBase separates Compute Engine VM provisioning into two resources:

- `gcp.VMTemplate` (`core.StatelessResource`) provisions the reusable GCE `InstanceTemplate`, runtime service account (`roles/secretmanager.secretAccessor`), IAP SSH firewall, declarative `mise`/`fnox` bootstrap (with `DefaultVMMiseToml`), generic idle auto-shutdown watchdog, and optional dynamic runner service account.
- `gcp.VM` (`core.StatefulResource`) provisions a concrete GCE `compute.Instance` with tier-aware deletion protection (`Backup`), backed by a shared or inline `VMTemplate`.

## Requirements

### Functional

- Provision a stateless `VMTemplate` for dynamic ephemeral VM workloads (`EnableDynamicRunner: true`) without creating a static instance.
- Provision a stateful `VM` instance (with `Protect` on `prod`/`stage`) that reuses a `VMTemplate` or creates one inline.
- Apply `MiseToml` (defaulting to `DefaultVMMiseToml`), `FnoxToml`, `Idle.ActiveCheckCommand`, and `ExtraStartupScript` on boot via GCE instance metadata.

### Non-Functional

- Bound generated GCP identifiers to platform limits (30-char service account IDs, 36-char `InstanceTemplate` `NamePrefix`, 63-char labels) so create-before-replace updates do not collide.
- Keep idle auto-shutdown enabled by default (`30` minutes) and prevent shutdown while SSH users, active `tmux` sessions, or a caller-supplied `Idle.ActiveCheckCommand` exits `0`.
- Keep `openbase` vendor-agnostic: never hardcode downstream tool names into the idle watchdog or startup script.
- Never place plaintext secrets in `FnoxToml` or instance metadata; resolve secrets at runtime through VM ADC using `roles/secretmanager.secretAccessor`.

## Design

### Components and Responsibilities

```mermaid
flowchart LR
    Runner["Runner SA (optional)\ncompute.instanceAdmin.v1\niam.serviceAccountUser"] -->|"creates dynamic VMs"| Template["gcp.VMTemplate (Stateless)\ne2-standard-2 / 30 GiB pd-standard"]
    VM["gcp.VM (Stateful)\nconcrete Instance + Protect"] -->|"uses"| Template
    Template -->|"attaches"| VMSA["VM Runtime SA\nsecretmanager.secretAccessor"]
    VMSA -->|"VM ADC"| SM[("GCP Secret Manager")]
    IAP["IAP / AllowedCIDRs"] -->|"tcp:22 (tagged)"| FW["GCE SSH Firewall"]
    FW --> Template
```

- `libs/components/gcp/vm_template.go` + `vm_startup.sh` (`//go:embed`) own `NewVMTemplate`, `RenderVMStartupScript`, and GCP identifier bounding.
- `libs/components/gcp/vm.go` owns stateful `NewVM` and `compute.Instance` provisioning.
- `libs/components/gcp/images/build-image.sh` and `libs/components/gcp/images/startup-bootstrap.sh` build optional golden Debian 12 GCE images via `gcloud` without Packer.

### Defaults

| Setting | Default |
| :--- | :--- |
| `Zone` | `us-central1-a` |
| `MachineType` | `e2-standard-2` |
| `DiskSizeGB` / `DiskType` | `30` / `pd-standard` |
| `ImageFamily` | `debian-cloud/debian-12` |
| `Idle.ShutdownMinutes` | `30` (`<= 0` disables) |
| `Bootstrap.MiseToml` | `DefaultVMMiseToml` (`[tools]\njq = "latest"`) |
| `SSH.User` / `SSH.Port` | `openbase` / `22` (IAP enabled) |

### Usage

```go
// Stateless template for dynamic runners
tmpl, err := gcp.NewVMTemplate(ctx, "runner", &gcp.VMTemplateArgs{
	Project:             gcp.LookupProject(shared, "gcp"),
	EnableDynamicRunner: true,
	Idle: gcp.VMIdleConfig{
		ActiveCheckCommand: pulumi.String("test -f /var/run/job-active"),
	},
})

// Stateful concrete VM reusing the template
vm, err := gcp.NewVM(ctx, "workstation", &gcp.VMArgs{
	Template: tmpl,
})
```

## References

- [GCP API Reference](../../../api/gcp.md#newvmtemplate--newvm)
- [GCP Account and Project](./index.md)
- [Cloud Run Service](./cloud-run-service.md)
- [GCS Bucket](./bucket.md)
