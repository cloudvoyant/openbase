package gcp

import (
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

var _ core.StatelessResource = (*VM)(nil)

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
	// iapSSHRange is Google Cloud Identity-Aware Proxy's TCP forwarding CIDR.
	iapSSHRange = "35.235.240.0/20"
)

// ErrInvalidDiskSize reports a non-positive boot disk size on VMArgs.
var ErrInvalidDiskSize = errors.New("gcp: vm disk size must be positive")

// VMSSHConfig configures easy SSH access on an OpenBase GCP VM.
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

// VMIdleConfig configures default idle auto-shutdown on an OpenBase GCP VM.
type VMIdleConfig struct {
	// ShutdownMinutes stops the VM after this many inactive minutes. Nil defaults to 30; <= 0 disables auto-shutdown.
	ShutdownMinutes *int
}

// VMBootstrapConfig configures declarative mise/fnox workstation setup on boot.
type VMBootstrapConfig struct {
	// MiseToml is applied via `mise install` on boot/refresh.
	MiseToml pulumi.StringInput
	// FnoxToml holds secret references only (never plaintext secrets) resolved via VM ADC.
	FnoxToml pulumi.StringInput
	// ExtraStartupScript appends optional project-specific commands after mise/fnox setup.
	ExtraStartupScript pulumi.StringInput
}

// VMArgs configures a generic OpenBase GCP VM primitive with default idle auto-shutdown, mise setup, and easy SSH access.
type VMArgs struct {
	// ProjectName is the logical application/project name for resource naming and labels.
	ProjectName string
	// Repo is the source repository identifier for resource labels.
	Repo string
	// Environment is the deployment environment (dev, stage, prod, preview-*).
	Environment string
	// Account optionally supplies GCP project defaults from an infra/platform gcp.Account.
	Account AccountInput
	// GCPProject overrides the target Google Cloud project ID.
	GCPProject pulumi.StringPtrInput
	// Zone is the GCE zone (defaults to "us-central1-a").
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
	// Idle configures default idle auto-shutdown (30m by default).
	Idle VMIdleConfig
	// Bootstrap configures mise.toml and optional fnox.toml setup on boot.
	Bootstrap VMBootstrapConfig
	// ProvisionInstance creates a concrete static GCE Instance in addition to the reusable InstanceTemplate.
	ProvisionInstance bool
	// AssignExternalIP assigns an ephemeral public IP on the VM (defaults to true when ProvisionInstance is set and AssignExternalIP is nil).
	AssignExternalIP *bool
	// EnableDynamicRunner provisions a runner service account with scoped GCE IAM to start/stop/create VMs dynamically.
	EnableDynamicRunner bool
	// ExtraLabels merges additional GCP labels onto created resources.
	ExtraLabels map[string]string
}

// VM is the provisioned handle for an OpenBase GCP VM primitive, its template, SSH firewall, and optional runner SA.
type VM struct {
	pulumi.ResourceState
	core.StatelessMeta

	// ServiceAccount is the runtime service account attached to VM instances.
	ServiceAccount *serviceaccount.Account
	// RunnerServiceAccount is the optional control-plane SA granted GCE instance lifecycle IAM.
	RunnerServiceAccount *serviceaccount.Account
	// SSHFirewall permits SSH access (IAP and/or AllowedCIDRs) to tagged VMs.
	SSHFirewall *compute.Firewall
	// Template is the reusable GCE InstanceTemplate for dynamic provisioning.
	Template *compute.InstanceTemplate
	// Instance is the optional concrete GCE Instance provisioned when ProvisionInstance is true.
	Instance *compute.Instance

	// Zone is the GCE zone where instances are placed.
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
	// InstanceName is the concrete GCE instance name (empty when ProvisionInstance is false).
	InstanceName pulumi.StringOutput
	// InstanceHost is the reachable IP address of the concrete GCE instance (empty when ProvisionInstance is false).
	InstanceHost pulumi.StringOutput
	// SSHUser is the configured SSH login username.
	SSHUser pulumi.StringOutput
	// SSHPort is the configured SSH TCP port.
	SSHPort pulumi.IntOutput
	// IdleShutdownMinutes is the effective idle auto-shutdown threshold in minutes (0 means disabled).
	IdleShutdownMinutes pulumi.IntOutput
}

