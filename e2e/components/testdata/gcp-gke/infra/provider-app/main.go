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
		image := os.Getenv("OPENBASE_E2E_IMAGE")
		rev := os.Getenv("OPENBASE_E2E_PROVIDER_REV")
		if rev == "" {
			rev = ctx.Stack() + "-v1"
		}

		var links []core.Resource
		if ctx.Stack() == "dev" {
			pool, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
				Cluster:          cluster,
				RuntimeClassName: "gvisor",
				NodeSelector:     map[string]string{"cloud.google.com/gke-sandbox": "true"},
				Tolerations: []k8s.Toleration{
					{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
				},
				BaseImage:     pulumi.String(image),
				Command:       []string{"/bin/sh", "-c", "sleep 3600"},
				MaxSandboxes:  2,
				IdleTTLSecs:   300,
				CPURequest:    "25m",
				MemoryRequest: "32Mi",
				CPULimit:      "200m",
				MemoryLimit:   "128Mi",
			})
			if err != nil {
				return err
			}
			links = append(links, pool)
			ctx.Export("sandboxNamespace", pulumi.String(pool.Namespace))
			ctx.Export("sandboxTemplateName", pool.TemplateName)
			ctx.Export("sandboxServiceAccount", pool.ServiceAccountName)

			ops, err := k8s.NewService(ctx, "ops-internal", &k8s.ServiceArgs{
				Cluster:    cluster,
				Image:      pulumi.String(image),
				Port:       8080,
				Visibility: k8s.VisibilityInternal,
				EdgeAuth: &k8s.EdgeAuthConfig{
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

			priv, err := k8s.NewService(ctx, "worker-private", &k8s.ServiceArgs{
				Cluster:    cluster,
				Image:      pulumi.String(image),
				Port:       8080,
				Visibility: k8s.VisibilityPrivate,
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

		api, err := k8s.NewService(ctx, "provider-api", &k8s.ServiceArgs{
			Cluster:         cluster,
			Image:           pulumi.String(image),
			Port:            8080,
			Visibility:      k8s.VisibilityPublic,
			AllowedProjects: []string{"consumer-app"},
			Links:           links,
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
