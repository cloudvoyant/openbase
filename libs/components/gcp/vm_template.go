package gcp

import (
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/compute"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/projects"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/serviceaccount"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var _ core.StatelessResource = (*VMTemplate)(nil)

//go:embed vm_startup.sh
var vmStartupScriptTemplate string

const (
	// DefaultVMZone is the default GCE zone for OpenBase VMs.
	DefaultVMZone = "us-central1-a"
	// DefaultVMMachineType is the default GCE machine type for OpenBase VMs.
	DefaultVMMachineType = "e2-standard-2"
	// DefaultVMDiskSizeGB is the default boot disk size in GiB.
	DefaultVMDiskSizeGB = 30
	// DefaultVMDiskType is the default GCE persistent disk type (cost-effective standard PD).
	DefaultVMDiskType = "pd-standard"
	// DefaultVMImage is the fallback GCE base image when ImageFamily is unset.
	DefaultVMImage = "debian-cloud/debian-12"
	// DefaultVMIdleShutdownMinutes is the default idle auto-shutdown timeout in minutes.
	DefaultVMIdleShutdownMinutes = 30
	// DefaultVMSSHUser is the default SSH login user on OpenBase VMs.
	DefaultVMSSHUser = "openbase"
	// DefaultVMSSHPort is the default SSH port on OpenBase VMs.
	DefaultVMSSHPort = 22
	// DefaultVMMiseToml is the default declarative mise.toml applied when Bootstrap.MiseToml is omitted.
	DefaultVMMiseToml = "[tools]\njq = \"latest\"\n"
	// iapSSHRange is Google Cloud Identity-Aware Proxy's TCP forwarding CIDR.
	iapSSHRange = "35.235.240.0/20"
)

// ErrInvalidDiskSize reports a non-positive boot disk size on VMTemplateArgs or VMArgs.
var ErrInvalidDiskSize = errors.New("gcp: vm disk size must be positive")

// VMSSHConfig configures easy SSH access on an OpenBase GCP VM or VMTemplate.
type VMSSHConfig struct {
	// User is the Linux username created for SSH sessions (defaults to "openbase").
	User string
	// Port is the SSH daemon TCP port (defaults to 22).
	Port int
	// CAPublicKey installs OpenSSH TrustedUserCAKeys for short-lived user certificates.
	CAPublicKey pulumi.StringInput
	// DisableIAP disables the default GCP IAP SSH firewall rule (35.235.240.0/20).
	DisableIAP bool
	// AllowedCIDRs adds extra source IP ranges allowed to reach the SSH port.
	AllowedCIDRs []string
}

// VMIdleConfig configures default idle auto-shutdown on an OpenBase GCP VM or VMTemplate.
type VMIdleConfig struct {
	// ShutdownMinutes stops the VM after this many inactive minutes. Nil defaults to 30; <= 0 disables auto-shutdown.
	ShutdownMinutes *int
	// ActiveCheckCommand is an optional shell command run by the idle watchdog; exit 0 marks the VM active.
	ActiveCheckCommand pulumi.StringInput
}

// VMBootstrapConfig configures declarative mise/fnox workstation setup on boot.
type VMBootstrapConfig struct {
	// MiseToml is applied via `mise install` on boot/refresh (defaults to DefaultVMMiseToml when nil).
	MiseToml pulumi.StringInput
	// FnoxToml holds secret references only (never plaintext secrets) resolved via VM ADC.
	FnoxToml pulumi.StringInput
	// ExtraStartupScript appends optional project-specific commands after mise/fnox setup.
	ExtraStartupScript pulumi.StringInput
}

// VMTemplateArgs configures a stateless OpenBase GCP VMTemplate (GCE InstanceTemplate, runtime SA, SSH firewall, and optional dynamic runner SA).
type VMTemplateArgs struct {
	// ProjectName is the logical application/project name for resource naming and labels.
	ProjectName string
	// Repo is the source repository identifier for resource labels.
	Repo string
	// Environment is the deployment environment (dev, stage, prod, preview-*).
	Environment string
	// Account optionally supplies legacy GCP project defaults only when Project is nil.
	//
	// Deprecated: Pass Project (gcp.LookupProject(shared, "gcp")) so VMs target the product's own GCP project (tracked for removal in DIFF-453).
	Account AccountInput
	// Project links the product's shared gcp.Project (or gcp.LookupProject(shared, "gcp")) so VMs are provisioned in the product's dedicated Google Cloud project.
	Project ProjectInput
	// GCPProject overrides the target Google Cloud project ID.
	GCPProject pulumi.StringPtrInput
	// Zone is the default GCE zone associated with this template (defaults to "us-central1-a").
	Zone string
	// Network is the VPC network name (defaults to "default").
	Network string
	// Subnetwork optionally selects a VPC subnetwork.
	Subnetwork pulumi.StringPtrInput
	// MachineType is the GCE machine type (defaults to "e2-standard-2").
	MachineType string
	// DiskSizeGB is the boot disk size in GiB (defaults to 30).
	DiskSizeGB int
	// DiskType is the GCE boot disk type (defaults to "pd-standard").
	DiskType string
	// ImageFamily selects a GCE image family (defaults to debian-cloud/debian-12 when empty).
	ImageFamily pulumi.StringInput
	// SSH configures easy SSH access, TrustedUserCAKeys, and firewall rules.
	SSH VMSSHConfig
	// Idle configures default idle auto-shutdown (30m by default) and optional active check command.
	Idle VMIdleConfig
	// Bootstrap configures mise.toml and optional fnox.toml setup on boot.
	Bootstrap VMBootstrapConfig
	// AssignExternalIP assigns an ephemeral public IP on instances created from this template (defaults to true).
	AssignExternalIP *bool
	// EnableDynamicRunner provisions a runner service account with scoped GCE IAM to start/stop/create VMs dynamically.
	EnableDynamicRunner bool
	// ExtraLabels merges additional GCP labels onto created resources.
	ExtraLabels map[string]string
}

// VMTemplate is the stateless provisioned handle for a reusable GCE InstanceTemplate, runtime SA, SSH firewall, and optional runner SA.
type VMTemplate struct {
	pulumi.ResourceState
	core.StatelessMeta

	// ServiceAccount is the runtime service account attached to VM instances.
	ServiceAccount *serviceaccount.Account
	// RunnerServiceAccount is the optional control-plane SA granted GCE instance lifecycle IAM.
	RunnerServiceAccount *serviceaccount.Account
	// SSHFirewall permits SSH access (IAP and/or AllowedCIDRs) to tagged VMs.
	SSHFirewall *compute.Firewall
	// Template is the reusable GCE InstanceTemplate for dynamic or static provisioning.
	Template *compute.InstanceTemplate

	// Zone is the default GCE zone associated with this template.
	Zone pulumi.StringOutput
	// Network is the VPC network name.
	Network pulumi.StringOutput
	// ImageFamily is the configured source image or image family.
	ImageFamily pulumi.StringOutput
	// InstanceTemplateSelfLink is the self-link of the reusable GCE InstanceTemplate.
	InstanceTemplateSelfLink pulumi.StringOutput
	// ServiceAccountEmail is the VM runtime service account email.
	ServiceAccountEmail pulumi.StringOutput
	// RunnerServiceAccountEmail is the dynamic runner SA email (empty when EnableDynamicRunner is false).
	RunnerServiceAccountEmail pulumi.StringOutput
	// SSHUser is the configured SSH login username.
	SSHUser pulumi.StringOutput
	// SSHPort is the configured SSH TCP port.
	SSHPort pulumi.IntOutput
	// IdleShutdownMinutes is the effective idle auto-shutdown threshold in minutes (0 means disabled).
	IdleShutdownMinutes pulumi.IntOutput

	resolved resolvedVMConfig
}

// NewVMTemplate provisions a stateless OpenBase GCP VMTemplate with default idle auto-shutdown, mise configuration, and easy SSH access.
func NewVMTemplate(ctx *pulumi.Context, name string, args *VMTemplateArgs, opts ...pulumi.ResourceOption) (*VMTemplate, error) {
	if args == nil {
		args = &VMTemplateArgs{}
	}
	if args.DiskSizeGB < 0 {
		return nil, ErrInvalidDiskSize
	}

	name = defaultStr(name, "vm-template")
	res := &VMTemplate{}
	meta, err := core.InitStateless(ctx, "openbase:gcp:VMTemplate", "gcp-vm-template", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
	}, opts...)
	if err != nil {
		return nil, err
	}

	if err := provisionVMTemplateResources(ctx, name, meta, *args, res); err != nil {
		return nil, err
	}

	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"zone":                      res.Zone,
		"network":                   res.Network,
		"imageFamily":               res.ImageFamily,
		"instanceTemplateSelfLink":  res.InstanceTemplateSelfLink,
		"serviceAccountEmail":       res.ServiceAccountEmail,
		"runnerServiceAccountEmail": res.RunnerServiceAccountEmail,
		"sshUser":                   res.SSHUser,
		"sshPort":                   res.SSHPort,
		"idleShutdownMinutes":       res.IdleShutdownMinutes,
	})
}