// NewVM provisions generic OpenBase GCP VM primitives with default idle auto-shutdown, mise configuration, and easy SSH access.
func NewVM(ctx *pulumi.Context, name string, args *VMArgs, opts ...pulumi.ResourceOption) (*VM, error) {
	if args == nil {
		args = &VMArgs{}
	}
	if args.DiskSizeGB < 0 {
		return nil, ErrInvalidDiskSize
	}

	name = defaultStr(name, "vm")
	res := &VM{}
	meta, err := core.InitStateless(ctx, "openbase:gcp:VM", "gcp-vm", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
	}, opts...)
	if err != nil {
		return nil, err
	}

	if err := provisionVM(ctx, name, meta, *args, res); err != nil {
		return nil, err
	}

	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"zone":                      res.Zone,
		"network":                   res.Network,
		"imageFamily":               res.ImageFamily,
		"instanceTemplateSelfLink":  res.InstanceTemplateSelfLink,
		"serviceAccountEmail":       res.ServiceAccountEmail,
		"runnerServiceAccountEmail": res.RunnerServiceAccountEmail,
		"instanceName":              res.InstanceName,
		"instanceHost":              res.InstanceHost,
		"sshUser":                   res.SSHUser,
		"sshPort":                   res.SSHPort,
		"idleShutdownMinutes":       res.IdleShutdownMinutes,
	})
}

