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
		image := os.Getenv("OPENBASE_E2E_IMAGE")
		rev := os.Getenv("OPENBASE_E2E_PROVIDER_REV")
		if rev == "" {
			rev = ctx.Stack() + "-v1"
		}

		var links []core.Resource
		if ctx.Stack() == "dev" {
			pool, err := openbase.NewSandboxPool(ctx, "sandboxes", &openbase.SandboxPoolArgs{
				Cluster:          cluster,
				RuntimeClassName: "gvisor",
				NodeSelector:     map[string]string{"openbase.io/pool": "sandbox"},
				Tolerations: []openbase.Toleration{
					{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
				},
				BaseImage:    pulumi.String(image),
				Command:      []string{"/bin/sh", "-c", "sleep 3600"},
				MaxSandboxes: 2,
				IdleTTLSecs:  300,
				Resources: &openbase.ResourceLimits{
					CPURequest:    "25m",
					MemoryRequest: "32Mi",
					CPULimit:      "200m",
					MemoryLimit:   "128Mi",
				},
			})
			if err != nil {
				return err
			}
			links = append(links, pool)
			ctx.Export("sandboxNamespace", pulumi.String(pool.Namespace))
			ctx.Export("sandboxTemplateName", pool.TemplateName)
			ctx.Export("sandboxServiceAccount", pool.ServiceAccountName)

			ops, err := openbase.NewService(ctx, "ops-internal", &openbase.ServiceArgs{
				Cluster:    cluster,
				Image:      pulumi.String(image),
				Port:       8080,
				Visibility: openbase.VisibilityInternal,
				Auth: &openbase.AuthConfig{
					PublicPaths: []string{"/healthz"},
				},
				Env: map[string]pulumi.StringInput{
					"APP_MODE":    pulumi.String("provider"),
					"APP_SERVICE": pulumi.String("ops-internal"),
					"APP_ENV":     pulumi.String(ctx.Stack()),
					"APP_REV":     pulumi.String("internal-ops-v1"),
				},
			})
			if err != nil {
				return err
			}
			ctx.Export("opsInternalUrl", ops.URL)
			ctx.Export("opsInternalHost", ops.Hostname)

			priv, err := openbase.NewService(ctx, "worker-private", &openbase.ServiceArgs{
				Cluster:    cluster,
				Image:      pulumi.String(image),
				Port:       8080,
				Visibility: openbase.VisibilityPrivate,
				Env: map[string]pulumi.StringInput{
					"APP_MODE":    pulumi.String("provider"),
					"APP_SERVICE": pulumi.String("worker-private"),
					"APP_ENV":     pulumi.String(ctx.Stack()),
					"APP_REV":     pulumi.String("private-v1"),
				},
			})
			if err != nil {
				return err
			}
			ctx.Export("workerPrivateUrl", priv.URL)
		}

		api, err := openbase.NewService(ctx, "provider-api", &openbase.ServiceArgs{
			Cluster:    cluster,
			Image:      pulumi.String(image),
			Port:       8080,
			Visibility: openbase.VisibilityPublic,
			Links:      links,
			Env: map[string]pulumi.StringInput{
				"APP_MODE":    pulumi.String("provider"),
				"APP_SERVICE": pulumi.String("provider-api"),
				"APP_ENV":     pulumi.String(ctx.Stack()),
				"APP_REV":     pulumi.String(rev),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("providerApiUrl", api.URL)
		ctx.Export("providerApiInternalUrl", api.InternalURL)
		ctx.Export("providerApiHost", api.Hostname)
		ctx.Export("providerNamespace", pulumi.String(api.Namespace))
		return nil
	})
}