// RenderVMStartupScript returns the GCE startup script that configures TrustedUserCAKeys, mise/fnox, and idle auto-shutdown.
func RenderVMStartupScript(sshUser string, idleMinutes int, extraScript string) string {
	user := defaultStr(sshUser, DefaultVMSSHUser)
	script := strings.ReplaceAll(vmStartupScriptTemplate, "__SSH_USER__", user)
	script = strings.ReplaceAll(script, "__IDLE_MINUTES__", strconv.Itoa(idleMinutes))
	if strings.TrimSpace(extraScript) != "" {
		script += "\n# Project-specific bootstrap\n" + extraScript + "\n"
	}
	return script
}

// Private helpers ------------------------------------------------------------

type resolvedVMConfig struct {
	gcpProject       pulumi.StringPtrInput
	zone             string
	network          string
	subnetwork       pulumi.StringPtrInput
	machineType      string
	diskSizeGB       int
	diskType         string
	sshUser          string
	sshPort          int
	idleMinutes      int
	sshTag           string
	assignExternalIP bool
	sourceImage      pulumi.StringOutput
	metadata         pulumi.StringMap
	labels           pulumi.StringMap
}

func resolveVMConfig(ctx *pulumi.Context, meta core.ResourceMeta, args VMTemplateArgs) resolvedVMConfig {
	diskSizeGB := args.DiskSizeGB
	if diskSizeGB == 0 {
		diskSizeGB = DefaultVMDiskSizeGB
	}
	sshPort := args.SSH.Port
	if sshPort == 0 {
		sshPort = DefaultVMSSHPort
	}
	idleMinutes := resolveIdleMinutes(args.Idle.ShutdownMinutes)
	sshUser := defaultStr(args.SSH.User, DefaultVMSSHUser)
	sourceImage := pulumi.String(DefaultVMImage).ToStringOutput()
	if args.ImageFamily != nil {
		sourceImage = args.ImageFamily.ToStringOutput()
	}
	assignExternalIP := true
	if args.AssignExternalIP != nil {
		assignExternalIP = *args.AssignExternalIP
	}
	gcpProject, _ := resolveProductGCPProjectWithDefaultShared(ctx, args.Environment, args.GCPProject, args.Project, args.Account) //nolint:staticcheck // Temporary Account compatibility shim (DIFF-453).
	return resolvedVMConfig{
		gcpProject:       gcpProject,
		zone:             defaultStr(args.Zone, DefaultVMZone),
		network:          defaultStr(args.Network, "default"),
		subnetwork:       args.Subnetwork,
		machineType:      defaultStr(args.MachineType, DefaultVMMachineType),
		diskSizeGB:       diskSizeGB,
		diskType:         defaultStr(args.DiskType, DefaultVMDiskType),
		sshUser:          sshUser,
		sshPort:          sshPort,
		idleMinutes:      idleMinutes,
		sshTag:           boundedGCEIdent(meta.CanonicalName, "ssh"),
		assignExternalIP: assignExternalIP,
		sourceImage:      sourceImage,
		metadata:         buildVMMetadata(sshUser, idleMinutes, args),
		labels:           pulumi.ToStringMap(mergeVMLabels(meta, args.ExtraLabels)),
	}
}

