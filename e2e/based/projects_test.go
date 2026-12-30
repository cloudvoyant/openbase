package based_e2e_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

func TestBasedProjects(t *testing.T) {
	t.Run("given a shared Pulumi state backend with platform, shared, dev, and preview stacks", func(t *testing.T) {
		// Arrange.
		h := newBasedHarness(t, "projects")
		h.deployYAMLStack(t, "platform", "platform", "name: platform\nruntime: yaml\n")
		h.deployYAMLStack(t, "difflab-shared", "shared", "name: difflab-io-shared\nruntime: yaml\n")
		h.deployYAMLStack(t, "difflab-dev", "dev", "name: difflab-io\nruntime: yaml\n")
		h.deployYAMLStack(t, "difflab-pr", "preview-pr-42", "name: difflab-io\nruntime: yaml\n")

		t.Run("when running based --verbose projects ls and --json", func(t *testing.T) {
			// Act.
			stdout, stderr, code := h.runBased(t, "--verbose", "projects", "ls")
			jsonOut, _, jsonCode := h.runBased(t, "projects", "ls", "--json")
			h.writeArtifact(t, "projects.json", jsonOut)

			// Assert.
			t.Run("then projects are grouped in canonical tier order and structured osx slog events are emitted", func(t *testing.T) {
				require.Equal(t, 0, code)
				require.Contains(t, stdout, "platform")
				require.Contains(t, stdout, "difflab-io")
				require.Contains(t, stdout, "shared, dev, preview-pr-42")
				require.Contains(t, stderr, "msg=osx.exec.start")
				require.Contains(t, stderr, "msg=osx.exec.done")

				require.Equal(t, 0, jsonCode)
				var groups []openbase.ProjectGroup
				require.NoError(t, json.Unmarshal([]byte(jsonOut), &groups))
				require.Len(t, groups, 2)
				require.Equal(t, "platform", groups[0].Project)
				require.Equal(t, []string{"shared", "dev", "preview-pr-42"}, groups[1].Stacks)
				h.assertLogArtifacts(t)
			})
		})
	})
}
