package pulumix

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
)

// Fixtures -------------------------------------------------------------------

type fakeRunner struct {
	lastSpec osx.ExecSpec
	out      string
	err      error
}

func (f *fakeRunner) Run(_ context.Context, spec osx.ExecSpec) (string, error) {
	f.lastSpec = spec
	return f.out, f.err
}

func (f *fakeRunner) RunStreaming(_ context.Context, spec osx.ExecSpec) error {
	f.lastSpec = spec
	return f.err
}

// Tests ----------------------------------------------------------------------

func TestPulumiCLIHelpers(t *testing.T) {
	t.Run("given Pulumi.yaml content", func(t *testing.T) {
		t.Run("when name and backend.url are present with comments and quotes, then both are extracted", func(t *testing.T) {
			// Arrange
			doc := "name: \"difflab-io\" # project name\nruntime: go\nbackend:\n  url: 'gs://org-pulumi-state'\n"

			// Act
			proj, backend := ParsePulumiYAML(doc)

			// Assert
			require.Equal(t, "difflab-io", proj)
			require.Equal(t, "gs://org-pulumi-state", backend)
		})
	})

	t.Run("given Pulumi stack names", func(t *testing.T) {
		t.Run("when parsing 3-part and 2-part coordinates, then org, project, and stack are split accurately", func(t *testing.T) {
			// Act
			three := ParseStackName("cloudvoyant/difflab-io/dev")
			two := ParseStackName("difflab-io/dev")

			// Assert
			require.Equal(t, ParsedStack{Org: "cloudvoyant", Project: "difflab-io", Stack: "dev", FullName: "cloudvoyant/difflab-io/dev"}, three)
			require.Equal(t, ParsedStack{Org: "organization", Project: "difflab-io", Stack: "dev", FullName: "difflab-io/dev"}, two)
		})
	})

	t.Run("given a mocked CommandRunner", func(t *testing.T) {
		t.Run("when calling ListStacks with backend URL, then PULUMI_BACKEND_URL is passed and JSON decoded", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{out: `[{"name":"cloudvoyant/platform/platform","resourceCount":3}]`}

			// Act
			stacks, err := ListStacks(context.Background(), runner, "gs://state-bucket")

			// Assert
			require.NoError(t, err)
			require.Len(t, stacks, 1)
			require.Equal(t, "cloudvoyant/platform/platform", stacks[0].Name)
			require.Contains(t, runner.lastSpec.Env, "PULUMI_BACKEND_URL=gs://state-bucket")
		})

		t.Run("when calling ReadStackOutputs, then --show-secrets JSON map is decoded", func(t *testing.T) {
			// Arrange
			runner := &fakeRunner{out: `{"url":"https://app.based.cloudvoyant.io"}`}

			// Act
			outs, err := ReadStackOutputs(context.Background(), runner, "gs://state-bucket", "cloudvoyant/app/dev")

			// Assert
			require.NoError(t, err)
			require.Equal(t, "https://app.based.cloudvoyant.io", outs["url"])
			require.Equal(t, []string{"stack", "output", "--stack", "cloudvoyant/app/dev", "--json", "--show-secrets"}, runner.lastSpec.Args)
		})
	})
}
