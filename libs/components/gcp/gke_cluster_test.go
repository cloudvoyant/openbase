package gcp_test

import (
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/gcp"
	"github.com/cloudvoyant/openbase/libs/components/openbase"
)

// Public API -----------------------------------------------------------------

func TestGKEClusterContracts(t *testing.T) {
	t.Run("given gcp.NewGKECluster specifications", func(t *testing.T) {
		t.Run("when provisioned with defaults, then custom VPC/subnet, Cost Allocation, 50GB pd-standard, WIF, and Dataplane v2 are configured", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}
			kubeCh := make(chan string, 1)
			poolCh := make(chan string, 1)
			regionCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:         "cloudvoyant",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
					BaseDomain:  "gcp.cloudvoyant.io",
					SkipKeyRing: true,
				})
				if err != nil {
					return err
				}
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Account: acc,
					Zone:    "us-east1-b",
					ExtraLabels: map[string]string{
						"openbase-e2e":        "true",
						"openbase-expires-at": "1893456000",
					},
				})
				if err != nil {
					return err
				}
				gke.Kubeconfig.ApplyT(func(v string) string { kubeCh <- v; return v })
				gke.WorkloadIdentityPool.ApplyT(func(v string) string { poolCh <- v; return v })
				gke.Region.ApplyT(func(v string) string { regionCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "us-east1", <-regionCh)
			require.Equal(t, "cloudvoyant-openbase.svc.id.goog", <-poolCh)
			kc := <-kubeCh
			require.Contains(t, kc, "gke-gcloud-auth-plugin")
			require.Contains(t, kc, "https://34.73.10.20")

			vpc, ok := mocks.findFirst("gcp:compute/network:Network")
			require.True(t, ok)
			require.False(t, vpc.inputs["autoCreateSubnetworks"].BoolValue())

			sub, ok := mocks.findFirst("gcp:compute/subnetwork:Subnetwork")
			require.True(t, ok)
			require.True(t, sub.inputs["privateIpGoogleAccess"].BoolValue())
			require.Equal(t, "10.20.0.0/20", sub.inputs["ipCidrRange"].StringValue())
			require.Len(t, sub.inputs["secondaryIpRanges"].ArrayValue(), 2)

			cl, ok := mocks.findFirst("gcp:container/cluster:Cluster")
			require.True(t, ok)
			require.Equal(t, "us-east1-b", cl.inputs["location"].StringValue())
			require.Equal(t, "ADVANCED_DATAPATH", cl.inputs["datapathProvider"].StringValue())
			require.True(t, cl.inputs["removeDefaultNodePool"].BoolValue())
			require.False(t, cl.inputs["deletionProtection"].BoolValue())
			require.True(t, cl.inputs["costManagementConfig"].ObjectValue()["enabled"].BoolValue())
			require.Equal(t, "cloudvoyant-openbase.svc.id.goog", cl.inputs["workloadIdentityConfig"].ObjectValue()["workloadPool"].StringValue())
			mon := cl.inputs["monitoringConfig"].ObjectValue()
			require.False(t, mon["managedPrometheus"].ObjectValue()["enabled"].BoolValue())
			lbls := cl.inputs["resourceLabels"].ObjectValue()
			require.Equal(t, "true", lbls["openbase-e2e"].StringValue())
			require.Equal(t, "1893456000", lbls["openbase-expires-at"].StringValue())
			_, hasPrivate := cl.inputs["privateClusterConfig"]
			require.False(t, hasPrivate)

			appPool, ok := mocks.findNodePool("app-pool")
			require.True(t, ok)
			nc := appPool.inputs["nodeConfig"].ObjectValue()
			require.Equal(t, "e2-standard-2", nc["machineType"].StringValue())
			require.Equal(t, "pd-standard", nc["diskType"].StringValue())
			require.Equal(t, float64(50), nc["diskSizeGb"].NumberValue())
			require.False(t, nc["spot"].BoolValue())
			require.Equal(t, "GKE_METADATA", nc["workloadMetadataConfig"].ObjectValue()["mode"].StringValue())
			require.Equal(t, 1, mocks.count("gcp:container/nodePool:NodePool"))
		})

		t.Run("when SandboxPool is provided, then a scale-to-zero Spot gVisor node pool is provisioned", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}
			spotTrue := true

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewGKECluster(ctx, "e2e-gke", &gcp.GKEClusterArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("cloudvoyant-openbase"),
					Zone:       "us-east1-b",
					AppPool: &gcp.GKENodePoolConfig{
						MachineType: "e2-medium",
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
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, 2, mocks.count("gcp:container/nodePool:NodePool"))

			appPool, ok := mocks.findNodePool("app-pool")
			require.True(t, ok)
			require.True(t, appPool.inputs["nodeConfig"].ObjectValue()["spot"].BoolValue())
			require.Equal(t, float64(30), appPool.inputs["nodeConfig"].ObjectValue()["diskSizeGb"].NumberValue())

			sbPool, ok := mocks.findNodePool("gvisor-pool")
			require.True(t, ok)
			require.Equal(t, float64(0), sbPool.inputs["initialNodeCount"].NumberValue())
			as := sbPool.inputs["autoscaling"].ObjectValue()
			require.Equal(t, float64(0), as["minNodeCount"].NumberValue())
			require.Equal(t, float64(1), as["maxNodeCount"].NumberValue())
			sbNC := sbPool.inputs["nodeConfig"].ObjectValue()
			require.True(t, sbNC["spot"].BoolValue())
			require.Equal(t, "COS_CONTAINERD", sbNC["imageType"].StringValue())
			require.Equal(t, "gvisor", sbNC["sandboxConfig"].ObjectValue()["sandboxType"].StringValue())
			require.Equal(t, "sandbox", sbNC["labels"].ObjectValue()["openbase.io/pool"].StringValue())
			_, hasManualTaints := sbNC["taints"]
			require.False(t, hasManualTaints, "GKE manages sandbox.gke.io/runtime taint automatically and rejects manual specification")
		})

		t.Run("when ACMEDNSZoneName is set, then an isolated Cloud DNS zone is bound keylessly to cert-manager via Workload Identity", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}
			issuerCh := make(chan string, 1)
			saEmailCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Org:             "cloudvoyant",
					GCPProject:      pulumi.String("cloudvoyant-openbase"),
					Zone:            "us-east1-b",
					ACMEDNSZoneName: "acme.gcp.cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				gke.ACMEClusterIssuer.ApplyT(func(v string) string { issuerCh <- v; return v })
				gke.ACMEServiceAccountEmail.ApplyT(func(v string) string { saEmailCh <- v; return v })
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "letsencrypt-dns", <-issuerCh)
			saEmail := <-saEmailCh
			require.Contains(t, saEmail, "@cloudvoyant-openbase.iam.gserviceaccount.com")

			zone, ok := mocks.findFirst("gcp:dns/managedZone:ManagedZone")
			require.True(t, ok)
			require.Equal(t, "acme.gcp.cloudvoyant.io.", zone.inputs["dnsName"].StringValue())

			dnsIAM, ok := mocks.findFirst("gcp:dns/dnsManagedZoneIamMember:DnsManagedZoneIamMember")
			require.True(t, ok)
			require.Equal(t, "roles/dns.admin", dnsIAM.inputs["role"].StringValue())
			require.Equal(t, "serviceAccount:"+saEmail, dnsIAM.inputs["member"].StringValue())

			wiIAM, ok := mocks.findFirst("gcp:serviceaccount/iAMMember:IAMMember")
			require.True(t, ok)
			require.Equal(t, "roles/iam.workloadIdentityUser", wiIAM.inputs["role"].StringValue())
			require.Equal(t, "serviceAccount:cloudvoyant-openbase.svc.id.goog[cert-manager/cert-manager]", wiIAM.inputs["member"].StringValue())
		})

		t.Run("when Network specifies an existing VPC and PrivateNodes, then the VPC is reused with private cluster config", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewGKECluster(ctx, "priv-gke", &gcp.GKEClusterArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("cloudvoyant-openbase"),
					Zone:       "us-central1-a",
					Network: &gcp.GKENetworkConfig{
						NetworkName:    "shared-vpc",
						SubnetworkName: "shared-subnet",
						PrivateNodes:   true,
					},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, 0, mocks.count("gcp:compute/network:Network"))
			require.Equal(t, 0, mocks.count("gcp:compute/subnetwork:Subnetwork"))
			cl, ok := mocks.findFirst("gcp:container/cluster:Cluster")
			require.True(t, ok)
			require.Equal(t, "shared-vpc", cl.inputs["network"].StringValue())
			require.Equal(t, "shared-subnet", cl.inputs["subnetwork"].StringValue())
			priv := cl.inputs["privateClusterConfig"].ObjectValue()
			require.True(t, priv["enablePrivateNodes"].BoolValue())
			require.Equal(t, "172.16.0.0/28", priv["masterIpv4CidrBlock"].StringValue())
		})

		t.Run("when composing openbase.NewManagedCluster with GKECluster and linking a gcp.Bucket via gke.IdentityBroker", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:         "cloudvoyant",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
					BaseDomain:  "based.cloudvoyant.io",
					SkipKeyRing: true,
				})
				if err != nil {
					return err
				}
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Account:         acc,
					Zone:            "us-east1-b",
					ACMEDNSZoneName: "acme.gcp.cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				cl, err := openbase.NewManagedCluster(ctx, "k8s", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Target:     gke,
					BaseDomain: "based.cloudvoyant.io",
					SkipAddons: true,
					Gateway: &openbase.GatewayConfig{
						TLSClusterIssuer: gcp.DefaultGKEACMEIssuerName,
					},
					Resources: &openbase.ResourceLimits{
						CPURequest:    "100m",
						MemoryRequest: "256Mi",
					},
				})
				if err != nil {
					return err
				}
				bkt, err := gcp.NewBucket(ctx, "artifacts", &gcp.BucketArgs{
					Account:     acc,
					Environment: "dev",
				})
				if err != nil {
					return err
				}
				_, err = openbase.NewService(ctx, "api", &openbase.ServiceArgs{
					Cluster:             cl,
					ProjectName:         "difflab-io",
					Environment:         "dev",
					Image:               pulumi.String("ghcr.io/cloudvoyant/api:v1"),
					IdentityFederations: []core.IdentityBroker{gke.IdentityBroker()},
					Links:               []core.Resource{bkt},
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)

			t.Run("then PublicGateway and wildcard Certificate are provisioned on the cluster", func(t *testing.T) {
				// Assert.
				require.GreaterOrEqual(t, mocks.count("kubernetes:gateway.networking.k8s.io/v1:Gateway"), 1)
				require.Equal(t, 1, mocks.count("kubernetes:cert-manager.io/v1:Certificate"))
			})

			t.Run("then IdentityBroker grants keyless GKE Workload Identity principal IAM on the linked Bucket", func(t *testing.T) {
				// Assert.
				iamRec, ok := mocks.findFirst("gcp:storage/bucketIAMMember:BucketIAMMember")
				require.True(t, ok)
				require.Equal(t, "roles/storage.objectAdmin", iamRec.inputs["role"].StringValue())
				require.Equal(
					t,
					"principal://iam.googleapis.com/projects/785485436615/locations/global/workloadIdentityPools/cloudvoyant-openbase.svc.id.goog/subject/ns/difflab-io-dev/sa/openbase-workload",
					iamRec.inputs["member"].StringValue(),
				)
			})
		})

		t.Run("when Zone is invalid, then NewGKECluster fails fast with ErrInvalidGKEZone", func(t *testing.T) {
			// Arrange / Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := gcp.NewGKECluster(ctx, "bad-gke", &gcp.GKEClusterArgs{
					Org:        "cloudvoyant",
					GCPProject: pulumi.String("cloudvoyant-openbase"),
					Zone:       "us-east1",
				})
				return err
			}, pulumi.WithMocks("platform", "platform", &gkeTestMocks{}))

			// Assert.
			require.ErrorIs(t, err, gcp.ErrInvalidGKEZone)
		})

		t.Run("when using GKECluster as core.ClusterTarget and gcp.Secret(), then target info exposes kubeconfig/ACME details and Secret returns secret data", func(t *testing.T) {
			// Arrange.
			mocks := &gkeTestMocks{}
			cloudCh := make(chan string, 1)
			secCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				acc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:         "cloudvoyant",
					GCPProject:  pulumi.String("cloudvoyant-openbase"),
					SkipKeyRing: true,
				})
				if err != nil {
					return err
				}
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Org:             "cloudvoyant",
					Account:         acc,
					Zone:            "us-east1-b",
					ACMEDNSZoneName: "acme.based.cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				var target core.ClusterTarget = gke
				info := target.ClusterTargetInfo()
				cloudCh <- info.Cloud
				ctx.Export("oidcSecret", gcp.Secret(ctx, acc, "platform-internal-oidc").ApplyT(func(v string) string {
					secCh <- v
					return v
				}))
				return nil
			}, pulumi.WithMocks("openbase", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, "gcp", <-cloudCh)
			require.Equal(t, `{"clientId":"cid","clientSecret":"csec"}`, <-secCh)
			require.Equal(t, 1, mocks.count("gcp:container/cluster:Cluster"))
			require.Equal(t, 1, mocks.count("gcp:dns/managedZone:ManagedZone"))
		})
	})
}

