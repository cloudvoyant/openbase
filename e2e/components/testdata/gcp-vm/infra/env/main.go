package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		gcpProject := os.Getenv("OPENBASE_TEST_GCP_PROJECT")
		rev := os.Getenv("OPENBASE_TEST_REVISION")
		if rev == "" {
			rev = "v1"
		}
		vm, err := gcp.NewVM(ctx, "runner", &gcp.VMArgs{
			ProjectName:         os.Getenv("OPENBASE_TEST_APP_PROJECT"),
			GCPProject:          pulumi.String(gcpProject),
			EnableDynamicRunner: true,
			Bootstrap: gcp.VMBootstrapConfig{
				ExtraStartupScript: pulumi.String("echo openbase-e2e-ready"),
			},
			ExtraLabels: map[string]string{"openbase-revision": rev},
		})
		if err != nil {
			return err
		}
		ctx.Export("instanceTemplateSelfLink", vm.InstanceTemplateSelfLink)
		ctx.Export("serviceAccountEmail", vm.ServiceAccountEmail)
		ctx.Export("runnerServiceAccountEmail", vm.RunnerServiceAccountEmail)
		ctx.Export("zone", vm.Zone)
		ctx.Export("sshUser", vm.SSHUser)
		ctx.Export("sshPort", vm.SSHPort)
		ctx.Export("idleShutdownMinutes", vm.IdleShutdownMinutes)
		return nil
	})
}
