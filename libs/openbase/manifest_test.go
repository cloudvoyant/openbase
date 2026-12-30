package openbase

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestManifest(t *testing.T) {
	t.Run("given a raw openbaseManifest object with secret and public attributes", func(t *testing.T) {
		raw := map[string]any{
			"org":     "cloudvoyant",
			"project": "difflab-io",
			"resources": map[string]any{
				"web": map[string]any{
					"kind": "k8s-service",
					"attributes": map[string]any{
						"url":        "https://difflab-dev.based.cloudvoyant.io",
						"visibility": "public",
					},
				},
				"db": map[string]any{
					"kind": "neon-database",
					"attributes": map[string]any{
						"databaseName":     "difflab_dev",
						"connectionString": "postgres://user:pass@neon.tech/difflab_dev",
					},
				},
			},
		}

		t.Run("when parsing and filtering by kind, then sorted matches are returned", func(t *testing.T) {
			// Act
			manifest := ParseManifest(raw)
			all := FilterManifestResources(manifest, "", "")
			onlySvc := FilterManifestResources(manifest, "k8s-service", "")

			// Assert
			require.Equal(t, "cloudvoyant", manifest.Org)
			require.Len(t, all, 2)
			require.Equal(t, "db", all[0].Name)
			require.Equal(t, "web", all[1].Name)
			require.Len(t, onlySvc, 1)
			require.Equal(t, "web", onlySvc[0].Name)
		})

		t.Run("when redacting attributes with showSecrets false vs true, then secrets are masked or revealed", func(t *testing.T) {
			// Arrange
			attrs := map[string]string{
				"url":                    "https://api.based.cloudvoyant.io",
				"protectionBypassSecret": "super-secret-value",
				"kubeconfig":             "apiVersion: v1",
				"connectionString":       "postgres://u:p@h/db",
			}

			// Act
			masked := RedactAttributes(attrs, false)
			revealed := RedactAttributes(attrs, true)

			// Assert
			require.Equal(t, "https://api.based.cloudvoyant.io", masked["url"])
			require.Equal(t, "<redacted>", masked["protectionBypassSecret"])
			require.Equal(t, "<redacted>", masked["kubeconfig"])
			require.Equal(t, "<redacted>", masked["connectionString"])
			require.Equal(t, "super-secret-value", revealed["protectionBypassSecret"])
			require.Equal(t, "apiVersion: v1", revealed["kubeconfig"])
		})
	})
}
