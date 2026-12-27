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

// LookupMatch represents one matched resource from openbaseManifest.
type LookupMatch struct {
	Name       string            `json:"name"`
	Kind       string            `json:"kind"`
	Attributes map[string]string `json:"attributes"`
}

// LookupResult is the JSON response structure for `based lookup --json`.
type LookupResult struct {
	Stack     string        `json:"stack"`
	Project   string        `json:"project"`
	Env       string        `json:"env"`
	Resources []LookupMatch `json:"resources"`
}

// Private helpers ------------------------------------------------------------

type lookupFlags struct {
	project     string
	env         string
	stack       string
	kind        string
	attr        string
	asJSON      bool
	showSecrets bool
}

func newLookupCommand(opts *CLIOptions) *cobra.Command {
	var f lookupFlags
	cmd := &cobra.Command{
		Use:   "lookup [name]",
		Short: "Query openbaseManifest resources across platform, shared, and environment stacks",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return runLookup(cmd, opts, f, name)
		},
	}
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "OpenBase project name (inferred from repo if omitted)")
	cmd.Flags().StringVarP(&f.env, "env", "e", "", "Target stack environment (platform, shared, dev, stage, prod, preview-*)")
	cmd.Flags().StringVar(&f.stack, "stack", "", "Explicit Pulumi stack coordinate (<org>/<project>/<stack>)")
	cmd.Flags().StringVarP(&f.kind, "kind", "k", "", "Filter resources by OpenBase kind (e.g. k8s-service, k8s-cluster, neon-database)")
	cmd.Flags().StringVarP(&f.attr, "attr", "a", "", "Read a single attribute value from the matched resource")
	cmd.Flags().BoolVar(&f.asJSON, "json", false, "Output matched resources as JSON")
	cmd.Flags().BoolVar(&f.showSecrets, "show-secrets", false, "Reveal redacted secret attributes in table and JSON output")
	return cmd
}

func runLookup(cmd *cobra.Command, opts *CLIOptions, f lookupFlags, name string) error {
	stackRef, project, env, err := opts.resolveStackCoordinate(cmd.Context(), f.project, f.env, f.stack)
	if err != nil {
		return err
	}
	outputs, err := opts.readStackOutputs(cmd.Context(), stackRef)
	if err != nil {
		return err
	}
	matches := filterManifestResources(outputs.Manifest, f.kind, name)
	if f.attr != "" {
		return writeLookupAttr(cmd.OutOrStdout(), stackRef, matches, f.attr, f.asJSON)
	}
	if name != "" && len(matches) == 0 {
		return fmt.Errorf("%w: %q in stack %q", ErrResourceNotFound, name, stackRef)
	}
	redacted := redactLookupMatches(matches, f.showSecrets)
	if f.asJSON {
		return writeJSON(cmd.OutOrStdout(), LookupResult{
			Stack:     stackRef,
			Project:   project,
			Env:       env,
			Resources: redacted,
		})
	}
	if name != "" && len(redacted) == 1 {
		return renderSingleResourceTable(cmd.OutOrStdout(), redacted[0])
	}
	return renderResourceListTable(cmd.OutOrStdout(), redacted)
}

func filterManifestResources(m Manifest, kind, name string) []LookupMatch {
	var out []LookupMatch
	for resName, res := range m.Resources {
		if name != "" && resName != name {
			continue
		}
		if kind != "" && res.Kind != kind {
			continue
		}
		out = append(out, LookupMatch{
			Name:       resName,
			Kind:       res.Kind,
			Attributes: res.Attributes,
		})
	}
	slices.SortFunc(out, func(a, b LookupMatch) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func writeLookupAttr(w io.Writer, stackRef string, matches []LookupMatch, attr string, asJSON bool) error {
	if len(matches) == 0 {
		return fmt.Errorf("%w: no matching resource in stack %q", ErrResourceNotFound, stackRef)
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.Name
		}
		return fmt.Errorf("%w: multiple resources match (%s); pass an explicit resource name", ErrAmbiguousResource, strings.Join(names, ", "))
	}
	val, ok := matches[0].Attributes[attr]
	if !ok {
		return fmt.Errorf("%w: attribute %q not found on %q (%s)", ErrAttributeNotFound, attr, matches[0].Name, matches[0].Kind)
	}
	if asJSON {
		return writeJSON(w, map[string]string{
			"stack": stackRef,
			"name":  matches[0].Name,
			"kind":  matches[0].Kind,
			"attr":  attr,
			"value": val,
		})
	}
	_, err := fmt.Fprintln(w, val)
	return err
}

func redactLookupMatches(matches []LookupMatch, showSecrets bool) []LookupMatch {
	out := make([]LookupMatch, len(matches))
	for i, m := range matches {
		out[i] = LookupMatch{
			Name:       m.Name,
			Kind:       m.Kind,
			Attributes: redactAttributes(m.Attributes, showSecrets),
		}
	}
	return out
}

func renderSingleResourceTable(w io.Writer, match LookupMatch) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintf(tw, "RESOURCE\t%s (%s)\n", match.Name, match.Kind); err != nil {
		return err
	}
	keys := make([]string, 0, len(match.Attributes))
	for k := range match.Attributes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, err := fmt.Fprintf(tw, "%s\t%s\n", k, match.Attributes[k]); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func renderResourceListTable(w io.Writer, matches []LookupMatch) error {
	if len(matches) == 0 {
		_, err := fmt.Fprintln(w, "No manifest resources matched.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "NAME\tKIND\tSUMMARY"); err != nil {
		return err
	}
	for _, m := range matches {
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\n", m.Name, m.Kind, summarizeAttributes(m.Attributes)); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func summarizeAttributes(attrs map[string]string) string {
	preferred := []string{"url", "visibility", "namespace", "baseDomain", "clusterId", "bucketName", "databaseName"}
	var parts []string
	for _, k := range preferred {
		if v := attrs[k]; v != "" {
			parts = append(parts, fmt.Sprintf("%s=%s", k, v))
		}
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}
