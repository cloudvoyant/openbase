package openbase_test

import (
	"errors"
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

func TestManagedClusterUnit(t *testing.T) {
	t.Run("given openbase.NewManagedCluster targeting a gcp.GKECluster with InternalAuth.OIDCSecret", func(t *testing.T) {
		t.Run("when provisioned on platform, then Helm releases, GatewayClass, ClusterIssuer, Knative, agent-sandbox, and derived OIDC redirect/cookie domain synthesize cleanly", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()
			gwIPCh := make(chan string, 1)
			cloudCh := make(chan string, 1)
			orchCh := make(chan string, 1)
			var hasK8sEscapeHatch bool

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				gcpAcc, err := gcp.NewAccount(ctx, "gcp", &gcp.AccountArgs{
					Org:         "cloudvoyant",
					GCPProject:  pulumi.String("devops-466002"),
					SkipKeyRing: true,
				})
				if err != nil {
					return err
				}
				gke, err := gcp.NewGKECluster(ctx, "platform-gke", &gcp.GKEClusterArgs{
					Org:             "cloudvoyant",
					Account:         gcpAcc,
					Zone:            "us-east1-b",
					ACMEDNSZoneName: "acme.based.cloudvoyant.io",
				}, pulumi.Protect(true))
				if err != nil {
					return err
				}
				cl, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Org:        "cloudvoyant",
					Default:    true,
					Target:     gke,
					BaseDomain: "based.cloudvoyant.io",
					InternalAuth: &openbase.InternalAuthConfig{
						OIDCSecret: gcp.Secret(ctx, gcpAcc, "platform-internal-oidc"),
					},
					ACMEEmail: "ops@cloudvoyant.io",
				})
				if err != nil {
					return err
				}
				hasK8sEscapeHatch = cl.K8s() != nil && cl.K8s().Provider != nil
				cl.PublicGatewayIP.ApplyT(func(v string) string { gwIPCh <- v; return v })
				cl.Cloud.ApplyT(func(v string) string { cloudCh <- v; return v })
				cl.Orchestrator.ApplyT(func(v string) string { orchCh <- v; return v })
				return nil
			}, pulumi.WithMocks("openbase", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.True(t, hasK8sEscapeHatch)
			require.Equal(t, "104.196.150.137", <-gwIPCh)
			require.Equal(t, "gcp", <-cloudCh)
			require.Equal(t, "k8s", <-orchCh)

			t.Run("then Envoy Gateway and cert-manager are installed as Helm releases with chart values instead of SSA patches", func(t *testing.T) {
				// Assert.
				require.Equal(t, 2, mocks.count("kubernetes:helm.sh/v3:Release"))
				eg, ok := mocks.findByName("kubernetes:helm.sh/v3:Release", "gcp-shared-helm-envoy-gateway")
				require.True(t, ok)
				require.Equal(t, "oci://docker.io/envoyproxy/gateway-helm", eg.inputs["chart"].StringValue())
				require.Equal(t, openbase.DefaultEnvoyGatewayVersion, eg.inputs["version"].StringValue())
				egVals := eg.inputs["values"].ObjectValue()["config"].ObjectValue()["envoyGateway"].ObjectValue()
				require.True(t, egVals["extensionApis"].ObjectValue()["enableBackend"].BoolValue())

				cm, ok := mocks.findByName("kubernetes:helm.sh/v3:Release", "gcp-shared-helm-cert-manager")
				require.True(t, ok)
				require.Equal(t, "cert-manager", cm.inputs["chart"].StringValue())
				require.Equal(t, openbase.DefaultCertManagerVersion, cm.inputs["version"].StringValue())
				cmVals := cm.inputs["values"].ObjectValue()
				require.True(t, cmVals["crds"].ObjectValue()["enabled"].BoolValue())
				saAnns := cmVals["serviceAccount"].ObjectValue()["annotations"].ObjectValue()
				require.Contains(t, saAnns["iam.gke.io/gcp-service-account"].StringValue(), "@devops-466002.iam.gserviceaccount.com")
			})

			t.Run("then GatewayClass, ClusterIssuer, Knative local Gateway, and wildcard Certificate are provisioned", func(t *testing.T) {
				// Assert.
				require.Equal(t, 1, mocks.count("kubernetes:gateway.networking.k8s.io/v1:GatewayClass"))
				require.Equal(t, 1, mocks.count("kubernetes:cert-manager.io/v1:ClusterIssuer"))
				require.Equal(t, 1, mocks.count("kubernetes:cert-manager.io/v1:Certificate"))
				require.Equal(t, 2, mocks.count("kubernetes:gateway.networking.k8s.io/v1:Gateway"))
				require.Equal(t, 4, mocks.count("kubernetes:yaml/v2:ConfigFile"))
			})
		})

		t.Run("when duplicate cluster names, multiple Default: true clusters, or missing Target are configured, then NewManagedCluster fails fast", func(t *testing.T) {
			// Act.
			errNoTarget := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "bad", &openbase.ManagedClusterArgs{})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			errDupName := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if _, err := openbase.NewManagedCluster(ctx, "shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-1")),
					BaseDomain: "a.example.com",
					SkipAddons: true,
				}); err != nil {
					return err
				}
				_, err := openbase.NewManagedCluster(ctx, "shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-2")),
					BaseDomain: "b.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			errMultiDefault := pulumi.RunErr(func(ctx *pulumi.Context) error {
				if _, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Default:    true,
					Target:     openbase.Kubeconfig(pulumi.String("kube-1")),
					BaseDomain: "a.example.com",
					SkipAddons: true,
				}); err != nil {
					return err
				}
				_, err := openbase.NewManagedCluster(ctx, "aws-prod", &openbase.ManagedClusterArgs{
					Default:    true,
					Target:     openbase.Kubeconfig(pulumi.String("kube-2")),
					BaseDomain: "b.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("openbase", "platform", newOpenBaseMocks()))

			// Assert.
			require.ErrorIs(t, errNoTarget, openbase.ErrTargetRequired)
			require.ErrorIs(t, errDupName, core.ErrDuplicateClusterName)
			require.ErrorIs(t, errMultiDefault, core.ErrMultipleDefaultClusters)
		})

		t.Run("when a dedicated shared cluster reuses a platform cluster name, then NewManagedCluster fails fast with core.ErrDuplicateClusterName", func(t *testing.T) {
			// Arrange.
			mocks := newOpenBaseMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := openbase.NewManagedCluster(ctx, "gcp-shared", &openbase.ManagedClusterArgs{
					Target:     openbase.Kubeconfig(pulumi.String("kube-shared")),
					BaseDomain: "dedicated.example.com",
					SkipAddons: true,
				})
				return err
			}, pulumi.WithMocks("difflab-io-shared", "shared", mocks))

			// Assert.
			require.True(t, errors.Is(err, core.ErrDuplicateClusterName), "expected ErrDuplicateClusterName, got %v", err)
		})
	})
}

