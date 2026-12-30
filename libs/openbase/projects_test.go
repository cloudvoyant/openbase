package openbase

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Tests ----------------------------------------------------------------------

func TestProjects(t *testing.T) {
	t.Run("given unsorted remote stacks across platform, shared, env, and preview tiers", func(t *testing.T) {
		stacks := []pulumix.RemoteStackSummary{
			{Name: "organization/difflab-io/preview-pr-42"},
			{Name: "organization/difflab-io-shared/shared"},
			{Name: "organization/difflab-io/prod"},
			{Name: "organization/difflab-io/dev"},
			{Name: "organization/premise-io/prod"},
			{Name: "organization/premise-io/dev"},
			{Name: "organization/premise-io-shared/shared"},
			{Name: "organization/platform/platform"},
		}

		t.Run("when grouping stacks by project, then platform sorts first and stacks follow canonical tier order", func(t *testing.T) {
			// Act
			groups := GroupStacksByProject(stacks)

			// Assert
			require.Len(t, groups, 3)
			require.Equal(t, "platform", groups[0].Project)
			require.Equal(t, []string{"platform"}, groups[0].Stacks)
			require.Equal(t, "difflab-io", groups[1].Project)
			require.Equal(t, []string{"shared", "dev", "prod", "preview-pr-42"}, groups[1].Stacks)
			require.Equal(t, "premise-io", groups[2].Project)
			require.Equal(t, []string{"shared", "dev", "prod"}, groups[2].Stacks)
		})
	})
}