func resolveIdleMinutes(v *int) int {
	if v == nil {
		return DefaultVMIdleShutdownMinutes
	}
	if *v < 0 {
		return 0
	}
	return *v
}

func provisionVMTemplateResources(ctx *pulumi.Context, name string, meta core.ResourceMeta, args VMTemplateArgs, res *VMTemplate) error {
	parent := pulumi.Parent(res)
	cfg := resolveVMConfig(ctx, meta, args)
	res.resolved = cfg

	if err := provisionVMServiceAccounts(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}
	if err := provisionVMFirewall(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}
	if err := provisionGCEInstanceTemplate(ctx, name, meta, cfg, res, parent); err != nil {
		return err
	}

	res.Zone = pulumi.String(cfg.zone).ToStringOutput()
	res.Network = pulumi.String(cfg.network).ToStringOutput()
	res.ImageFamily = cfg.sourceImage
	res.SSHUser = pulumi.String(cfg.sshUser).ToStringOutput()
	res.SSHPort = pulumi.Int(cfg.sshPort).ToIntOutput()
	res.IdleShutdownMinutes = pulumi.Int(cfg.idleMinutes).ToIntOutput()

	logGCPJSON(ctx, res, "INFO", "openbase.gcp.vm", "gcp.vm_template.configured", map[string]any{
		"canonical_name":        meta.CanonicalName,
		"environment":           string(meta.Environment),
		"zone":                  cfg.zone,
		"machine_type":          cfg.machineType,
		"disk_size_gb":          cfg.diskSizeGB,
		"disk_type":             cfg.diskType,
		"idle_shutdown_minutes": cfg.idleMinutes,
		"dynamic_runner":        args.EnableDynamicRunner,
	})
	return nil
}

