package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Private helpers ------------------------------------------------------------

func newProjectsCommand(bctx *BasedContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "projects",
		Short: "Inspect OpenBase projects in the shared Pulumi state backend",
	}
	cmd.AddCommand(newProjectsListCommand(bctx))
	return cmd
}

func newProjectsListCommand(bctx *BasedContext) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List all OpenBase projects and active environment stacks",
		RunE: func(cmd *cobra.Command, _ []string) error {
			groups, err := bctx.backend().ListProjects(cmd.Context())
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), groups)
			}
			return renderProjectGroups(cmd.OutOrStdout(), groups)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output project inventory as JSON")
	return cmd
}

func renderProjectGroups(w io.Writer, groups []openbase.ProjectGroup) error {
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