// Private helpers ------------------------------------------------------------

type openBaseMockRecord struct {
	typeToken string
	name      string
	inputs    resource.PropertyMap
}

type openBaseMocks struct {
	mu                     sync.Mutex
	records                []openBaseMockRecord
	platformStackOutputs   resource.PropertyValue
	sharedStackOutputs     resource.PropertyValue
	stackReferenceCallCnt  int
	stackReferenceLastName string
}

func newOpenBaseMocks() *openBaseMocks {
	return &openBaseMocks{
		platformStackOutputs: defaultPlatformManifestOutputs("gcp-shared", true, "aws-prod", false),
		sharedStackOutputs:   defaultSharedManifestOutputs(""),
	}
}

func (m *openBaseMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	outs := a.Inputs.Copy()
	switch a.TypeToken {
	case "pulumi:pulumi:StackReference":
		m.stackReferenceCallCnt++
		stackName := a.Inputs["name"].StringValue()
		m.stackReferenceLastName = stackName
		if stackName == "organization/openbase/platform" || stackName == "organization/platform/platform" {
			outs["outputs"] = m.platformStackOutputs
		} else {
			outs["outputs"] = m.sharedStackOutputs
		}
	case "gcp:compute/network:Network":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/devops-466002/global/networks/" + outs["name"].StringValue())
	case "gcp:compute/subnetwork:Subnetwork":
		outs["selfLink"] = resource.NewStringProperty("https://www.googleapis.com/compute/v1/projects/devops-466002/regions/us-east1/subnetworks/" + outs["name"].StringValue())
	case "gcp:container/cluster:Cluster":
		outs["endpoint"] = resource.NewStringProperty("34.73.10.20")
		outs["masterAuth"] = resource.NewObjectProperty(resource.PropertyMap{
			"clusterCaCertificate": resource.NewStringProperty("LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0t"),
		})
	case "gcp:dns/managedZone:ManagedZone":
		outs["nameServers"] = resource.NewArrayProperty([]resource.PropertyValue{
			resource.NewStringProperty("ns-cloud-a1.googledomains.com."),
		})
	case "gcp:serviceaccount/account:Account":
		accountID := outs["accountId"].StringValue()
		outs["email"] = resource.NewStringProperty(accountID + "@devops-466002.iam.gserviceaccount.com")
		outs["name"] = resource.NewStringProperty("projects/devops-466002/serviceAccounts/" + accountID + "@devops-466002.iam.gserviceaccount.com")
	case "gcp:iam/workloadIdentityPool:WorkloadIdentityPool":
		outs["name"] = resource.NewStringProperty("projects/486452932134/locations/global/workloadIdentityPools/" + outs["workloadIdentityPoolId"].StringValue())
	case "gcp:storage/bucket:Bucket":
		outs["url"] = resource.NewStringProperty("gs://" + outs["name"].StringValue())
	case "random:index/randomPassword:RandomPassword":
		outs["result"] = resource.NewStringProperty("generated-bypass-secret-value")
	case "kubernetes:gateway.networking.k8s.io/v1:Gateway":
		outs["status"] = resource.NewObjectProperty(resource.PropertyMap{
			"addresses": resource.NewArrayProperty([]resource.PropertyValue{
				resource.NewObjectProperty(resource.PropertyMap{
					"type":  resource.NewStringProperty("IPAddress"),
					"value": resource.NewStringProperty("104.196.150.137"),
				}),
			}),
		})
	}
	m.records = append(m.records, openBaseMockRecord{typeToken: a.TypeToken, name: a.Name, inputs: outs})
	return a.Name + "_id", outs, nil
}