func provisionVMServiceAccounts(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	args VMTemplateArgs,
	res *VMTemplate,
	parent pulumi.ResourceOption,
) error {
	vmSA, err := serviceaccount.NewAccount(ctx, name+"-sa", &serviceaccount.AccountArgs{
		AccountId:   pulumi.String(boundedGCPAccountID(meta.CanonicalName, "vm")),
		DisplayName: pulumi.String(fmt.Sprintf("%s VM runtime", meta.CanonicalName)),
		Project:     cfg.gcpProject,
	}, parent)
	if err != nil {
		return err
	}
	res.ServiceAccount = vmSA
	res.ServiceAccountEmail = vmSA.Email

	if _, err := projects.NewIAMMember(ctx, name+"-vm-sm-accessor", &projects.IAMMemberArgs{
		Project: cfg.gcpProject.ToStringPtrOutput().Elem(),
		Role:    pulumi.String("roles/secretmanager.secretAccessor"),
		Member:  pulumi.Sprintf("serviceAccount:%s", vmSA.Email),
	}, parent); err != nil {
		return err
	}

	res.RunnerServiceAccountEmail = pulumi.String("").ToStringOutput()
	if !args.EnableDynamicRunner {
		return nil
	}
	return provisionVMRunnerSA(ctx, name, meta, cfg, res, parent)
}

