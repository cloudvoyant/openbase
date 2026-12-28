package k8s_test

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Public API -----------------------------------------------------------------

func TestCluster(t *testing.T) {
	t.Run("given k8s.NewCluster in infra/platform", func(t *testing.T) {
		t.Run("when provisioned with InternalAuth, TLSClusterIssuer, and InternalGatewayClassName, then Gateways, Certificate, bypass Secret, and openbaseManifest are registered", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			var cluster *k8s.Cluster
			outCh := make(chan map[string]string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				var err error
				cluster, err = k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:                      "cloudvoyant",
					Kubeconfig:               pulumi.String("apiVersion: v1\nkind: Config"),
					GatewayClassName:         "eg",
					InternalGatewayClassName: "eg-internal",
					BaseDomain:               pulumi.String("gcp.cloudvoyant.io"),
					InternalBaseDomain:       pulumi.String("int.gcp.cloudvoyant.io"),
					TLSClusterIssuer:         "letsencrypt-dns",
					DefaultCPURequest:        "150m",
					DefaultMemoryRequest:     "384Mi",
					InternalAuth: &k8s.EdgeAuthConfig{
						OIDCIssuerURL:    pulumi.String("https://staff.cloudvoyant.io"),
						OIDCClientID:     pulumi.String("staff-client"),
						OIDCClientSecret: pulumi.String("staff-secret"),
						JWTIssuerURL:     pulumi.String("https://ci.cloudvoyant.io"),
						JWTAudiences:     []string{"openbase-ci"},
						PublicPaths:      []string{"/healthz"},
					},
				})
				if err != nil {
					return err
				}
				pulumi.All(
					cluster.ClusterID,
					cluster.PublicGatewayName,
					cluster.InternalGatewayName,
					cluster.TLSSecretName,
					cluster.ProtectionBypassHeader,
					cluster.ProtectionBypassSecret,
					cluster.InternalAuthJWTJWKSURI,
				).ApplyT(func(vs []any) string {
					outCh <- map[string]string{
						"clusterId":  vs[0].(string),
						"publicGw":   vs[1].(string),
						"internalGw": vs[2].(string),
						"tlsSecret":  vs[3].(string),
						"bypassHdr":  vs[4].(string),
						"bypassSec":  vs[5].(string),
						"jwksUri":    vs[6].(string),
					}
					return ""
				})
				return nil
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			require.NotNil(t, cluster)
			vals := <-outCh
			require.Equal(t, "cloudvoyant-k8s", vals["clusterId"])
			require.Equal(t, "k8s-public", vals["publicGw"])
			require.Equal(t, "k8s-internal", vals["internalGw"])
			require.Equal(t, "k8s-wildcard-tls", vals["tlsSecret"])
			require.Equal(t, k8s.DefaultBypassHeaderName, vals["bypassHdr"])
			require.Equal(t, "generated-random-password", vals["bypassSec"])
			require.Equal(t, "https://ci.cloudvoyant.io/.well-known/jwks.json", vals["jwksUri"])
			mocks.assertCount(t, "kubernetes:core/v1:Namespace", 1)
			mocks.assertCount(t, "kubernetes:gateway.networking.k8s.io/v1:Gateway", 2)
			mocks.assertCount(t, "kubernetes:cert-manager.io/v1:Certificate", 1)
			mocks.assertCount(t, "random:index/randomPassword:RandomPassword", 1)
		})

		t.Run("when InstallAddons is enabled, then Envoy Gateway, Knative Serving, cert-manager, and agent-sandbox manifests are registered", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:              "cloudvoyant",
					Kubeconfig:       pulumi.String("apiVersion: v1\nkind: Config"),
					BaseDomain:       pulumi.String("gcp.cloudvoyant.io"),
					TLSClusterIssuer: "letsencrypt-dns",
					InstallAddons:    true,
				})
				return err
			}, pulumi.WithMocks("platform", "platform", mocks))

			// Assert.
			require.NoError(t, err)
			mocks.assertCount(t, "kubernetes:yaml/v2:ConfigFile", 6)
		})
	})

	t.Run("given multi-cluster aliases in infra/platform", func(t *testing.T) {
		t.Run("when LookupCluster omits alias with multiple clusters registered, then resolving attributes fails with core.ErrAmbiguousResource", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				nonProd, err := k8s.NewCluster(ctx, "k8s-nonprod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kubeconfig-nonprod"),
					BaseDomain: pulumi.String("nonprod.gcp.cloudvoyant.io"),
				})
				if err != nil {
					return err
				}
				prod, err := k8s.NewCluster(ctx, "k8s-prod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kubeconfig-prod"),
					BaseDomain: pulumi.String("prod.gcp.cloudvoyant.io"),
				})
				if err != nil {
					return err
				}
				plat := core.NewLocalAccountScopeRef("org/platform/platform", map[string]core.AccountResource{
					"k8s-nonprod": nonProd,
					"k8s-prod":    prod,
				})
				ambiguous := k8s.LookupCluster(plat)
				ctx.Export("clusterId", ambiguous.ClusterID)
				return nil
			}, pulumi.WithMocks("difflab", "dev", mocks))

			// Assert.
			require.Error(t, err)
			require.True(t, errors.Is(err, core.ErrAmbiguousResource), "expected ErrAmbiguousResource, got: %v", err)
		})

		t.Run("when LookupCluster passes an explicit alias, then it resolves that cluster's clusterId and baseDomain", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			gotCh := make(chan [4]string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				nonProd, err := k8s.NewCluster(ctx, "k8s-nonprod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					ClusterID:  "cluster-nonprod",
					Kubeconfig: pulumi.String("kubeconfig-nonprod"),
					BaseDomain: pulumi.String("nonprod.gcp.cloudvoyant.io"),
				})
				if err != nil {
					return err
				}
				prod, err := k8s.NewCluster(ctx, "k8s-prod", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					ClusterID:  "cluster-prod",
					Kubeconfig: pulumi.String("kubeconfig-prod"),
					BaseDomain: pulumi.String("prod.gcp.cloudvoyant.io"),
					InternalAuth: &k8s.EdgeAuthConfig{
						OIDCIssuerURL:    pulumi.String("https://accounts.google.com"),
						OIDCClientID:     pulumi.String("google-client-id"),
						OIDCClientSecret: pulumi.String("google-client-secret"),
						OIDCRedirectURL:  pulumi.String("https://auth.gcp.cloudvoyant.io/oauth2/callback"),
						OIDCCookieDomain: pulumi.String("gcp.cloudvoyant.io"),
					},
				})
				if err != nil {
					return err
				}
				plat := core.NewLocalAccountScopeRef("org/platform/platform", map[string]core.AccountResource{
					"k8s-nonprod": nonProd,
					"k8s-prod":    prod,
				})
				ref := k8s.LookupCluster(plat, "k8s-prod")
				pulumi.All(ref.ClusterID, ref.BaseDomain, ref.InternalAuthOIDCRedirectURL, ref.InternalAuthOIDCCookieDomain).ApplyT(func(vs []any) string {
					gotCh <- [4]string{vs[0].(string), vs[1].(string), vs[2].(string), vs[3].(string)}
					return ""
				})
				return nil
			}, pulumi.WithMocks("difflab", "prod", mocks))

			// Assert.
			require.NoError(t, err)
			got := <-gotCh
			require.Equal(t, "cluster-prod", got[0])
			require.Equal(t, "prod.gcp.cloudvoyant.io", got[1])
			require.Equal(t, "https://auth.gcp.cloudvoyant.io/oauth2/callback", got[2])
			require.Equal(t, "gcp.cloudvoyant.io", got[3])
		})
	})
}

