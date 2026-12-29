package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		gcpProject := os.Getenv("OPENBASE_TEST_GCP_PROJECT")
		appProject := os.Getenv("OPENBASE_TEST_APP_PROJECT")
		rev := os.Getenv("OPENBASE_TEST_REVISION")
		if rev == "" {
			rev = "v1"
		}
		tmpl, err := gcp.NewVMTemplate(ctx, "runner", &gcp.VMTemplateArgs{
			ProjectName:         appProject,
			GCPProject:          pulumi.String(gcpProject),
			EnableDynamicRunner: true,
			Idle: gcp.VMIdleConfig{
				ActiveCheckCommand: pulumi.String("test -f /var/run/job-active"),
			},
			Bootstrap: gcp.VMBootstrapConfig{
				ExtraStartupScript: pulumi.String("echo openbase-e2e-ready"),
			},
			ExtraLabels: map[string]string{"openbase-revision": rev},
		})
		if err != nil {
			return err
		}
		vm, err := gcp.NewVM(ctx, "workstation", &gcp.VMArgs{
			Template: tmpl,
			VMTemplateArgs: gcp.VMTemplateArgs{
				ProjectName: appProject,
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("instanceTemplateSelfLink", tmpl.InstanceTemplateSelfLink)
		ctx.Export("serviceAccountEmail", tmpl.ServiceAccountEmail)
		ctx.Export("runnerServiceAccountEmail", tmpl.RunnerServiceAccountEmail)
		ctx.Export("instanceName", vm.InstanceName)
		ctx.Export("instanceHost", vm.InstanceHost)
		ctx.Export("zone", tmpl.Zone)
		ctx.Export("sshUser", tmpl.SSHUser)
		ctx.Export("sshPort", tmpl.SSHPort)
		ctx.Export("idleShutdownMinutes", tmpl.IdleShutdownMinutes)
		return nil
	})
}
