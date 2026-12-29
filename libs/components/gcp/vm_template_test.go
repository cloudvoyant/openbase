package gcp_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestVMTemplateDefaults(t *testing.T) {
	t.Run("given gcp.VMTemplate with default idle shutdown, IAP SSH, and default mise bootstrap", func(t *testing.T) {
		t.Run("when created, then idle shutdown is 30m, default mise.toml is set, ActiveCheckCommand is propagated, and IAP firewall exists", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			idleCh := make(chan int, 1)
			sshUserCh := make(chan string, 1)
			sshPortCh := make(chan int, 1)
			tmplCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				tmpl, err := gcp.NewVMTemplate(ctx, "workstation", &gcp.VMTemplateArgs{
					ProjectName: "difflab",
					Environment: "dev",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
					Idle: gcp.VMIdleConfig{
						ActiveCheckCommand: pulumi.String("test -f /tmp/busy"),
					},
					Bootstrap: gcp.VMBootstrapConfig{
						FnoxToml: pulumi.String("[secrets]\nOPENROUTER_API_KEY = { provider = \"gcp-sm\" }\n"),
					},
					SSH: gcp.VMSSHConfig{
						CAPublicKey: pulumi.String("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestCA difflab-ca"),
					},
				})
				if err != nil {
					return err
				}
				tmpl.IdleShutdownMinutes.ApplyT(func(v int) int { idleCh <- v; return v })
				tmpl.SSHUser.ApplyT(func(v string) string { sshUserCh <- v; return v })
				tmpl.SSHPort.ApplyT(func(v int) int { sshPortCh <- v; return v })
				tmpl.InstanceTemplateSelfLink.ApplyT(func(v string) string { tmplCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			assertVMTemplateOutputs(t, <-idleCh, <-sshUserCh, <-sshPortCh, <-tmplCh)
			assertVMTemplateResources(t, mocks)
		})
	})
}

func TestVMTemplateDynamicRunner(t *testing.T) {
	t.Run("given gcp.VMTemplate with EnableDynamicRunner", func(t *testing.T) {
		t.Run("when created, then runner SA IAM is provisioned without a static instance", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			runnerSACh := make(chan string, 1)
			zero := 0

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				tmpl, err := gcp.NewVMTemplate(ctx, "sandbox", &gcp.VMTemplateArgs{
					ProjectName:         "difflab",
					Environment:         "dev",
					GCPProject:          pulumi.String("cloudvoyant-openbase"),
					ImageFamily:         pulumi.String("projects/cloudvoyant-openbase/global/images/family/openbase-vm-v1"),
					EnableDynamicRunner: true,
					Idle:                gcp.VMIdleConfig{ShutdownMinutes: &zero},
				})
				if err != nil {
					return err
				}
				tmpl.RunnerServiceAccountEmail.ApplyT(func(v string) string { runnerSACh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			if got := <-runnerSACh; !strings.HasSuffix(got, "@cloudvoyant-openbase.iam.gserviceaccount.com") {
				t.Fatalf("RunnerServiceAccountEmail = %q", got)
			}
			mocks.assertCount(t, "gcp:serviceaccount/account:Account", 2)
			mocks.assertCount(t, "gcp:projects/iAMMember:IAMMember", 3)
			mocks.assertCount(t, "gcp:compute/instance:Instance", 0)
		})
	})
}

func TestVMTemplateValidation(t *testing.T) {
	t.Run("given negative DiskSizeGB, when calling NewVMTemplate, then it rejects with ErrInvalidDiskSize", func(t *testing.T) {
		// Arrange / Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			_, err := gcp.NewVMTemplate(ctx, "bad", &gcp.VMTemplateArgs{
				ProjectName: "difflab",
				Environment: "dev",
				DiskSizeGB:  -10,
			})
			return err
		}, pulumi.WithMocks("difflab", "dev", newGCPMocks()))

		// Assert.
		if !errors.Is(err, gcp.ErrInvalidDiskSize) {
			t.Fatalf("err = %v, want ErrInvalidDiskSize", err)
		}
	})

	t.Run("given a product gcp.Project, when passed to NewVMTemplate, then the VM template targets the product GCP project instead of the platform account", func(t *testing.T) {
		// Arrange.
		mocks := newGCPMocks()

		// Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			projRef := &gcp.ProjectRef{GCPProject: pulumi.String("difflab-io").ToStringOutput()}
			accRef := &gcp.AccountRef{GCPProject: pulumi.String("devops-466002").ToStringOutput()}
			_, err := gcp.NewVMTemplate(ctx, "workstation", &gcp.VMTemplateArgs{
				ProjectName: "difflab-io",
				Environment: "dev",
				Account:     accRef,
				Project:     projRef,
			})
			return err
		}, pulumi.WithMocks("difflab-io", "dev", mocks))

		// Assert.
		requireGCPNoErr(t, err)
		rec, ok := mocks.findFirst("gcp:compute/instanceTemplate:InstanceTemplate")
		if !ok || rec.inputs["project"].StringValue() != "difflab-io" {
			t.Fatalf("InstanceTemplate project = %+v, want difflab-io", rec.inputs["project"])
		}
	})
}

