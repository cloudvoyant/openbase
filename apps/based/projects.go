package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

// Public API -----------------------------------------------------------------

// ProjectGroup summarizes an OpenBase project and its active stacks in the shared backend.
type ProjectGroup struct {
	Project string   `json:"project"`
	Org     string   `json:"org"`
	Stacks  []string `json:"stacks"`
}

// Private helpers ------------------------------------------------------------

func newProjectsCommand(opts *CLIOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "Inspect OpenBase projects in the shared Pulumi state backend",
	}
	cmd.AddCommand(newProjectsListCommand(opts))
	return cmd
}

func newProjectsListCommand(opts *CLIOptions) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List all OpenBase projects and active environment stacks",
		RunE: func(cmd *cobra.Command, _ []string) error {
			stacks, err := opts.listStacks(cmd.Context())
			if err != nil {
				return err
			}
			groups := groupStacksByProject(stacks)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), groups)
			}
			return renderProjectGroups(cmd.OutOrStdout(), groups)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output project inventory as JSON")
	return cmd
}

func groupStacksByProject(stacks []StackSummary) []ProjectGroup {
	byProject := map[string]*ProjectGroup{}
	seenStacks := map[string]map[string]bool{}
	for _, item := range stacks {
		parsed := parseStackName(item.Name)
		if parsed.Project == "" && parsed.Stack == "" {
			continue
		}
		project := canonicalOpenBaseProject(parsed.Project)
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

func renderProjectGroups(w io.Writer, groups []ProjectGroup) error {
	if len(groups) == 0 {
		_, err := fmt.Fprintln(w, "No OpenBase projects found in backend.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "PROJECT\tSTACKS"); err != nil {
		return err
	}
	for _, g := range groups {
		if _, err := fmt.Fprintf(tw, "%s\t%s\n", g.Project, strings.Join(g.Stacks, ", ")); err != nil {
			return err
		}
	}
	return tw.Flush()
}