func provisionVMRunnerSA(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	res *VMTemplate,
	parent pulumi.ResourceOption,
) error {
	runnerSA, err := serviceaccount.NewAccount(ctx, name+"-runner-sa", &serviceaccount.AccountArgs{
		AccountId:   pulumi.String(boundedGCPAccountID(meta.CanonicalName, "run")),
		DisplayName: pulumi.String(fmt.Sprintf("%s VM dynamic runner", meta.CanonicalName)),
		Project:     cfg.gcpProject,
	}, parent)
	if err != nil {
		return err
	}
	res.RunnerServiceAccount = runnerSA
	res.RunnerServiceAccountEmail = runnerSA.Email

	for suffix, role := range map[string]string{
		"compute-admin": "roles/compute.instanceAdmin.v1",
		"sa-user":       "roles/iam.serviceAccountUser",
	} {
		if _, err := projects.NewIAMMember(ctx, name+"-runner-"+suffix, &projects.IAMMemberArgs{
			Project: cfg.gcpProject.ToStringPtrOutput().Elem(),
			Role:    pulumi.String(role),
			Member:  pulumi.Sprintf("serviceAccount:%s", runnerSA.Email),
		}, parent); err != nil {
			return err
		}
	}
	return nil
}

func provisionVMFirewall(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	args VMTemplateArgs,
	res *VMTemplate,
	parent pulumi.ResourceOption,
) error {
	sourceRanges := buildSSHSourceRanges(args.SSH)
	if len(sourceRanges) == 0 {
		return nil
	}
	fw, err := compute.NewFirewall(ctx, name+"-ssh-fw", &compute.FirewallArgs{
		Name:         pulumi.String(boundedGCEIdent(meta.CanonicalName, "ssh-fw")),
		Project:      cfg.gcpProject,
		Network:      pulumi.String(cfg.network),
		SourceRanges: sourceRanges,
		TargetTags:   pulumi.StringArray{pulumi.String(cfg.sshTag)},
		Allows: compute.FirewallAllowArray{
			&compute.FirewallAllowArgs{
				Protocol: pulumi.String("tcp"),
				Ports:    pulumi.StringArray{pulumi.String(strconv.Itoa(cfg.sshPort))},
			},
		},
	}, parent)
	if err != nil {
		return err
	}
	res.SSHFirewall = fw
	return nil
}

func buildSSHSourceRanges(ssh VMSSHConfig) pulumi.StringArray {
	ranges := make(pulumi.StringArray, 0, 1+len(ssh.AllowedCIDRs))
	if !ssh.DisableIAP {
		ranges = append(ranges, pulumi.String(iapSSHRange))
	}
	for _, cidr := range ssh.AllowedCIDRs {
		if trimmed := strings.TrimSpace(cidr); trimmed != "" {
			ranges = append(ranges, pulumi.String(trimmed))
		}
	}
	return ranges
}

