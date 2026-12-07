package gcp_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestVMDefaults(t *testing.T) {
	t.Run("given gcp.VM with default idle shutdown, IAP SSH, and mise bootstrap", func(t *testing.T) {
		t.Run("when created, then idle shutdown is 30m, IAP firewall exists, and template embeds mise startup script", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			idleCh := make(chan int, 1)
			sshUserCh := make(chan string, 1)
			sshPortCh := make(chan int, 1)
			tmplCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				vm, err := gcp.NewVM(ctx, "workstation", &gcp.VMArgs{
					ProjectName: "difflab",
					Environment: "dev",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
					Bootstrap: gcp.VMBootstrapConfig{
						MiseToml: pulumi.String("[tools]\nagy = \"latest\"\n"),
						FnoxToml: pulumi.String("[secrets]\nOPENROUTER_API_KEY = { provider = \"gcp-sm\" }\n"),
					},
					SSH: gcp.VMSSHConfig{
						CAPublicKey: pulumi.String("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestCA difflab-ca"),
					},
				})
				if err != nil {
					return err
				}
				vm.IdleShutdownMinutes.ApplyT(func(v int) int { idleCh <- v; return v })
				vm.SSHUser.ApplyT(func(v string) string { sshUserCh <- v; return v })
				vm.SSHPort.ApplyT(func(v int) int { sshPortCh <- v; return v })
				vm.InstanceTemplateSelfLink.ApplyT(func(v string) string { tmplCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			assertVMDefaultsOutputs(t, <-idleCh, <-sshUserCh, <-sshPortCh, <-tmplCh)
			assertVMDefaultsResources(t, mocks)
		})
	})
}

func TestVMDynamicRunnerAndInstance(t *testing.T) {
	t.Run("given gcp.VM with EnableDynamicRunner and ProvisionInstance", func(t *testing.T) {
		t.Run("when created, then runner SA IAM and concrete GCE instance export InstanceHost", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			hostCh := make(chan string, 1)
			runnerSACh := make(chan string, 1)
			zero := 0

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				vm, err := gcp.NewVM(ctx, "sandbox", &gcp.VMArgs{
					ProjectName:         "difflab",
					Environment:         "dev",
					GCPProject:          pulumi.String("cloudvoyant-openbase"),
					ImageFamily:         pulumi.String("projects/cloudvoyant-openbase/global/images/family/openbase-vm-v1"),
					EnableDynamicRunner: true,
					ProvisionInstance:   true,
					Idle:                gcp.VMIdleConfig{ShutdownMinutes: &zero},
				})
				if err != nil {
					return err
				}
				vm.InstanceHost.ApplyT(func(v string) string { hostCh <- v; return v })
				vm.RunnerServiceAccountEmail.ApplyT(func(v string) string { runnerSACh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			if got := <-hostCh; got != "34.120.0.10" {
				t.Fatalf("InstanceHost = %q, want 34.120.0.10", got)
			}
			if got := <-runnerSACh; !strings.HasSuffix(got, "@cloudvoyant-openbase.iam.gserviceaccount.com") {
				t.Fatalf("RunnerServiceAccountEmail = %q", got)
			}
			mocks.assertCount(t, "gcp:serviceaccount/account:Account", 2)
			mocks.assertCount(t, "gcp:projects/iAMMember:IAMMember", 3)
			mocks.assertCount(t, "gcp:compute/instance:Instance", 1)
		})
	})
}

func TestVMValidation(t *testing.T) {
	t.Run("given negative DiskSizeGB, when calling NewVM, then it rejects with ErrInvalidDiskSize", func(t *testing.T) {
		// Arrange / Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			_, err := gcp.NewVM(ctx, "bad", &gcp.VMArgs{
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
}

// Private helpers ------------------------------------------------------------

func assertVMDefaultsOutputs(t *testing.T, idle int, sshUser string, sshPort int, tmpl string) {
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

func assertVMDefaultsResources(t *testing.T, mocks *gcpMocks) {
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
	if got := meta["openbase-ca-pubkey"].StringValue(); !strings.Contains(got, "ssh-ed25519") {
		t.Fatalf("openbase-ca-pubkey = %q", got)
	}
	if got := meta["startup-script"].StringValue(); !strings.Contains(got, "openbase-idle-watchdog") || !strings.Contains(got, "mise install") {
		t.Fatalf("startup-script missing watchdog or mise install")
	}
}
