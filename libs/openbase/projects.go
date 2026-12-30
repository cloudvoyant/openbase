package openbase

import (
	"context"
	"slices"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// ProjectGroup summarizes one OpenBase project and its active stacks in a backend.
type ProjectGroup struct {
	// Project is the canonical OpenBase project slug.
	Project string `json:"project"`
	// Org is the Pulumi organization slug owning the project's stacks.
	Org string `json:"org"`
	// Stacks lists active stack tiers in canonical order (platform, shared, dev, stage, prod, preview-*).
	Stacks []string `json:"stacks"`
}

// GroupStacksByProject groups remote Pulumi stack summaries by canonical OpenBase project in tier order.
func GroupStacksByProject(stacks []pulumix.RemoteStackSummary) []ProjectGroup {
	byProject := map[string]*ProjectGroup{}
	seenStacks := map[string]map[string]bool{}
	for _, item := range stacks {
		parsed := pulumix.ParseStackName(item.Name)
		if parsed.Project == "" && parsed.Stack == "" {
			continue
		}
		project := CanonicalProject(parsed.Project)
		if project == "" {
			project = parsed.Stack
		}
		group, ok := byProject[project]
		if !ok {
			group = &ProjectGroup{Project: project, Org: parsed.Org}
			byProject[project] = group
			seenStacks[project] = map[string]bool{}
		}
		if parsed.Stack != "" && !seenStacks[project][parsed.Stack] {
			seenStacks[project][parsed.Stack] = true
			group.Stacks = append(group.Stacks, parsed.Stack)
		}
	}
	groups := make([]ProjectGroup, 0, len(byProject))
	for _, g := range byProject {
		slices.SortFunc(g.Stacks, compareStackTier)
		groups = append(groups, *g)
	}
	slices.SortFunc(groups, compareProjectGroup)
	return groups
}

// ListProjects lists all OpenBase projects and active environment stacks in this backend.
func (b *Backend) ListProjects(ctx context.Context) ([]ProjectGroup, error) {
	stacks, err := b.ListStacks(ctx)
	if err != nil {
		return nil, err
	}
	return GroupStacksByProject(stacks), nil
}

// ListProjects lists all OpenBase projects from the Client's active backend.
func (c *Client) ListProjects(ctx context.Context) ([]ProjectGroup, error) {
	return c.DefaultBackend().ListProjects(ctx)
}

// Private helpers ------------------------------------------------------------

func compareProjectGroup(a, b ProjectGroup) int {
	if a.Project == "platform" && b.Project != "platform" {
		return -1
	}
	if b.Project == "platform" && a.Project != "platform" {
		return 1
	}
	return strings.Compare(a.Project, b.Project)
}

func compareStackTier(a, b string) int {
	ra, rb := stackTierRank(a), stackTierRank(b)
	if ra != rb {
		return ra - rb
	}
	return strings.Compare(a, b)
}

func stackTierRank(stack string) int {
	switch {
	case stack == "platform":
		return 0
	case stack == "shared":
		return 1
	case stack == "dev":
		return 2
	case stack == "stage":
		return 3
	case stack == "prod":
		return 4
	case strings.HasPrefix(stack, "preview-"):
		return 5
	default:
		return 6
	}
}