// Private helpers ------------------------------------------------------------

type mockRecord struct {
	Type   string
	Name   string
	Inputs resource.PropertyMap
}

type k8sMocks struct {
	mu      sync.Mutex
	records []mockRecord
}

func newK8sMocks() *k8sMocks {
	return &k8sMocks{}
}

func (m *k8sMocks) NewResource(args pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	m.records = append(m.records, mockRecord{
		Type:   args.TypeToken,
		Name:   args.Name,
		Inputs: args.Inputs.Copy(),
	})
	m.mu.Unlock()

	outs := args.Inputs.Copy()
	if args.TypeToken == "random:index/randomPassword:RandomPassword" {
		outs["result"] = resource.NewStringProperty("generated-random-password")
	}
	if strings.HasPrefix(args.TypeToken, "gcp:storage/bucket:Bucket") {
		name := args.Inputs["name"].StringValue()
		outs["name"] = resource.NewStringProperty(name)
		outs["url"] = resource.NewStringProperty("gs://" + name)
	}
	return args.Name + "-id", outs, nil
}

func (m *k8sMocks) Call(pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return resource.PropertyMap{}, nil
}

func (m *k8sMocks) count(typeToken string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.records {
		if r.Type == typeToken {
			n++
		}
	}
	return n
}

func (m *k8sMocks) assertCount(t *testing.T, typeToken string, want int) {
	t.Helper()
	require.Equal(t, want, m.count(typeToken), "unexpected count for %s", typeToken)
}

func (m *k8sMocks) find(typeToken string) []mockRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mockRecord
	for _, r := range m.records {
		if r.Type == typeToken {
			out = append(out, r)
		}
	}
	return out
}

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }
