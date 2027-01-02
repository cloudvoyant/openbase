package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		plat, err := openbase.LookupPlatform(ctx)
		if err != nil {
			return err
		}
		cluster := openbase.LookupManagedCluster(plat, "k8s")
		gcpAcc := gcp.LookupAccount(plat, "gcp")
		gkeCluster := gcp.LookupGKECluster(plat, "platform-gke")
		providerEnv, err := openbase.LookupEnv(ctx, "provider-app", openbase.WithEnv(os.Getenv("OPENBASE_E2E_PROVIDER_ENV")))
		if err != nil {
			return err
		}
		providerAPI := openbase.LookupService(providerEnv, "provider-api")

		links := []core.Resource{providerAPI}
		if ctx.Stack() == "dev" {
			forceDestroy := true
			bkt, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
				GCPProject:      gcpAcc.GCPProject,
				BucketNamespace: os.Getenv("OPENBASE_E2E_RUN"),
				ForceDestroy:    &forceDestroy,
				ExtraLabels: map[string]string{
					"openbase-e2e":        "true",
					"openbase-e2e-run":    os.Getenv("OPENBASE_E2E_RUN"),
					"openbase-expires-at": os.Getenv("OPENBASE_E2E_EXPIRES_AT"),
				},
			})
			if err != nil {
				return err
			}
			links = append(links, bkt)
			ctx.Export("bucketName", bkt.BucketName)
		}

		var scale *openbase.ScaleConfig
		if ctx.Stack() != "dev" {
			scale = &openbase.ScaleConfig{IdleDownSecs: 15}
		}
		web, err := openbase.NewService(ctx, "web", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(os.Getenv("OPENBASE_E2E_IMAGE")),
			Port:       8080,
			Visibility: openbase.VisibilityPublic,
			Scale:      scale,
			Auth: &openbase.AuthConfig{
				PublicPaths: []string{"/healthz"},
			},
			IdentityFederations: []core.IdentityBroker{gkeCluster.IdentityBroker()},
			Links:               links,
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
