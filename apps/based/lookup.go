package main

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

// LookupResult is the JSON response structure for `based lookup --json`.
type LookupResult struct {
	Stack     string                 `json:"stack"`
	Project   string                 `json:"project"`
	Env       string                 `json:"env"`
	Resources []openbase.LookupMatch `json:"resources"`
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

func newLookupCommand(bctx *BasedContext) *cobra.Command {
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
			return runLookup(cmd, bctx, f, name)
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

func runLookup(cmd *cobra.Command, bctx *BasedContext, f lookupFlags, name string) error {
	outputs, err := resolveLookupOutputs(cmd, bctx.backend(), f)
	if err != nil {
		return err
	}
	matches := openbase.FilterManifestResources(outputs.Manifest, f.kind, name)
	if f.attr != "" {
		return writeLookupAttr(cmd.OutOrStdout(), outputs.StackRef, matches, f.attr, f.asJSON)
	}
	if name != "" && len(matches) == 0 {
		return fmt.Errorf("%w: %q in stack %q", openbase.ErrResourceNotFound, name, outputs.StackRef)
	}
	redacted := redactLookupMatches(matches, f.showSecrets)
	if f.asJSON {
		return writeJSON(cmd.OutOrStdout(), LookupResult{
			Stack:     outputs.StackRef,
			Project:   outputs.Project,
			Env:       outputs.Env,
			Resources: redacted,
		})
	}
	if name != "" && len(redacted) == 1 {
		return renderSingleResourceTable(cmd.OutOrStdout(), redacted[0])
	}
	return renderResourceListTable(cmd.OutOrStdout(), redacted)
}

func resolveLookupOutputs(cmd *cobra.Command, b *openbase.Backend, f lookupFlags) (*openbase.StackOutputs, error) {
	ctx := cmd.Context()
	if s := strings.TrimSpace(f.stack); s != "" {
		return b.Stack(s).Outputs(ctx)
	}
	projName := strings.TrimSpace(f.project)
	envName := strings.TrimSpace(f.env)
	if projName == "platform" || envName == "platform" {
		return b.Platform().Outputs(ctx)
	}
	proj, err := resolveProjectHandle(b, projName)
	if err != nil {
		return nil, err
	}
	if envName == "shared" {
		return proj.Shared().Outputs(ctx)
	}
	envHandle, err := proj.ResolveEnv(ctx, envName)
	if err != nil {
		return nil, err
	}
	return envHandle.Outputs(ctx)
}

func resolveProjectHandle(b *openbase.Backend, flagProject string) (*openbase.Project, error) {
	if p := strings.TrimSpace(flagProject); p != "" {
		return b.Project(p), nil
	}
	return b.CurrentProject()
}

func writeLookupAttr(w io.Writer, stackRef string, matches []openbase.LookupMatch, attr string, asJSON bool) error {
	if len(matches) == 0 {
		return fmt.Errorf("%w: no matching resource in stack %q", openbase.ErrResourceNotFound, stackRef)
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, m := range matches {
			names[i] = m.Name
		}
		return fmt.Errorf("%w: multiple resources match (%s); pass an explicit resource name", openbase.ErrAmbiguousResource, strings.Join(names, ", "))
	}
	val, ok := matches[0].Attributes[attr]
	if !ok {
		return fmt.Errorf("%w: attribute %q not found on %q (%s)", openbase.ErrAttributeNotFound, attr, matches[0].Name, matches[0].Kind)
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

func redactLookupMatches(matches []openbase.LookupMatch, showSecrets bool) []openbase.LookupMatch {
	out := make([]openbase.LookupMatch, len(matches))
	for i, m := range matches {
		out[i] = openbase.LookupMatch{
			Name:       m.Name,
			Kind:       m.Kind,
			Attributes: openbase.RedactAttributes(m.Attributes, showSecrets),
		}
	}
	return out
}

func renderSingleResourceTable(w io.Writer, match openbase.LookupMatch) error {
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

func renderResourceListTable(w io.Writer, matches []openbase.LookupMatch) error {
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