// Private helpers ------------------------------------------------------------

func assertVMTemplateOutputs(t *testing.T, idle int, sshUser string, sshPort int, tmpl string) {
	t.Helper()
	if idle != gcp.DefaultVMIdleShutdownMinutes {
		t.Fatalf("IdleShutdownMinutes = %d, want %d", idle, gcp.DefaultVMIdleShutdownMinutes)
	}
	if sshUser != gcp.DefaultVMSSHUser {
		t.Fatalf("SSHUser = %q, want %q", sshUser, gcp.DefaultVMSSHUser)
	}
	if sshPort != gcp.DefaultVMSSHPort {
		t.Fatalf("SSHPort = %d, want %d", sshPort, gcp.DefaultVMSSHPort)
	}
	if !strings.Contains(tmpl, "instanceTemplates/") {
		t.Fatalf("InstanceTemplateSelfLink = %q", tmpl)
	}
}

func assertVMTemplateResources(t *testing.T, mocks *gcpMocks) {
	t.Helper()
	mocks.assertCount(t, "gcp:serviceaccount/account:Account", 1)
	mocks.assertCount(t, "gcp:projects/iAMMember:IAMMember", 1)
	mocks.assertCount(t, "gcp:compute/firewall:Firewall", 1)
	mocks.assertCount(t, "gcp:compute/instanceTemplate:InstanceTemplate", 1)
	mocks.assertCount(t, "gcp:compute/instance:Instance", 0)

	rec, ok := mocks.findFirst("gcp:compute/instanceTemplate:InstanceTemplate")
	if !ok {
		t.Fatal("missing InstanceTemplate")
	}
	meta := rec.inputs["metadata"].ObjectValue()
	if got := meta["openbase-idle-shutdown-minutes"].StringValue(); got != "30" {
		t.Fatalf("openbase-idle-shutdown-minutes = %q, want 30", got)
	}
	if got := meta["openbase-idle-active-check"].StringValue(); got != "test -f /tmp/busy" {
		t.Fatalf("openbase-idle-active-check = %q, want test -f /tmp/busy", got)
	}
	if got := meta["openbase-mise-toml"].StringValue(); got != gcp.DefaultVMMiseToml {
		t.Fatalf("openbase-mise-toml = %q, want default mise.toml", got)
	}
	if got := meta["openbase-ca-pubkey"].StringValue(); !strings.Contains(got, "ssh-ed25519") {
		t.Fatalf("openbase-ca-pubkey = %q", got)
	}
	startup := meta["startup-script"].StringValue()
	if !strings.Contains(startup, "openbase-idle-watchdog") || !strings.Contains(startup, "mise install") {
		t.Fatalf("startup-script missing watchdog or mise install")
	}
	if strings.Contains(startup, "herdr") {
		t.Fatalf("startup-script must not hardcode herdr")
	}
}
