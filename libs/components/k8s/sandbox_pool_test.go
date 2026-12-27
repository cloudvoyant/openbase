package k8s_test

import (
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/components/k8s"
)

// Public API -----------------------------------------------------------------

func TestSandboxPool(t *testing.T) {
	t.Run("given invalid SandboxPoolArgs", func(t *testing.T) {
		t.Run("when Cluster or BaseImage is missing, then NewSandboxPool rejects with sentinel errors", func(t *testing.T) {
			// Arrange / Act.
			errNoCluster := pulumi.RunErr(func(ctx *pulumi.Context) error {
				_, err := k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
					BaseImage: pulumi.String("ghcr.io/cloudvoyant/sandbox:latest"),
				})
				return err
			}, pulumi.WithMocks("premise-io", "dev", newK8sMocks()))

			errNoImage := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{Kubeconfig: pulumi.String("kc")})
				if err != nil {
					return err
				}
				_, err = k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{Cluster: cl})
				return err
			}, pulumi.WithMocks("premise-io", "dev", newK8sMocks()))

			// Assert.
			require.ErrorIs(t, errNoCluster, k8s.ErrClusterRequired)
			require.ErrorIs(t, errNoImage, k8s.ErrImageRequired)
		})
	})

	t.Run("given a valid SandboxPoolArgs with gVisor RuntimeClassName and MaxSandboxes", func(t *testing.T) {
		t.Run("when provisioned and linked to a Service, then isolated Namespace, ResourceQuota, RBAC, egress NetworkPolicy, SandboxTemplate, and Links bindings are created", func(t *testing.T) {
			// Arrange.
			mocks := newK8sMocks()
			var pool *k8s.SandboxPool
			envCh := make(chan [2]string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				cl, err := k8s.NewCluster(ctx, "k8s", &k8s.ClusterArgs{
					Org:        "cloudvoyant",
					Kubeconfig: pulumi.String("kc"),
				})
				if err != nil {
					return err
				}
				pool, err = k8s.NewSandboxPool(ctx, "sandboxes", &k8s.SandboxPoolArgs{
					Cluster:          cl,
					RuntimeClassName: "gvisor",
					NodeSelector:     map[string]string{"cloud.google.com/gke-sandbox": "true"},
					Tolerations: []k8s.Toleration{
						{Key: "sandbox.gke.io/runtime", Operator: "Equal", Value: "gvisor", Effect: "NoSchedule"},
					},
					BaseImage:    pulumi.String("ghcr.io/cloudvoyant/agent-sandbox:v1"),
					MaxSandboxes: 5,
					IdleTTLSecs:  600,
				})
				if err != nil {
					return err
				}
				api, err := k8s.NewService(ctx, "premise-api", &k8s.ServiceArgs{
					Cluster:    cl,
					Image:      pulumi.String("ghcr.io/cloudvoyant/premise-api:dev"),
					Visibility: k8s.VisibilityPrivate,
					Links:      []core.Resource{pool},
				})
				if err != nil {
					return err
				}
				pulumi.All(api.ResolvedEnv["SANDBOX_NAMESPACE"], api.ResolvedEnv["SANDBOX_TEMPLATE_NAME"]).ApplyT(func(vs []any) string {
					envCh <- [2]string{vs[0].(string), vs[1].(string)}
					return ""
				})
				return nil
			}, pulumi.WithMocks("premise-io", "dev", mocks))

			// Assert.
			require.NoError(t, err)
			require.NotNil(t, pool)
			require.Equal(t, "premise-io-dev-sandboxes", pool.Namespace)
			require.Equal(t, 5, pool.MaxSandboxes)
			require.Equal(t, 600, pool.IdleTTLSecs)

			bound := <-envCh
			require.Equal(t, "premise-io-dev-sandboxes", bound[0])
			require.Equal(t, "premise-io-dev-sandboxes", bound[1])

			mocks.assertCount(t, "kubernetes:core/v1:ResourceQuota", 1)
			mocks.assertCount(t, "kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate", 1)

			// Verify ResourceQuota pod cap == 5.
			quotas := mocks.find("kubernetes:core/v1:ResourceQuota")
			require.Equal(t, "5", quotas[0].Inputs["spec"].ObjectValue()["hard"].ObjectValue()["pods"].StringValue())

			// Verify SandboxTemplate carries runtimeClassName: gvisor, networkPolicyManagement: Unmanaged, and idle TTL annotation.
			tmpls := mocks.find("kubernetes:extensions.agents.x-k8s.io/v1beta1:SandboxTemplate")
			tmplMeta := tmpls[0].Inputs["metadata"].ObjectValue()
			require.Equal(t, "600", tmplMeta["annotations"].ObjectValue()["openbase.io/idle-ttl-secs"].StringValue())
			tmplSpec := tmpls[0].Inputs["spec"].ObjectValue()
			require.Equal(t, "Unmanaged", tmplSpec["networkPolicyManagement"].StringValue())
			podSpec := tmplSpec["podTemplate"].ObjectValue()["spec"].ObjectValue()
			require.Equal(t, "gvisor", podSpec["runtimeClassName"].StringValue())
			require.Equal(t, k8s.DefaultSandboxServiceAccount, podSpec["serviceAccountName"].StringValue())
			require.False(t, podSpec["automountServiceAccountToken"].BoolValue())

			// Verify SandboxPool NetworkPolicy blocks 169.254.0.0/16 and RFC1918 CIDRs.
			netpols := mocks.find("kubernetes:networking.k8s.io/v1:NetworkPolicy")
			foundSandboxNP := false
			for _, np := range netpols {
				if np.Inputs["metadata"].ObjectValue()["name"].StringValue() == "sandbox-isolation" {
					foundSandboxNP = true
					egress := np.Inputs["spec"].ObjectValue()["egress"].ArrayValue()
					require.Len(t, egress, 2)
					excepts := egress[1].ObjectValue()["to"].ArrayValue()[0].ObjectValue()["ipBlock"].ObjectValue()["except"].ArrayValue()
					require.GreaterOrEqual(t, len(excepts), 4)
					require.Equal(t, "169.254.0.0/16", excepts[0].StringValue())
				}
			}
			require.True(t, foundSandboxNP, "expected sandbox-isolation NetworkPolicy")
		})
	})
}