func provisionGCEInstanceTemplate(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	res *VMTemplate,
	parent pulumi.ResourceOption,
) error {
	var accessConfigs compute.InstanceTemplateNetworkInterfaceAccessConfigArray
	if cfg.assignExternalIP {
		accessConfigs = compute.InstanceTemplateNetworkInterfaceAccessConfigArray{
			&compute.InstanceTemplateNetworkInterfaceAccessConfigArgs{},
		}
	}
	tmpl, err := compute.NewInstanceTemplate(ctx, name+"-template", &compute.InstanceTemplateArgs{
		// GCP InstanceTemplate names max out at 63 chars and NamePrefix appends a 26-char unique suffix (max prefix = 37 chars).
		NamePrefix:  pulumi.String(core.BoundedName(meta.CanonicalName, 30) + "-tmpl-"),
		Project:     cfg.gcpProject,
		MachineType: pulumi.String(cfg.machineType),
		Tags:        pulumi.StringArray{pulumi.String(cfg.sshTag)},
		Labels:      cfg.labels,
		Metadata:    cfg.metadata,
		Disks: compute.InstanceTemplateDiskArray{
			&compute.InstanceTemplateDiskArgs{
				SourceImage: cfg.sourceImage,
				AutoDelete:  pulumi.Bool(true),
				Boot:        pulumi.Bool(true),
				DiskSizeGb:  pulumi.Int(cfg.diskSizeGB),
				DiskType:    pulumi.String(cfg.diskType),
			},
		},
		NetworkInterfaces: compute.InstanceTemplateNetworkInterfaceArray{
			&compute.InstanceTemplateNetworkInterfaceArgs{
				Network:       pulumi.String(cfg.network),
				Subnetwork:    cfg.subnetwork,
				AccessConfigs: accessConfigs,
			},
		},
		ServiceAccount: &compute.InstanceTemplateServiceAccountArgs{
			Email:  res.ServiceAccount.Email,
			Scopes: pulumi.StringArray{pulumi.String("https://www.googleapis.com/auth/cloud-platform")},
		},
	}, parent)
	if err != nil {
		return err
	}
	res.Template = tmpl
	res.InstanceTemplateSelfLink = tmpl.SelfLink
	return nil
}

func buildVMMetadata(sshUser string, idleMinutes int, args VMTemplateArgs) pulumi.StringMap {
	extra := pulumi.String("").ToStringOutput()
	if args.Bootstrap.ExtraStartupScript != nil {
		extra = args.Bootstrap.ExtraStartupScript.ToStringOutput()
	}
	startup := extra.ApplyT(func(e string) string {
		return RenderVMStartupScript(sshUser, idleMinutes, e)
	}).(pulumi.StringOutput)

	miseToml := pulumi.StringInput(pulumi.String(DefaultVMMiseToml))
	if args.Bootstrap.MiseToml != nil {
		miseToml = args.Bootstrap.MiseToml
	}

	m := pulumi.StringMap{
		"startup-script":                 startup,
		"openbase-ssh-user":              pulumi.String(sshUser),
		"openbase-idle-shutdown-minutes": pulumi.String(strconv.Itoa(idleMinutes)),
		"openbase-mise-toml":             miseToml,
	}
	if args.Idle.ActiveCheckCommand != nil {
		m["openbase-idle-active-check"] = args.Idle.ActiveCheckCommand
	}
	if args.SSH.CAPublicKey != nil {
		m["openbase-ca-pubkey"] = args.SSH.CAPublicKey
	}
	if args.Bootstrap.FnoxToml != nil {
		m["openbase-fnox-toml"] = args.Bootstrap.FnoxToml
	}
	return m
}

func mergeVMLabels(meta core.ResourceMeta, extra map[string]string) map[string]string {
	out := map[string]string{
		"managed-by": "openbase",
		"openbase":   "vm",
	}
	if meta.Environment != "" {
		out["env"] = sanitizeGCPLabel(string(meta.Environment))
	}
	for k, v := range extra {
		out[sanitizeGCPLabel(k)] = sanitizeGCPLabel(v)
	}
	return out
}

func sanitizeGCPLabel(v string) string {
	s := strings.ToLower(strings.TrimSpace(v))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 63 {
		out = out[:63]
	}
	if out == "" {
		return "default"
	}
	return out
}

func boundedGCPAccountID(canonical, suffix string) string {
	base := sanitizeGCPLabel(canonical)
	base = strings.ReplaceAll(base, "_", "-")
	maxBase := 30 - len(suffix) - 1
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
	}
	if base == "" {
		base = "openbase"
	}
	return base + "-" + suffix
}

func boundedGCEIdent(canonical, suffix string) string {
	base := sanitizeGCPLabel(canonical)
	base = strings.ReplaceAll(base, "_", "-")
	maxBase := 54 - len(suffix) - 1
	if len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
	}
	if base == "" {
		base = "openbase"
	}
	return base + "-" + suffix
}
