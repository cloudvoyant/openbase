package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		kcBytes, err := os.ReadFile(os.Getenv("OPENBASE_KIND_KUBECONFIG"))
		if err != nil {
			return err
		}
		oidcIssuer := os.Getenv("OPENBASE_E2E_OIDC_ISSUER")
		jwtIssuer := os.Getenv("OPENBASE_E2E_JWT_ISSUER")
		cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
			Org:                  "openbase-e2e",
			Kubeconfig:           pulumi.String(string(kcBytes)),
			BaseDomain:           pulumi.String("localtest.me"),
			DefaultCPURequest:    "50m",
			DefaultMemoryRequest: "64Mi",
			DefaultCPULimit:      "500m",
			DefaultMemoryLimit:   "256Mi",
			InternalAuth: &k8s.EdgeAuthConfig{
				OIDCIssuerURL:    pulumi.String(oidcIssuer),
				OIDCClientID:     pulumi.String("openbase-staff-client"),
				OIDCClientSecret: pulumi.String("openbase-staff-secret"),
				JWTIssuerURL:     pulumi.String(jwtIssuer),
				JWTAudiences:     []string{"openbase-e2e"},
				BypassHeaderName: k8s.DefaultBypassHeaderName,
				BypassSecret:     pulumi.String(os.Getenv("OPENBASE_E2E_BYPASS_SECRET")),
			},
		})
		if err != nil {
			return err
		}
		ctx.Export("clusterId", cl.ClusterID)
		ctx.Export("publicGatewayName", cl.PublicGatewayName)
		ctx.Export("gatewayNamespace", cl.GatewayNamespace)
		ctx.Export("protectionBypassSecret", cl.ProtectionBypassSecret)
		return nil
	})
}
