package main

import (
	"fmt"
	"os"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/artifactregistry"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		gcpProject := os.Getenv("OPENBASE_TEST_GCP_PROJECT")
		gcpProjectNumber := os.Getenv("OPENBASE_TEST_GCP_PROJECT_NUMBER")
		runID := os.Getenv("OPENBASE_E2E_RUN")
		expiresAt := os.Getenv("OPENBASE_E2E_EXPIRES_AT")
		zone := envOr("OPENBASE_E2E_GKE_ZONE", gcp.DefaultGKEZone)
		region := zone[:len(zone)-2]

		ttlLabels := map[string]string{
			"openbase-e2e":        "true",
			"openbase-e2e-run":    runID,
			"openbase-expires-at": expiresAt,
		}

		acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
			Org:         runID,
			GCPProject:  pulumi.String(gcpProject),
			Location:    region,
			BaseDomain:  "localtest.me",
			SkipKeyRing: true,
			ExtraLabels: ttlLabels,
		})
		if err != nil {
			return err
		}

		// Ephemeral Artifact Registry repo for the E2E app image (destroyed with platform).
		repoID := runID + "-e2e-repo"
		repo, err := artifactregistry.NewRepository(ctx, "e2e-repo", &artifactregistry.RepositoryArgs{
			Project:      pulumi.String(gcpProject),
			Location:     pulumi.String(region),
			RepositoryId: pulumi.String(repoID),
			Format:       pulumi.String("DOCKER"),
			Description:  pulumi.String("Ephemeral OpenBase GKE E2E Docker image repository"),
			Labels:       pulumi.ToStringMap(ttlLabels),
		})
		if err != nil {
			return err
		}
		if gcpProjectNumber != "" {
			_, err = artifactregistry.NewRepositoryIamMember(ctx, "e2e-repo-gke-reader", &artifactregistry.RepositoryIamMemberArgs{
				Project:    pulumi.String(gcpProject),
				Location:   pulumi.String(region),
				Repository: repo.RepositoryId,
				Role:       pulumi.String("roles/artifactregistry.reader"),
				Member:     pulumi.String(fmt.Sprintf("serviceAccount:%s-compute@developer.gserviceaccount.com", gcpProjectNumber)),
			}, pulumi.DependsOn([]pulumi.Resource{repo}))
			if err != nil {
				return err
			}
		}
		repoURL := pulumi.Sprintf("%s-docker.pkg.dev/%s/%s", region, gcpProject, repo.RepositoryId)

		spotTrue := true
		gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
			Org:             runID,
			Account:         acc,
			Zone:            zone,
			ACMEDNSZoneName: fmt.Sprintf("acme-%s.gcp.cloudvoyant.io", runID),
			AppPool: &gcp.GKENodePoolConfig{
				MachineType: "e2-standard-2",
				MinNodes:    1,
				MaxNodes:    1,
				DiskSizeGB:  30,
				Spot:        &spotTrue,
			},
			SandboxPool: &gcp.GKENodePoolConfig{
				MachineType: "e2-standard-2",
				MaxNodes:    1,
				DiskSizeGB:  30,
			},
			ExtraLabels: ttlLabels,
		})
		if err != nil {
			return err
		}

		// Register openbase.ManagedCluster when OPENBASE_E2E_WIRE_K8S=1 (after platform add-ons are installed on the fresh GKE cluster).
		if os.Getenv("OPENBASE_E2E_WIRE_K8S") == "1" {
			cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
				Org:             runID,
				Target:          gke,
				BaseDomain:      "localtest.me",
				SkipAddons:      true,
				AllowedProjects: []string{"provider-app", "consumer-app"},
				Resources: &openbase.ResourceLimits{
					CPURequest:    "15m",
					MemoryRequest: "32Mi",
					CPULimit:      "500m",
					MemoryLimit:   "256Mi",
				},
				InternalAuth: &openbase.AuthConfig{
					OIDC: &openbase.OIDCAuthConfig{
						IssuerURL:    pulumi.String(os.Getenv("OPENBASE_E2E_OIDC_ISSUER")),
						ClientID:     pulumi.String("openbase-staff-client"),
						ClientSecret: pulumi.String("openbase-staff-secret"),
					},
					Bypass: &openbase.BypassAuthConfig{
						HeaderName: openbase.DefaultBypassHeaderName,
						Secret:     pulumi.String(os.Getenv("OPENBASE_E2E_BYPASS_SECRET")),
					},
				},
			})
			if err != nil {
				return err
			}
			ctx.Export("clusterId", cl.ClusterID)
			ctx.Export("publicGatewayName", cl.PublicGatewayName)
			ctx.Export("gatewayNamespace", cl.GatewayNamespace)
			ctx.Export("protectionBypassSecret", cl.ProtectionBypassSecret)
		}

		ctx.Export("repositoryUrl", repoURL)
		ctx.Export("clusterName", gke.ClusterName)
		ctx.Export("zone", gke.Zone)
		ctx.Export("region", gke.Region)
		ctx.Export("networkName", gke.NetworkName)
		ctx.Export("subnetworkName", gke.SubnetworkName)
		ctx.Export("workloadIdentityPool", gke.WorkloadIdentityPool)
		ctx.Export("acmeDnsZoneName", gke.ACMEDNSZoneName)
		ctx.Export("acmeDnsZoneId", gke.ACMEDNSZoneID)
		ctx.Export("acmeServiceAccountEmail", gke.ACMEServiceAccountEmail)
		ctx.Export("kubeconfig", gke.Kubeconfig)
		return nil
	})
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}
