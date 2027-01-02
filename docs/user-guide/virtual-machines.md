---
title: Using Virtual Machines
order: 10
---

# Using Virtual Machines

OpenBase splits GCP Compute Engine provisioning into a stateless template (`gcp.NewVMTemplate`) for reusable or dynamically spawned VMs and a stateful instance (`gcp.NewVM`) for long-lived VMs that hold local state and inherit tier-aware deletion protection.

## Choosing between `VMTemplate` and `VM`

| Component | Contract | Use when |
| --- | --- | --- |
| `gcp.NewVMTemplate` | `core.StatelessResource` | You want a reusable GCE `InstanceTemplate`, runtime SA, IAP SSH firewall, and optional dynamic runner SA to spawn ephemeral VMs on demand. |
| `gcp.NewVM` | `core.StatefulResource` | You want a concrete GCE `compute.Instance` with tier-aware `Protect` (`prod`/`stage`), backed by a shared `*VMTemplate` or an inline template. |

## Dynamic ephemeral VMs (`NewVMTemplate`)

Use `EnableDynamicRunner: true` when a control plane (such as a sandbox or agent runner) creates and stops VMs from the template at runtime. Pass a generic `Idle.ActiveCheckCommand` so the idle auto-shutdown watchdog keeps VMs alive while your workload is active:

```go
package main

import (
	"github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		shared, err := components.LookupShared(ctx)
		if err != nil {
			return err
		}

		tmpl, err := gcp.NewVMTemplate(ctx, "runner", &gcp.VMTemplateArgs{
			Project:             gcp.LookupProject(shared, "gcp"),
			EnableDynamicRunner: true,
			SSH: gcp.VMSSHConfig{
				CAPublicKey: pulumi.String("ssh-ed25519 AAAA... user-ca"),
			},
			Idle: gcp.VMIdleConfig{
				ActiveCheckCommand: pulumi.String("test -f /var/run/job-active"),
			},
			Bootstrap: gcp.VMBootstrapConfig{
				MiseToml:           pulumi.String("[tools]\nnode = \"22\"\nuv = \"latest\"\n"),
				FnoxToml:           pulumi.String("[secrets]\nAPI_KEY = { provider = \"gcp-sm\" }\n"),
				ExtraStartupScript: pulumi.String("echo ready"),
			},
		})
		if err != nil {
			return err
		}

		ctx.Export("templateSelfLink", tmpl.InstanceTemplateSelfLink)
		ctx.Export("runnerSA", tmpl.RunnerServiceAccountEmail)
		return nil
	})
}
```

## Stateful concrete VMs (`NewVM`)

Pass an existing `*VMTemplate` to share image, SA, and firewall configuration across instances, or omit `Template` to create one inline:

```go
vm, err := gcp.NewVM(ctx, "workstation", &gcp.VMArgs{
	Template: tmpl,
})
```

On `prod` and `stage` stacks, `gcp.NewVM` enables Pulumi `Protect` by default. Set `Backup: pulumi.BoolRef(false)` to opt out on non-critical stacks.

## Defaults and bootstrap behavior

- **Compute & disk:** `us-central1-a`, `e2-standard-2`, `30 GiB` `pd-standard`, `debian-cloud/debian-12`.
- **Declarative tools (`mise`):** When `Bootstrap.MiseToml` is omitted, OpenBase writes `gcp.DefaultVMMiseToml` into `~/.config/mise/config.toml` and runs `mise install --yes` on boot.
- **Secrets (`fnox` + VM ADC):** The VM runtime service account receives `roles/secretmanager.secretAccessor`. Put only secret references in `Bootstrap.FnoxToml`, never plaintext values.
- **Idle auto-shutdown:** Enabled at `30` minutes by default. The systemd timer resets whenever an SSH user is logged in, a `tmux` client or foreground command is active, or `Idle.ActiveCheckCommand` exits `0`. Set `ShutdownMinutes` to `0` (or negative) to disable.
- **SSH access:** Permits GCP IAP TCP forwarding (`35.235.240.0/20`) on port `22` by default. Add `SSH.AllowedCIDRs` for direct IP access or set `SSH.DisableIAP: true` to remove the IAP range.

## Optional golden images (no Packer)

To speed up cold starts, bake a Debian 12 image with `mise` tools preinstalled using `libs/components/gcp/images/build-image.sh`, then pass the resulting image family to `ImageFamily`:

```sh
./libs/components/gcp/images/build-image.sh \
  --project cloudvoyant-openbase \
  --zone us-central1-a \
  --family openbase-vm-v1 \
  --mise-toml path/to/mise.toml
```

## Structured logging and E2E validation

`NewVMTemplate` and `NewVM` emit structured JSON events (`gcp.vm_template.configured` and `gcp.vm.configured` under logger `openbase.gcp.vm`) during `pulumi preview` and `pulumi up`. Run the standalone live sandbox E2E suite with:

```sh
mise run //e2e/components:e2e gcp_vm
```
