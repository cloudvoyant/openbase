package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := openbase.LookupManagedCluster(plat, "k8s")
		providerEnv, err := openbase.LookupEnv(ctx, "provider-app")
		if err != nil {
			return err
		}
		providerAPI := openbase.LookupService(providerEnv, "provider-api")

		web, err := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(os.Getenv("OPENBASE_E2E_IMAGE")),
			Port:       8080,
			Visibility: openbase.VisibilityPublic,
			Links:      []core.Resource{providerAPI},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("consumer"),
				"APP_SERVICE": pulumi.String("unauthorized-web"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("webUrl", web.URL)
		ctx.Export("webHost", web.Hostname)
		return nil
	})
}
