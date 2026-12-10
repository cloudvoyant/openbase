package gcp_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

// Public API -----------------------------------------------------------------

func TestVMStatefulInstance(t *testing.T) {
	t.Run("given a shared gcp.VMTemplate", func(t *testing.T) {
		t.Run("when creating a stateful gcp.VM, then it reuses the template and exports InstanceHost", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			hostCh := make(chan string, 1)
			tmplLinkCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				tmpl, err := gcp.NewVMTemplate(ctx, "runner", &gcp.VMTemplateArgs{
					ProjectName:         "difflab",
					Environment:         "dev",
					GCPProject:          pulumi.String("cloudvoyant-openbase"),
					EnableDynamicRunner: true,
				})
				if err != nil {
					return err
				}
				vm, err := gcp.NewVM(ctx, "workstation", &gcp.VMArgs{
					VMTemplateArgs: gcp.VMTemplateArgs{
						ProjectName: "difflab",
						Environment: "dev",
					},
					Template: tmpl,
				})
				if err != nil {
					return err
				}
				vm.InstanceHost.ApplyT(func(v string) string { hostCh <- v; return v })
				vm.InstanceTemplateSelfLink.ApplyT(func(v string) string { tmplLinkCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			if got := <-hostCh; got != "34.120.0.10" {
				t.Fatalf("InstanceHost = %q, want 34.120.0.10", got)
			}
			if got := <-tmplLinkCh; !strings.Contains(got, "instanceTemplates/") {
				t.Fatalf("InstanceTemplateSelfLink = %q", got)
			}
			mocks.assertCount(t, "gcp:compute/instanceTemplate:InstanceTemplate", 1)
			mocks.assertCount(t, "gcp:compute/instance:Instance", 1)
			mocks.assertCount(t, "gcp:serviceaccount/account:Account", 2)
		})
	})

	t.Run("given standalone gcp.VM without a prebuilt template", func(t *testing.T) {
		t.Run("when created, then it provisions an inline template and concrete GCE instance", func(t *testing.T) {
			// Arrange.
			mocks := newGCPMocks()
			hostCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				vm, err := gcp.NewVM(ctx, "standalone", &gcp.VMArgs{
					VMTemplateArgs: gcp.VMTemplateArgs{
						ProjectName: "difflab",
						Environment: "dev",
						GCPProject:  pulumi.String("cloudvoyant-openbase"),
					},
				})
				if err != nil {
					return err
				}
				vm.InstanceHost.ApplyT(func(v string) string { hostCh <- v; return v })
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			requireGCPNoErr(t, err)
			if got := <-hostCh; got != "34.120.0.10" {
				t.Fatalf("InstanceHost = %q, want 34.120.0.10", got)
			}
			mocks.assertCount(t, "gcp:compute/instanceTemplate:InstanceTemplate", 1)
			mocks.assertCount(t, "gcp:compute/instance:Instance", 1)
		})
	})
}

func TestVMValidation(t *testing.T) {
	t.Run("given negative DiskSizeGB, when calling NewVM, then it rejects with ErrInvalidDiskSize", func(t *testing.T) {
		// Arrange / Act.
		err := pulumi.RunErr(func(ctx *pulumi.Context) error {
			_, err := gcp.NewVM(ctx, "bad", &gcp.VMArgs{
				VMTemplateArgs: gcp.VMTemplateArgs{
					ProjectName: "difflab",
					Environment: "dev",
					DiskSizeGB:  -10,
				},
			})
			return err
		}, pulumi.WithMocks("difflab", "dev", newGCPMocks()))

		// Assert.
		if !errors.Is(err, gcp.ErrInvalidDiskSize) {
			t.Fatalf("err = %v, want ErrInvalidDiskSize", err)
		}
	})
}
