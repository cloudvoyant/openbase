package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Tests ----------------------------------------------------------------------

func TestProjectsListCommand(t *testing.T) {
	t.Run("given a real local Pulumi backend with platform, shared, dev, and preview stacks", func(t *testing.T) {
		bctx := setupRealBackendContext(t, map[[2]string]string{
			{"platform", "platform"}:        "name: platform\nruntime: yaml\n",
			{"difflab-shared", "shared"}:    "name: difflab-io-shared\nruntime: yaml\n",
			{"difflab-dev", "dev"}:          "name: difflab-io\nruntime: yaml\n",
			{"difflab-pr", "preview-pr-42"}: "name: difflab-io\nruntime: yaml\n",
			{"premise-dev", "dev"}:          "name: premise-io\nruntime: yaml\n",
		})

		t.Run("when running based projects ls, then projects are grouped with platform first and stacks sorted by tier", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"projects", "ls"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte("\n"))
			require.Len(t, lines, 4)
			require.Contains(t, string(lines[0]), "PROJECT")
			require.Contains(t, string(lines[1]), "platform")
			require.Contains(t, string(lines[2]), "difflab-io")
			require.Contains(t, string(lines[2]), "shared, dev, preview-pr-42")
			require.Contains(t, string(lines[3]), "premise-io")
		})

		t.Run("when running based projects ls --json, then structured JSON inventory is returned", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"projects", "ls", "--json"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			var groups []openbase.ProjectGroup
			require.NoError(t, json.Unmarshal(out.Bytes(), &groups))
			require.Len(t, groups, 3)
			require.Equal(t, "platform", groups[0].Project)
			require.Equal(t, []string{"shared", "dev", "preview-pr-42"}, groups[1].Stacks)
		})
	})
}