// Private helpers ------------------------------------------------------------

type gkeMockRecord struct {
	typeToken string
	name      string
	inputs    resource.PropertyMap
}

type gkeTestMocks struct {
	mu      sync.Mutex
	records []gkeMockRecord
}

func (m *gkeTestMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := a.Inputs.Copy()
	switch a.TypeToken {
	case "gcp:compute/network:Network":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/cloudvoyant-openbase/global/networks/" + outs["name"].StringValue())
	case "gcp:compute/subnetwork:Subnetwork":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/cloudvoyant-openbase/regions/us-east1/subnetworks/" + outs["name"].StringValue())
	case "gcp:container/cluster:Cluster":
		outs["endpoint"] = resource.NewStringProperty("34.73.10.20")
		outs["masterAuth"] = resource.NewObjectProperty(resource.PropertyMap{
			"clusterCaCertificate": resource.NewStringProperty("LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t"),
		})
	case "gcp:dns/managedZone:ManagedZone":
		outs["nameServers"] = resource.NewArrayProperty([]resource.PropertyValue{
			resource.NewStringProperty("ns-cloud-a1.googledomains.com."),
			resource.NewStringProperty("ns-cloud-a2.googledomains.com."),
		})
	case "gcp:serviceaccount/account:Account":
		accountID := outs["accountId"].StringValue()
		outs["email"] = resource.NewStringProperty(accountID + "@cloudvoyant-openbase.iam.gserviceaccount.com")
		outs["name"] = resource.NewStringProperty("projects/cloudvoyant-openbase/serviceAccounts/" + accountID + "@cloudvoyant-openbase.iam.gserviceaccount.com")
	case "gcp:iam/workloadIdentityPool:WorkloadIdentityPool":
		outs["name"] = resource.NewStringProperty("projects/785485436615/locations/global/workloadIdentityPools/" + outs["workloadIdentityPoolId"].StringValue())
	}
	m.records = append(m.records, gkeMockRecord{typeToken: a.TypeToken, name: a.Name, inputs: outs})
	return a.Name + "_id", outs, nil
}

func (*gkeTestMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	outs := a.Args.Copy()
	if a.Token == "gcp:organizations/getProject:getProject" {
		outs["number"] = resource.NewStringProperty("785485436615")
	}
	if a.Token == "gcp:secretmanager/getSecretVersion:getSecretVersion" {
		outs["secretData"] = resource.NewStringProperty(`{"clientId":"cid","clientSecret":"csec"}`)
	}
	return outs, nil
}

func (m *gkeTestMocks) findFirst(typeToken string) (gkeMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken {
			return r, true
		}
	}
	return gkeMockRecord{}, false
}

func (m *gkeTestMocks) findNodePool(poolName string) (gkeMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == "gcp:container/nodePool:NodePool" && r.inputs["name"].StringValue() == poolName {
			return r, true
		}
	}
	return gkeMockRecord{}, false
}

func (m *gkeTestMocks) count(typeToken string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.typeToken == typeToken {
			n++
		}
	}
	return n
}
