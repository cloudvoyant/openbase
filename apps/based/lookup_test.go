package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Tests ----------------------------------------------------------------------

func TestLookupCommand(t *testing.T) {
	t.Run("given a platform stack with two k8s clusters and an env stack with services and databases", func(t *testing.T) {
		outputsByStack := map[string]string{
			"organization/platform/platform": `{
				"openbaseManifest": {
					"org": "organization",
					"project": "",
					"resources": {
						"k8s-nonprod": {
							"kind": "k8s-cluster",
							"attributes": {
								"clusterId": "org-k8s-nonprod",
								"baseDomain": "nonprod.based.cloudvoyant.io",
								"protectionBypassSecret": "secret-nonprod"
							}
						},
						"k8s-prod": {
							"kind": "k8s-cluster",
							"attributes": {
								"clusterId": "org-k8s-prod",
								"baseDomain": "prod.based.cloudvoyant.io",
								"protectionBypassSecret": "secret-prod"
							}
						}
					}
				}
			}`,
			"organization/difflab-io/dev": `{
				"openbaseManifest": {
					"org": "organization",
					"project": "difflab-io",
					"resources": {
						"web": {
							"kind": "k8s-service",
							"attributes": {
								"url": "https://difflab-dev.based.cloudvoyant.io",
								"visibility": "public",
								"namespace": "difflab-io-dev"
							}
						},
						"db": {
							"kind": "neon-database",
							"attributes": {
								"databaseName": "difflab_dev",
								"connectionString": "postgres://user:pass@neon.tech/difflab_dev"
							}
						}
					}
				}
			}`,
		}

		runner := &fakeRunner{
			handler: func(_ context.Context, spec osx.ExecSpec) (string, error) {
				if spec.Name == "pulumi" && len(spec.Args) >= 4 && spec.Args[1] == "output" {
					return outputsByStack[spec.Args[3]], nil
				}
				return `[{"name":"organization/platform/platform"},{"name":"organization/difflab-io/dev"}]`, nil
			},
		}

		t.Run("when running based lookup --json on an env stack, then secrets are redacted by default", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(testBasedContext(runner, "organization"))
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
			cmd := NewRootCommand(testBasedContext(runner, "organization"))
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
			cmd := NewRootCommand(testBasedContext(runner, "organization"))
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
	})
}