// RenderVMStartupScript returns the GCE startup script that configures TrustedUserCAKeys, mise/fnox, and idle auto-shutdown.
func RenderVMStartupScript(sshUser string, idleMinutes int, extraScript string) string {
	user := defaultStr(sshUser, DefaultVMSSHUser)
	var b strings.Builder
	b.WriteString("#!/usr/bin/env bash\nset -euo pipefail\n")
	b.WriteString("META_URL=\"http://metadata.google.internal/computeMetadata/v1/instance/attributes\"\n")
	b.WriteString("meta() { curl -fsS -H \"Metadata-Flavor: Google\" \"${META_URL}/$1\" 2>/dev/null || true; }\n")
	fmt.Fprintf(&b, "SSH_USER=\"$(meta openbase-ssh-user)\"; SSH_USER=\"${SSH_USER:-%s}\"\n", user)
	fmt.Fprintf(&b, "IDLE_MINUTES=\"$(meta openbase-idle-shutdown-minutes)\"; IDLE_MINUTES=\"${IDLE_MINUTES:-%d}\"\n", idleMinutes)
	b.WriteString(`CA_PUBKEY="$(meta openbase-ca-pubkey)"
MISE_TOML="$(meta openbase-mise-toml)"
FNOX_TOML="$(meta openbase-fnox-toml)"
if ! id -u "${SSH_USER}" >/dev/null 2>&1; then
  useradd -m -s /bin/bash "${SSH_USER}"
  printf '%s ALL=(ALL) NOPASSWD:ALL\n' "${SSH_USER}" > "/etc/sudoers.d/90-${SSH_USER}"
  chmod 0440 "/etc/sudoers.d/90-${SSH_USER}"
fi
USER_HOME="$(getent passwd "${SSH_USER}" | cut -d: -f6)"
if [[ -n "${CA_PUBKEY}" ]]; then
  printf '%s\n' "${CA_PUBKEY}" > /etc/ssh/trusted_user_ca.pub
  printf 'TrustedUserCAKeys /etc/ssh/trusted_user_ca.pub\nPubkeyAuthentication yes\nPasswordAuthentication no\n' > /etc/ssh/sshd_config.d/90-openbase-ca.conf
  systemctl reload ssh || systemctl reload sshd || true
fi
if [[ ! -x "${USER_HOME}/.local/bin/mise" ]] && ! command -v mise >/dev/null 2>&1; then
  su - "${SSH_USER}" -c 'curl -fsSL https://mise.run | sh'
fi
mkdir -p "${USER_HOME}/.config/mise"
if [[ -n "${MISE_TOML}" ]]; then
  printf '%s\n' "${MISE_TOML}" > "${USER_HOME}/.config/mise/config.toml"
  chown -R "${SSH_USER}:${SSH_USER}" "${USER_HOME}/.config/mise"
  su - "${SSH_USER}" -c 'export PATH="$HOME/.local/bin:$PATH"; mise trust "$HOME/.config/mise/config.toml" && mise install --yes'
fi
if [[ -n "${FNOX_TOML}" ]]; then
  printf '%s\n' "${FNOX_TOML}" > "${USER_HOME}/fnox.toml"
  chown "${SSH_USER}:${SSH_USER}" "${USER_HOME}/fnox.toml"
fi
if [[ "${IDLE_MINUTES}" =~ ^[0-9]+$ ]] && (( IDLE_MINUTES > 0 )); then
  cat > /usr/local/bin/openbase-idle-watchdog.sh <<'WATCHDOG'
#!/usr/bin/env bash
set -euo pipefail
STATE="/var/run/openbase-last-active"
NOW="$(date +%s)"
active=0
if who | grep -q .; then active=1; fi
if pgrep -x tmux >/dev/null 2>&1; then
  if tmux list-clients 2>/dev/null | grep -q .; then active=1; fi
  if tmux list-panes -a -F '#{pane_current_command}' 2>/dev/null | grep -qvE '^(bash|zsh|sh|fish)$'; then active=1; fi
fi
if command -v herdr >/dev/null 2>&1 && herdr agent list 2>/dev/null | grep -q '"agent_status":"working"'; then active=1; fi
if (( active == 1 )) || [[ ! -f "${STATE}" ]]; then echo "${NOW}" > "${STATE}"; exit 0; fi
if (( NOW - $(cat "${STATE}") >= ${1:-30} * 60 )); then systemctl poweroff; fi
WATCHDOG
  chmod 0755 /usr/local/bin/openbase-idle-watchdog.sh
  printf '[Unit]\nDescription=OpenBase VM Idle Watchdog\n[Service]\nType=oneshot\nExecStart=/usr/local/bin/openbase-idle-watchdog.sh %s\n' "${IDLE_MINUTES}" > /etc/systemd/system/openbase-idle-shutdown.service
  printf '[Unit]\nDescription=OpenBase VM Idle Watchdog Timer\n[Timer]\nOnBootSec=5min\nOnUnitActiveSec=1min\n[Install]\nWantedBy=timers.target\n' > /etc/systemd/system/openbase-idle-shutdown.timer
  systemctl daemon-reload && systemctl enable --now openbase-idle-shutdown.timer
fi
`)
	if strings.TrimSpace(extraScript) != "" {
		b.WriteString("\n# Project-specific bootstrap\n")
		b.WriteString(extraScript)
		b.WriteString("\n")
	}
	return b.String()
}

// Private helpers ------------------------------------------------------------

