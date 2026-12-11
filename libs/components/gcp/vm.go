package gcp

import (
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/compute"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var _ core.StatefulResource = (*VM)(nil)

// VMArgs configures a stateful OpenBase GCP VM instance backed by a VMTemplate.
type VMArgs struct {
	// VMTemplateArgs provides inline template defaults when Template is nil.
	VMTemplateArgs
	// Template optionally reuses an existing stateless gcp.VMTemplate instead of creating one inline.
	Template *VMTemplate
	// Backup overrides tier-default deletion protection on the VM instance.
	Backup *bool
}

// VM is the stateful provisioned handle for a concrete GCE Instance and its backing VMTemplate.
type VM struct {
	pulumi.ResourceState
	core.StatefulMeta

	// Template is the backing stateless VMTemplate (reused or created inline).
	Template *VMTemplate
	// Instance is the concrete GCE compute.Instance.
	Instance *compute.Instance

	// Zone is the GCE zone where the instance is placed.
	Zone pulumi.StringOutput
	// InstanceName is the concrete GCE instance name.
	InstanceName pulumi.StringOutput
	// InstanceHost is the reachable IP address of the concrete GCE instance.
	InstanceHost pulumi.StringOutput
	// InstanceTemplateSelfLink is the self-link of the backing GCE InstanceTemplate.
	InstanceTemplateSelfLink pulumi.StringOutput
	// ServiceAccountEmail is the VM runtime service account email.
	ServiceAccountEmail pulumi.StringOutput
	// RunnerServiceAccountEmail is the optional dynamic runner SA email.
	RunnerServiceAccountEmail pulumi.StringOutput
	// SSHUser is the configured SSH login username.
	SSHUser pulumi.StringOutput
	// SSHPort is the configured SSH TCP port.
	SSHPort pulumi.IntOutput
	// IdleShutdownMinutes is the effective idle auto-shutdown threshold in minutes.
	IdleShutdownMinutes pulumi.IntOutput
}

// NewVM provisions a stateful GCE compute.Instance backed by a stateless VMTemplate.
func NewVM(ctx *pulumi.Context, name string, args *VMArgs, opts ...pulumi.ResourceOption) (*VM, error) {
	if args == nil {
		args = &VMArgs{}
	}
	if args.DiskSizeGB < 0 {
		return nil, ErrInvalidDiskSize
	}

	name = defaultStr(name, "vm")
	res := &VM{}
	meta, err := core.InitStateful(ctx, "openbase:gcp:VM", "gcp-vm", res, &res.StatefulMeta, core.StatefulSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
		Backup:      args.Backup,
	}, opts...)
	if err != nil {
		return nil, err
	}

	if err := provisionStatefulVM(ctx, name, meta, *args, res); err != nil {
		return nil, err
	}

	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"zone":                      res.Zone,
		"instanceName":              res.InstanceName,
		"instanceHost":              res.InstanceHost,
		"instanceTemplateSelfLink":  res.InstanceTemplateSelfLink,
		"serviceAccountEmail":       res.ServiceAccountEmail,
		"runnerServiceAccountEmail": res.RunnerServiceAccountEmail,
		"sshUser":                   res.SSHUser,
		"sshPort":                   res.SSHPort,
		"idleShutdownMinutes":       res.IdleShutdownMinutes,
	})
}

// Private helpers ------------------------------------------------------------

func provisionStatefulVM(ctx *pulumi.Context, name string, meta core.ResourceMeta, args VMArgs, res *VM) error {
	parent := pulumi.Parent(res)
	tmpl := args.Template
	if tmpl == nil {
		var err error
		tmpl, err = NewVMTemplate(ctx, name+"-tmpl", &args.VMTemplateArgs, parent)
		if err != nil {
			return err
		}
	}
	res.Template = tmpl
	cfg := tmpl.resolved
	if args.Zone != "" {
		cfg.zone = args.Zone
	}

	var instAccessConfigs compute.InstanceNetworkInterfaceAccessConfigArray
	if cfg.assignExternalIP {
		instAccessConfigs = compute.InstanceNetworkInterfaceAccessConfigArray{
			&compute.InstanceNetworkInterfaceAccessConfigArgs{},
		}
	}

	instOpts := []pulumi.ResourceOption{parent}
	if meta.Protected {
		instOpts = append(instOpts, pulumi.Protect(true))
	}

	inst, err := compute.NewInstance(ctx, name+"-instance", &compute.InstanceArgs{
		Name:        pulumi.String(boundedGCEIdent(meta.CanonicalName, "vm")),
		Project:     cfg.gcpProject,
		Zone:        pulumi.String(cfg.zone),
		MachineType: pulumi.String(cfg.machineType),
		Tags:        pulumi.StringArray{pulumi.String(cfg.sshTag)},
		Labels:      cfg.labels,
		Metadata:    cfg.metadata,
		BootDisk: &compute.InstanceBootDiskArgs{
			InitializeParams: &compute.InstanceBootDiskInitializeParamsArgs{
				Image: cfg.sourceImage,
				Size:  pulumi.Int(cfg.diskSizeGB),
				Type:  pulumi.String(cfg.diskType),
			},
		},
		NetworkInterfaces: compute.InstanceNetworkInterfaceArray{
			&compute.InstanceNetworkInterfaceArgs{
				Network:       pulumi.String(cfg.network),
				Subnetwork:    cfg.subnetwork,
				AccessConfigs: instAccessConfigs,
			},
		},
		ServiceAccount: &compute.InstanceServiceAccountArgs{
			Email:  tmpl.ServiceAccountEmail,
			Scopes: pulumi.StringArray{pulumi.String("https://www.googleapis.com/auth/cloud-platform")},
		},
		AllowStoppingForUpdate: pulumi.Bool(true),
	}, instOpts...)
	if err != nil {
		return err
	}

	res.Instance = inst
	res.Zone = pulumi.String(cfg.zone).ToStringOutput()
	res.InstanceName = inst.Name
	res.InstanceHost = extractVMHostIP(inst.NetworkInterfaces)
	res.InstanceTemplateSelfLink = tmpl.InstanceTemplateSelfLink
	res.ServiceAccountEmail = tmpl.ServiceAccountEmail
	res.RunnerServiceAccountEmail = tmpl.RunnerServiceAccountEmail
	res.SSHUser = tmpl.SSHUser
	res.SSHPort = tmpl.SSHPort
	res.IdleShutdownMinutes = tmpl.IdleShutdownMinutes

	logGCPJSON(ctx, res, "INFO", "openbase.gcp.vm", "gcp.vm.configured", map[string]any{
		"canonical_name": meta.CanonicalName,
		"environment":    string(meta.Environment),
		"zone":           cfg.zone,
		"protected":      meta.Protected,
	})
	return nil
}

func extractVMHostIP(nics compute.InstanceNetworkInterfaceArrayOutput) pulumi.StringOutput {
	return nics.ApplyT(func(items []compute.InstanceNetworkInterface) string {
		if len(items) == 0 {
			return ""
		}
		if len(items[0].AccessConfigs) > 0 && items[0].AccessConfigs[0].NatIp != nil && *items[0].AccessConfigs[0].NatIp != "" {
			return *items[0].AccessConfigs[0].NatIp
		}
		if items[0].NetworkIp != nil {
			return *items[0].NetworkIp
		}
		return ""
	}).(pulumi.StringOutput)
}
