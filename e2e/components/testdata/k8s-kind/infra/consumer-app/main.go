package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	openbase "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := k8s.LookupCluster(plat, "k8s")
		providerEnv, err := openbase.LookupEnv(ctx, "provider-app", openbase.WithEnv(os.Getenv("OPENBASE_E2E_PROVIDER_ENV")))
		if err != nil {
			return err
		}
		providerAPI := k8s.LookupService(providerEnv, "provider-api")

		web, err := k8s.NewService(ctx, "web", &k8s.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(os.Getenv("OPENBASE_E2E_IMAGE")),
			Port:       8080,
			Visibility: k8s.VisibilityPublic,
			EdgeAuth: &k8s.EdgeAuthConfig{
				PublicPaths: []string{"/healthz"},
			},
			Links: []core.Resource{providerAPI},
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("consumer"),
				"APP_SERVICE": pulumi.String("consumer-web"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("webUrl", web.URL)
		ctx.Export("webHost", web.Hostname)
		ctx.Export("webNamespace", pulumi.String(web.Namespace))
		ctx.Export("linkedProviderUrl", web.ResolvedEnv["PROVIDER_API_URL"])
		return nil
	})
}