type resolvedVMConfig struct {
	gcpProject       pulumi.StringPtrInput
	zone             string
	network          string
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

func resolveVMConfig(meta core.ResourceMeta, args VMArgs) resolvedVMConfig {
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
	return resolvedVMConfig{
		gcpProject:       resolveVMProject(args),
		zone:             defaultStr(args.Zone, DefaultVMZone),
		network:          defaultStr(args.Network, "default"),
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

func provisionVM(ctx *pulumi.Context, name string, meta core.ResourceMeta, args VMArgs, res *VM) error {
	parent := pulumi.Parent(res)
	cfg := resolveVMConfig(meta, args)

	if err := provisionVMServiceAccounts(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}
	if err := provisionVMFirewall(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}
	if err := provisionVMTemplate(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}
	if err := provisionVMInstance(ctx, name, meta, cfg, args, res, parent); err != nil {
		return err
	}

	res.Zone = pulumi.String(cfg.zone).ToStringOutput()
	res.Network = pulumi.String(cfg.network).ToStringOutput()
	res.ImageFamily = cfg.sourceImage
	res.SSHUser = pulumi.String(cfg.sshUser).ToStringOutput()
	res.SSHPort = pulumi.Int(cfg.sshPort).ToIntOutput()
	res.IdleShutdownMinutes = pulumi.Int(cfg.idleMinutes).ToIntOutput()
	return nil
}

func provisionVMServiceAccounts(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	args VMArgs,
	res *VM,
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
	res *VM,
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
	args VMArgs,
	res *VM,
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

func provisionVMTemplate(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	args VMArgs,
	res *VM,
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
				Subnetwork:    args.Subnetwork,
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

func provisionVMInstance(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	cfg resolvedVMConfig,
	args VMArgs,
	res *VM,
	parent pulumi.ResourceOption,
) error {
	res.InstanceName = pulumi.String("").ToStringOutput()
	res.InstanceHost = pulumi.String("").ToStringOutput()
	if !args.ProvisionInstance {
		return nil
	}
	var instAccessConfigs compute.InstanceNetworkInterfaceAccessConfigArray
	if cfg.assignExternalIP {
		instAccessConfigs = compute.InstanceNetworkInterfaceAccessConfigArray{
			&compute.InstanceNetworkInterfaceAccessConfigArgs{},
		}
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
			},
		},
		NetworkInterfaces: compute.InstanceNetworkInterfaceArray{
			&compute.InstanceNetworkInterfaceArgs{
				Network:       pulumi.String(cfg.network),
				Subnetwork:    args.Subnetwork,
				AccessConfigs: instAccessConfigs,
			},
		},
		ServiceAccount: &compute.InstanceServiceAccountArgs{
			Email:  res.ServiceAccount.Email,
			Scopes: pulumi.StringArray{pulumi.String("https://www.googleapis.com/auth/cloud-platform")},
		},
		AllowStoppingForUpdate: pulumi.Bool(true),
	}, parent)
	if err != nil {
		return err
	}
	res.Instance = inst
	res.InstanceName = inst.Name
	res.InstanceHost = extractVMHostIP(inst.NetworkInterfaces)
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

func resolveVMProject(args VMArgs) pulumi.StringPtrInput {
	if args.GCPProject != nil {
		return args.GCPProject
	}
	if args.Account != nil {
		return args.Account.gcpAccountValues().gcpProject
	}
	return nil
}

func buildVMMetadata(sshUser string, idleMinutes int, args VMArgs) pulumi.StringMap {
	extra := pulumi.String("").ToStringOutput()
	if args.Bootstrap.ExtraStartupScript != nil {
		extra = args.Bootstrap.ExtraStartupScript.ToStringOutput()
	}
	startup := extra.ApplyT(func(e string) string {
		return RenderVMStartupScript(sshUser, idleMinutes, e)
	}).(pulumi.StringOutput)

	m := pulumi.StringMap{
		"startup-script":                 startup,
		"openbase-ssh-user":              pulumi.String(sshUser),
		"openbase-idle-shutdown-minutes": pulumi.String(strconv.Itoa(idleMinutes)),
	}
	if args.SSH.CAPublicKey != nil {
		m["openbase-ca-pubkey"] = args.SSH.CAPublicKey
	}
	if args.Bootstrap.MiseToml != nil {
		m["openbase-mise-toml"] = args.Bootstrap.MiseToml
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
