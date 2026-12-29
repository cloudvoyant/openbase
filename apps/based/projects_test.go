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

func TestProjectsListCommand(t *testing.T) {
	t.Run("given a shared Pulumi backend with platform, shared, env, and preview stacks", func(t *testing.T) {
		stacksJSON := `[
			{"name":"organization/difflab-io/preview-pr-42"},
			{"name":"organization/difflab-io-shared/shared"},
			{"name":"organization/difflab-io/prod"},
			{"name":"organization/difflab-io/dev"},
			{"name":"organization/premise-io/prod"},
			{"name":"organization/premise-io/dev"},
			{"name":"organization/premise-io-shared/shared"},
			{"name":"organization/platform/platform"}
		]`
		runner := &fakeRunner{
			handler: func(_ context.Context, spec osx.ExecSpec) (string, error) {
				require.Equal(t, "pulumi", spec.Name)
				require.Equal(t, []string{"stack", "ls", "--all", "--json"}, spec.Args)
				return stacksJSON, nil
			},
		}

		t.Run("when running based projects ls, then projects are grouped with platform first and stacks sorted by tier", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(testBasedContext(runner, ""))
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
			require.Contains(t, string(lines[0]), "STACKS")
			require.Contains(t, string(lines[1]), "platform")
			require.Contains(t, string(lines[2]), "difflab-io")
			require.Contains(t, string(lines[2]), "shared, dev, prod, preview-pr-42")
			require.Contains(t, string(lines[3]), "premise-io")
			require.Contains(t, string(lines[3]), "shared, dev, prod")
		})

		t.Run("when running based projects ls --json, then structured JSON inventory is returned", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(testBasedContext(runner, ""))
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
			require.Equal(t, []string{"platform"}, groups[0].Stacks)
			require.Equal(t, "difflab-io", groups[1].Project)
			require.Equal(t, []string{"shared", "dev", "prod", "preview-pr-42"}, groups[1].Stacks)
		})
	})
}