func (*openBaseMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	outs := a.Args.Copy()
	if a.Token == "gcp:organizations/getProject:getProject" {
		outs["number"] = resource.NewStringProperty("486452932134")
	}
	if a.Token == "gcp:secretmanager/getSecretVersion:getSecretVersion" {
		outs["secretData"] = resource.NewStringProperty(`{"issuerUrl":"https://accounts.google.com","clientId":"oidc-cid","clientSecret":"oidc-csec","redirectUrl":"https://stale.example.com/callback","cookieDomain":"stale.example.com"}`)
	}
	return outs, nil
}

func (m *openBaseMocks) count(typeToken string) int {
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

func (m *openBaseMocks) findByName(typeToken, name string) (openBaseMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken && r.name == name {
			return r, true
		}
	}
	return openBaseMockRecord{}, false
}

func (m *openBaseMocks) findFirst(typeToken string) (openBaseMockRecord, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.records {
		if r.typeToken == typeToken {
			return r, true
		}
	}
	return openBaseMockRecord{}, false
}

func defaultPlatformManifestOutputs(firstName string, firstDef bool, secondName string, secondDef bool) resource.PropertyValue {
	strBool := func(b bool) string {
		if b {
			return "true"
		}
		return "false"
	}
	resMap := resource.PropertyMap{
		resource.PropertyKey(firstName): resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("openbase-cluster"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"clusterId":              resource.NewStringProperty("cloudvoyant-" + firstName),
				"clusterName":            resource.NewStringProperty("cloudvoyant-" + firstName),
				"cloud":                  resource.NewStringProperty("gcp"),
				"orchestrator":           resource.NewStringProperty("k8s"),
				"default":                resource.NewStringProperty(strBool(firstDef)),
				"baseDomain":             resource.NewStringProperty("based.cloudvoyant.io"),
				"gatewayNamespace":       resource.NewStringProperty("openbase-gateway"),
				"publicGatewayName":      resource.NewStringProperty("k8s-public"),
				"tlsSecretName":          resource.NewStringProperty("k8s-wildcard-tls"),
				"protectionBypassHeader": resource.NewStringProperty("x-openbase-protection-bypass"),
				"protectionBypassSecret": resource.NewStringProperty("secret-bypass"),
				"gcpProjectNumber":       resource.NewStringProperty("486452932134"),
				"workloadIdentityPool":   resource.NewStringProperty("devops-466002.svc.id.goog"),
				"hasInternalAuth":        resource.NewStringProperty("true"),
			}),
		}),
	}
	if secondName != "" {
		resMap[resource.PropertyKey(secondName)] = resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("openbase-cluster"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"clusterId":              resource.NewStringProperty("cloudvoyant-" + secondName),
				"clusterName":            resource.NewStringProperty("cloudvoyant-" + secondName),
				"cloud":                  resource.NewStringProperty("aws"),
				"orchestrator":           resource.NewStringProperty("k8s"),
				"default":                resource.NewStringProperty(strBool(secondDef)),
				"baseDomain":             resource.NewStringProperty("aws.cloudvoyant.io"),
				"gatewayNamespace":       resource.NewStringProperty("openbase-gateway"),
				"publicGatewayName":      resource.NewStringProperty("aws-public"),
				"protectionBypassHeader": resource.NewStringProperty("x-openbase-protection-bypass"),
				"protectionBypassSecret": resource.NewStringProperty("aws-bypass"),
				"hasInternalAuth":        resource.NewStringProperty("true"),
			}),
		})
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
			"org":       resource.NewStringProperty("cloudvoyant"),
			"resources": resource.NewObjectProperty(resMap),
		}),
	})
}

func defaultSharedManifestOutputs(defaultCluster string) resource.PropertyValue {
	resMap := resource.PropertyMap{
		"gcp": resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("gcp-project"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"gcpProject":       resource.NewStringProperty("difflab-io"),
				"gcpProjectNumber": resource.NewStringProperty("999000111"),
			}),
		}),
	}
	if defaultCluster != "" {
		resMap["openbase"] = resource.NewObjectProperty(resource.PropertyMap{
			"kind": resource.NewStringProperty("openbase-project"),
			"attributes": resource.NewObjectProperty(resource.PropertyMap{
				"defaultCluster": resource.NewStringProperty(defaultCluster),
			}),
		})
	}
	return resource.NewObjectProperty(resource.PropertyMap{
		core.ManifestOutputKey: resource.NewObjectProperty(resource.PropertyMap{
			"org":       resource.NewStringProperty("cloudvoyant"),
			"project":   resource.NewStringProperty("difflab-io"),
			"resources": resource.NewObjectProperty(resMap),
		}),
	})
}
