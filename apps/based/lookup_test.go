package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Tests ----------------------------------------------------------------------

func TestLookupCommand(t *testing.T) {
	t.Run("given a real local Pulumi backend with multi-cluster platform and env manifests", func(t *testing.T) {
		bctx := setupRealBackendContext(t, map[[2]string]string{
			{"platform", "platform"}: `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      k8s-nonprod:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s-nonprod
          baseDomain: nonprod.based.cloudvoyant.io
          protectionBypassSecret: secret-nonprod
      k8s-prod:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s-prod
          baseDomain: prod.based.cloudvoyant.io
          protectionBypassSecret: secret-prod
`,
			{"difflab-dev", "dev"}: `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      web:
        kind: k8s-service
        attributes:
          url: https://difflab-dev.based.cloudvoyant.io
          visibility: public
          namespace: difflab-io-dev
      db:
        kind: neon-database
        attributes:
          databaseName: difflab_dev
          connectionString: postgres://user:pass@neon.tech/difflab_dev
`,
		})

		t.Run("when running based lookup --json on an env stack, then secrets are redacted by default", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"lookup", "--project", "difflab-io", "--env", "dev", "--json"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			var res LookupResult
			require.NoError(t, json.Unmarshal(out.Bytes(), &res))
			require.Equal(t, "organization/difflab-io/dev", res.Stack)
			require.Len(t, res.Resources, 2)
			require.Equal(t, "db", res.Resources[0].Name)
			require.Equal(t, "<redacted>", res.Resources[0].Attributes["connectionString"])
			require.Equal(t, "https://difflab-dev.based.cloudvoyant.io", res.Resources[1].Attributes["url"])
		})

		t.Run("when requesting a single attribute with --kind and explicit name, then the raw value is printed", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"lookup", "--project", "platform", "--kind", "k8s-cluster", "k8s-prod", "--attr", "protectionBypassSecret"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Equal(t, "secret-prod\n", out.String())
		})

		t.Run("when requesting --attr with multiple matching resources and no name, then ErrAmbiguousResource is returned", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"lookup", "--project", "platform", "--kind", "k8s-cluster", "--attr", "baseDomain"})

			// Act
			err := cmd.Execute()

			// Assert
			require.ErrorIs(t, err, openbase.ErrAmbiguousResource)
			require.Contains(t, err.Error(), "k8s-nonprod")
			require.Contains(t, err.Error(), "k8s-prod")
		})

		t.Run("when passing an unsupported environment name, then ErrInvalidEnvironment is returned", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"lookup", "--project", "difflab-io", "--env", "staging"})

			// Act
			err := cmd.Execute()

			// Assert
			require.ErrorIs(t, err, openbase.ErrInvalidEnvironment)
		})
	})
}
