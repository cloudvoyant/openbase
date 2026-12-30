package pulumix_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

func TestPulumix(t *testing.T) {
	t.Run("given typed Pulumi Output helpers", func(t *testing.T) {
		t.Run("when evaluating IsSet, Secret, Unsecret, OptionalString, OrDefaultString, and BoolFromString", func(t *testing.T) {
			// Arrange
			var (
				zeroIsSet  bool
				valIsSet   bool
				optEmpty   string
				optVal     string
				secretVal  string
				unsecVal   string
				defZero    string
				defBlank   string
				defNonZero string
				boolTrue   bool
				boolFall   bool
			)

			// Act
			var wg sync.WaitGroup
			captureStr := func(out pulumi.StringOutput, dst *string) {
				wg.Add(1)
				out.ApplyT(func(v string) error {
					*dst = v
					wg.Done()
					return nil
				})
			}
			captureBool := func(out pulumi.BoolOutput, dst *bool) {
				wg.Add(1)
				out.ApplyT(func(v bool) error {
					*dst = v
					wg.Done()
					return nil
				})
			}
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				var zero pulumi.StringOutput
				zeroIsSet = pulumix.IsSet(zero)
				setOut := pulumi.String("hello").ToStringOutput()
				valIsSet = pulumix.IsSet(setOut)

				captureStr(pulumix.OptionalString(nil), &optEmpty)
				captureStr(pulumix.OptionalString(pulumi.String("ok")), &optVal)
				captureStr(pulumix.OptionalSecretString(pulumi.String("tok")), &secretVal)
				captureStr(pulumix.Unsecret(pulumix.Secret(setOut)), &unsecVal)
				captureStr(pulumix.OrDefaultString(zero, "fallback"), &defZero)
				captureStr(pulumix.OrDefaultString(pulumi.String("  ").ToStringOutput(), "fallback"), &defBlank)
				captureStr(pulumix.OrDefaultString(pulumi.String(" custom ").ToStringOutput(), "fallback"), &defNonZero)
				captureBool(pulumix.BoolFromString(pulumi.String("true").ToStringOutput(), false), &boolTrue)
				captureBool(pulumix.BoolFromString(pulumi.String("nope").ToStringOutput(), true), &boolFall)
				return nil
			}, pulumi.WithMocks("proj", "dev", testutils.NewPulumiMocks()))
			wg.Wait()

			// Assert
			require.NoError(t, err)

			t.Run("then IsSet distinguishes zero and non-zero outputs", func(t *testing.T) {
				assert.False(t, zeroIsSet)
				assert.True(t, valIsSet)
			})

			t.Run("then OptionalString, Secret, and Unsecret resolve expected string values", func(t *testing.T) {
				assert.Equal(t, "", optEmpty)
				assert.Equal(t, "ok", optVal)
				assert.Equal(t, "tok", secretVal)
				assert.Equal(t, "hello", unsecVal)
			})

			t.Run("then OrDefaultString and BoolFromString apply fallbacks accurately", func(t *testing.T) {
				assert.Equal(t, "fallback", defZero)
				assert.Equal(t, "fallback", defBlank)
				assert.Equal(t, "custom", defNonZero)
				assert.True(t, boolTrue)
				assert.True(t, boolFall)
			})
		})
	})

	t.Run("given Pulumi.yaml documents and stack names", func(t *testing.T) {
		t.Run("when parsing Pulumi.yaml with comments and quotes, then name and backend.url are extracted", func(t *testing.T) {
			// Arrange
			doc := "name: \"difflab-io\" # project name\nruntime: go\nbackend:\n  url: 'gs://org-pulumi-state'\n"

			// Act
			proj, backend := pulumix.ParsePulumiYAML(doc)

			// Assert
			require.Equal(t, "difflab-io", proj)
			require.Equal(t, "gs://org-pulumi-state", backend)
		})

		t.Run("when parsing 3-part and 2-part stack names, then org, project, and stack are split accurately", func(t *testing.T) {
			// Act
			three := pulumix.ParseStackName("cloudvoyant/difflab-io/dev")
			two := pulumix.ParseStackName("difflab-io/dev")

			// Assert
			require.Equal(t, pulumix.ParsedStack{Org: "cloudvoyant", Project: "difflab-io", Stack: "dev", FullName: "cloudvoyant/difflab-io/dev"}, three)
			require.Equal(t, pulumix.ParsedStack{Org: "organization", Project: "difflab-io", Stack: "dev", FullName: "difflab-io/dev"}, two)
		})
	})

	t.Run("given a real local file:// Pulumi backend with a deployed stack", func(t *testing.T) {
		// Arrange — real Pulumi stack in a temp file:// backend (no mocks at the integration layer).
		tmp := t.TempDir()
		backendDir := filepath.Join(tmp, "backend")
		projDir := filepath.Join(tmp, "proj")
		homeDir := filepath.Join(tmp, "pulumi-home")
		require.NoError(t, os.MkdirAll(backendDir, 0o755))
		require.NoError(t, os.MkdirAll(projDir, 0o755))
		require.NoError(t, os.MkdirAll(homeDir, 0o755))

		yamlDoc := "name: demo-app\nruntime: yaml\noutputs:\n  serviceUrl: https://demo.based.cloudvoyant.io\n"
		require.NoError(t, os.WriteFile(filepath.Join(projDir, "Pulumi.yaml"), []byte(yamlDoc), 0o644))

		backendURL := "file://" + filepath.ToSlash(backendDir)
		t.Setenv("PULUMI_HOME", homeDir)
		t.Setenv("PULUMI_CONFIG_PASSPHRASE", "")

		env := []string{"PULUMI_BACKEND_URL=" + backendURL, "PULUMI_SKIP_UPDATE_CHECK=true"}
		_, err := osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"login", backendURL}, Dir: projDir, Env: env})
		require.NoError(t, err)
		_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"stack", "init", "dev", "--non-interactive"}, Dir: projDir, Env: env})
		require.NoError(t, err)
		_, err = osx.Run(context.Background(), osx.ExecSpec{Name: "pulumi", Args: []string{"up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview"}, Dir: projDir, Env: env})
		require.NoError(t, err)

		t.Run("when calling ListRemoteStacks and ReadRemoteStackOutputs", func(t *testing.T) {
			// Act
			stacks, listErr := pulumix.ListRemoteStacks(context.Background(), backendURL)
			outs, outErr := pulumix.ReadRemoteStackOutputs(context.Background(), backendURL, "organization/demo-app/dev")

			// Assert
			t.Run("then the deployed stack is listed", func(t *testing.T) {
				require.NoError(t, listErr)
				require.Len(t, stacks, 1)
				require.Equal(t, "organization/demo-app/dev", stacks[0].Name)
			})

			t.Run("then stack outputs are decoded accurately", func(t *testing.T) {
				require.NoError(t, outErr)
				require.Equal(t, "https://demo.based.cloudvoyant.io", outs["serviceUrl"])
			})
		})
	})
}
