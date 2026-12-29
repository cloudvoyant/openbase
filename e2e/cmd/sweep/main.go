package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// Public API -----------------------------------------------------------------

// ErrProtectedGCPProject reports an attempt to sweep a production or protected GCP project.
var ErrProtectedGCPProject = errors.New("e2e-sweep: refusing to sweep protected GCP project")

// SweepOptions configures an orphan-reaping run across a sandbox GCP project and local E2E manifests.
type SweepOptions struct {
	// GCPProject is the dedicated sandbox GCP project ID to sweep.
	GCPProject string
	// DryRun reports expired resources without deleting them.
	DryRun bool
	// JSONOutput emits the sweep report as formatted JSON.
	JSONOutput bool
	// OutputsDir is the local E2E outputs directory scanned for expired run manifests.
	OutputsDir string
	// Now is the reference timestamp used for TTL expiration checks.
	Now time.Time
}

// SweepItem describes one expired E2E resource discovered or deleted by e2e-sweep.
type SweepItem struct {
	// Kind is the cloud or local resource kind (for example "gke-cluster" or "gcs-bucket").
	Kind string `json:"kind"`
	// Name is the resource name or manifest path.
	Name string `json:"name"`
	// Scope records the zone, region, or VPC scope of the resource.
	Scope string `json:"scope,omitempty"`
	// RunID records the openbase-e2e-run identifier associated with the resource.
	RunID string `json:"runId,omitempty"`
	// ExpiresAt records the Unix epoch TTL expiration timestamp.
	ExpiresAt int64 `json:"expiresAt,omitempty"`
	// Action records the sweep outcome ("dry-run", "deleted", "marked-cleaned", or "error").
	Action string `json:"action"`
	// Error records any deletion error encountered for this item.
	Error string `json:"error,omitempty"`
}

// SweepReport summarizes the outcome of an e2e-sweep run.
type SweepReport struct {
	// GCPProject is the swept sandbox GCP project ID.
	GCPProject string `json:"gcpProject"`
	// DryRun indicates whether deletion was suppressed.
	DryRun bool `json:"dryRun"`
	// NowUnix is the reference Unix epoch used to evaluate TTL labels.
	NowUnix int64 `json:"nowUnix"`
	// Items lists every matched expired resource or manifest.
	Items []SweepItem `json:"items"`
}

// Private helpers ------------------------------------------------------------

func main() {
	if err := newSweepCommand().Execute(); err != nil {
		os.Exit(1)
	}
}

const defaultSweepGCPProject = "cloudvoyant-openbase"

type sweepCmdRunner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type execSweepRunner struct{}

func (execSweepRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s %s: %w (%s)", name, strings.Join(args, " "), err, msg)
	}
	return stdout.String(), nil
}

func newSweepCommand() *cobra.Command {
	opts := SweepOptions{
		GCPProject: defaultSweepProjectFromEnv(),
		OutputsDir: "e2e/outputs/components",
	}
	var nowUnix int64
	cmd := &cobra.Command{
		Use:   "e2e-sweep",
		Short: "Delete expired openbase-e2e=true sandbox resources and leftover E2E manifests",
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts.Now = time.Now().UTC()
			if nowUnix > 0 {
				opts.Now = time.Unix(nowUnix, 0).UTC()
			}
			return executeSweep(cmd.Context(), execSweepRunner{}, opts, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&opts.GCPProject, "gcp-project", opts.GCPProject, "Sandbox GCP project ID to sweep (default: cloudvoyant-openbase)")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "List expired E2E resources without deleting them")
	cmd.Flags().BoolVar(&opts.JSONOutput, "json", false, "Emit structured JSON report")
	cmd.Flags().StringVar(&opts.OutputsDir, "outputs-dir", opts.OutputsDir, "Local E2E outputs directory to scan for expired run manifests")
	cmd.Flags().Int64Var(&nowUnix, "now", 0, "Optional Unix epoch override for expiration checks")
	return cmd
}

func defaultSweepProjectFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("OPENBASE_TEST_GCP_PROJECT")); v != "" {
		return v
	}
	return defaultSweepGCPProject
}

func validateSweepProject(project string) error {
	p := strings.ToLower(strings.TrimSpace(project))
	if p == "" {
		return fmt.Errorf("%w: empty project ID", ErrProtectedGCPProject)
	}
	if p == "devops-466002" || strings.Contains(p, "neokit") || strings.Contains(p, "prod") {
		return fmt.Errorf("%w: %q (only dedicated OpenBase sandboxes such as %s are permitted)", ErrProtectedGCPProject, project, defaultSweepGCPProject)
	}
	return nil
}

func executeSweep(ctx context.Context, runner sweepCmdRunner, opts SweepOptions, out io.Writer) error {
	if err := validateSweepProject(opts.GCPProject); err != nil {
		return err
	}
	nowUnix := opts.Now.UTC().Unix()
	report := SweepReport{
		GCPProject: opts.GCPProject,
		DryRun:     opts.DryRun,
		NowUnix:    nowUnix,
		Items:      []SweepItem{},
	}

	expiredRuns := map[string]bool{}
	expiredNetworks := map[string]bool{}
	var errs []error

	steps := []func() error{
		func() error {
			return sweepGKEClusters(ctx, runner, opts, nowUnix, expiredRuns, expiredNetworks, &report)
		},
		func() error { return sweepForwardingRules(ctx, runner, opts, nowUnix, expiredRuns, &report) },
		func() error { return sweepAddresses(ctx, runner, opts, nowUnix, expiredRuns, &report) },
		func() error { return sweepDisks(ctx, runner, opts, nowUnix, expiredRuns, &report) },
		func() error { return sweepFirewalls(ctx, runner, opts, expiredRuns, expiredNetworks, &report) },
		func() error {
			return sweepSubnetworksAndNetworks(ctx, runner, opts, expiredRuns, expiredNetworks, &report)
		},
		func() error { return sweepDNSZones(ctx, runner, opts, nowUnix, &report) },
		func() error { return sweepGCSBuckets(ctx, runner, opts, nowUnix, &report) },
		func() error { return sweepLocalManifests(opts, nowUnix, &report) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			errs = append(errs, err)
		}
	}

	if err := writeSweepReport(out, opts.JSONOutput, report); err != nil {
		return err
	}
	return errors.Join(errs...)
}

func writeSweepReport(out io.Writer, asJSON bool, report SweepReport) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	mode := "apply"
	if report.DryRun {
		mode = "dry-run"
	}
	if _, err := fmt.Fprintf(out, "e2e-sweep (%s) project=%s now=%d matched=%d\n", mode, report.GCPProject, report.NowUnix, len(report.Items)); err != nil {
		return err
	}
	for _, item := range report.Items {
		line := fmt.Sprintf("  - [%s] %s %s", item.Action, item.Kind, item.Name)
		if item.Scope != "" {
			line += " (" + item.Scope + ")"
		}
		if item.Error != "" {
			line += " error=" + item.Error
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return nil
}

func isExpiredE2ELabels(labels map[string]string, nowUnix int64) (bool, string, int64) {
	if strings.ToLower(strings.TrimSpace(labels["openbase-e2e"])) != "true" {
		return false, "", 0
	}
	expStr := strings.TrimSpace(labels["openbase-expires-at"])
	if expStr == "" {
		return false, "", 0
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || exp > nowUnix {
		return false, "", exp
	}
	return true, strings.TrimSpace(labels["openbase-e2e-run"]), exp
}

func matchesAnyRun(text string, runs map[string]bool) string {
	for runID := range runs {
		if runID != "" && strings.Contains(text, runID) {
			return runID
		}
	}
	return ""
}

func lastPathSegment(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if idx := strings.LastIndex(trimmed, "/"); idx >= 0 {
		return trimmed[idx+1:]
	}
	return trimmed
}

func applyOrDryRunDelete(
	ctx context.Context,
	runner sweepCmdRunner,
	dryRun bool,
	item SweepItem,
	report *SweepReport,
	deleteCmds ...[]string,
) error {
	if dryRun {
		item.Action = "would-delete"
		report.Items = append(report.Items, item)
		return nil
	}
	for _, cmdArgs := range deleteCmds {
		if _, err := runner.Run(ctx, cmdArgs[0], cmdArgs[1:]...); err != nil {
			item.Action = "failed"
			item.Error = err.Error()
			report.Items = append(report.Items, item)
			return err
		}
	}
	item.Action = "deleted"
	report.Items = append(report.Items, item)
	return nil
}

func listGcloudJSON[T any](ctx context.Context, runner sweepCmdRunner, args ...string) ([]T, error) {
	raw, err := runner.Run(ctx, "gcloud", args...)
	if err != nil {
		if isDisabledAPIError(err) {
			return nil, nil
		}
		return nil, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return nil, nil
	}
	var out []T
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, fmt.Errorf("parse gcloud %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

func isDisabledAPIError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not been used in project") || strings.Contains(msg, "service_disabled") || strings.Contains(msg, "api has not been used")
}

func sweepGKEClusters(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	nowUnix int64,
	expiredRuns, expiredNetworks map[string]bool,
	report *SweepReport,
) error {
	type gkeClusterItem struct {
		Name           string            `json:"name"`
		Location       string            `json:"location"`
		Network        string            `json:"network"`
		ResourceLabels map[string]string `json:"resourceLabels"`
	}
	items, err := listGcloudJSON[gkeClusterItem](ctx, runner, "container", "clusters", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range items {
		expired, runID, exp := isExpiredE2ELabels(c.ResourceLabels, nowUnix)
		if !expired {
			continue
		}
		if runID != "" {
			expiredRuns[runID] = true
		}
		if netName := lastPathSegment(c.Network); netName != "" && netName != "default" {
			expiredNetworks[netName] = true
		}
		item := SweepItem{Kind: "gke-cluster", Name: c.Name, Scope: c.Location, RunID: runID, ExpiresAt: exp}
		del := []string{"gcloud", "container", "clusters", "delete", c.Name, "--location=" + c.Location, "--project=" + opts.GCPProject, "--quiet"}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepForwardingRules(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	nowUnix int64,
	expiredRuns map[string]bool,
	report *SweepReport,
) error {
	type fwdItem struct {
		Name        string            `json:"name"`
		Region      string            `json:"region"`
		Description string            `json:"description"`
		Labels      map[string]string `json:"labels"`
	}
	items, err := listGcloudJSON[fwdItem](ctx, runner, "compute", "forwarding-rules", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range items {
		expired, runID, exp := isExpiredE2ELabels(r.Labels, nowUnix)
		if !expired {
			runID = matchesAnyRun(r.Name+" "+r.Description, expiredRuns)
			expired = runID != ""
		}
		if !expired {
			continue
		}
		region := lastPathSegment(r.Region)
		del := []string{"gcloud", "compute", "forwarding-rules", "delete", r.Name, "--project=" + opts.GCPProject, "--quiet"}
		if region != "" {
			del = append(del, "--region="+region)
		} else {
			del = append(del, "--global")
		}
		item := SweepItem{Kind: "forwarding-rule", Name: r.Name, Scope: region, RunID: runID, ExpiresAt: exp}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepAddresses(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	nowUnix int64,
	expiredRuns map[string]bool,
	report *SweepReport,
) error {
	type addrItem struct {
		Name        string            `json:"name"`
		Region      string            `json:"region"`
		Description string            `json:"description"`
		Labels      map[string]string `json:"labels"`
	}
	items, err := listGcloudJSON[addrItem](ctx, runner, "compute", "addresses", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range items {
		expired, runID, exp := isExpiredE2ELabels(a.Labels, nowUnix)
		if !expired {
			runID = matchesAnyRun(a.Name+" "+a.Description, expiredRuns)
			expired = runID != ""
		}
		if !expired {
			continue
		}
		region := lastPathSegment(a.Region)
		del := []string{"gcloud", "compute", "addresses", "delete", a.Name, "--project=" + opts.GCPProject, "--quiet"}
		if region != "" {
			del = append(del, "--region="+region)
		} else {
			del = append(del, "--global")
		}
		item := SweepItem{Kind: "static-address", Name: a.Name, Scope: region, RunID: runID, ExpiresAt: exp}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepDisks(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	nowUnix int64,
	expiredRuns map[string]bool,
	report *SweepReport,
) error {
	type diskItem struct {
		Name   string            `json:"name"`
		Zone   string            `json:"zone"`
		Users  []string          `json:"users"`
		Labels map[string]string `json:"labels"`
	}
	items, err := listGcloudJSON[diskItem](ctx, runner, "compute", "disks", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range items {
		if len(d.Users) > 0 {
			continue
		}
		expired, runID, exp := isExpiredE2ELabels(d.Labels, nowUnix)
		if !expired {
			runID = matchesAnyRun(d.Name, expiredRuns)
			expired = runID != ""
		}
		if !expired {
			continue
		}
		zone := lastPathSegment(d.Zone)
		del := []string{"gcloud", "compute", "disks", "delete", d.Name, "--zone=" + zone, "--project=" + opts.GCPProject, "--quiet"}
		item := SweepItem{Kind: "persistent-disk", Name: d.Name, Scope: zone, RunID: runID, ExpiresAt: exp}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepFirewalls(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	expiredRuns, expiredNetworks map[string]bool,
	report *SweepReport,
) error {
	if len(expiredRuns) == 0 && len(expiredNetworks) == 0 {
		return nil
	}
	type fwItem struct {
		Name    string `json:"name"`
		Network string `json:"network"`
	}
	items, err := listGcloudJSON[fwItem](ctx, runner, "compute", "firewall-rules", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, fw := range items {
		netName := lastPathSegment(fw.Network)
		runID := matchesAnyRun(fw.Name, expiredRuns)
		if !expiredNetworks[netName] && runID == "" {
			continue
		}
		del := []string{"gcloud", "compute", "firewall-rules", "delete", fw.Name, "--project=" + opts.GCPProject, "--quiet"}
		item := SweepItem{Kind: "firewall-rule", Name: fw.Name, Scope: netName, RunID: runID}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepSubnetworksAndNetworks(
	ctx context.Context,
	runner sweepCmdRunner,
	opts SweepOptions,
	expiredRuns, expiredNetworks map[string]bool,
	report *SweepReport,
) error {
	if len(expiredRuns) == 0 && len(expiredNetworks) == 0 {
		return nil
	}
	type subItem struct {
		Name    string `json:"name"`
		Region  string `json:"region"`
		Network string `json:"network"`
	}
	subs, err := listGcloudJSON[subItem](ctx, runner, "compute", "networks", "subnets", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range subs {
		netName := lastPathSegment(s.Network)
		if !expiredNetworks[netName] && matchesAnyRun(s.Name, expiredRuns) == "" {
			continue
		}
		region := lastPathSegment(s.Region)
		del := []string{"gcloud", "compute", "networks", "subnets", "delete", s.Name, "--region=" + region, "--project=" + opts.GCPProject, "--quiet"}
		item := SweepItem{Kind: "subnetwork", Name: s.Name, Scope: region}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	for netName := range expiredNetworks {
		del := []string{"gcloud", "compute", "networks", "delete", netName, "--project=" + opts.GCPProject, "--quiet"}
		item := SweepItem{Kind: "vpc-network", Name: netName}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepDNSZones(ctx context.Context, runner sweepCmdRunner, opts SweepOptions, nowUnix int64, report *SweepReport) error {
	type zoneItem struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	}
	items, err := listGcloudJSON[zoneItem](ctx, runner, "dns", "managed-zones", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, z := range items {
		expired, runID, exp := isExpiredE2ELabels(z.Labels, nowUnix)
		if !expired {
			continue
		}
		del := []string{"gcloud", "dns", "managed-zones", "delete", z.Name, "--project=" + opts.GCPProject, "--quiet"}
		item := SweepItem{Kind: "dns-zone", Name: z.Name, RunID: runID, ExpiresAt: exp}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, del); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepGCSBuckets(ctx context.Context, runner sweepCmdRunner, opts SweepOptions, nowUnix int64, report *SweepReport) error {
	type bktItem struct {
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	}
	items, err := listGcloudJSON[bktItem](ctx, runner, "storage", "buckets", "list", "--project="+opts.GCPProject, "--format=json")
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range items {
		expired, runID, exp := isExpiredE2ELabels(b.Labels, nowUnix)
		if !expired {
			continue
		}
		item := SweepItem{Kind: "gcs-bucket", Name: b.Name, RunID: runID, ExpiresAt: exp}
		rmObjs := []string{"gcloud", "storage", "rm", "--all-versions", "-r", "gs://" + b.Name}
		if derr := applyOrDryRunDelete(ctx, runner, opts.DryRun, item, report, rmObjs); derr != nil {
			errs = append(errs, derr)
		}
	}
	return errors.Join(errs...)
}

func sweepLocalManifests(opts SweepOptions, nowUnix int64, report *SweepReport) error {
	if strings.TrimSpace(opts.OutputsDir) == "" {
		return nil
	}
	matches, err := filepath.Glob(filepath.Join(opts.OutputsDir, "*", "run-manifest.json"))
	if err != nil {
		return err
	}
	for _, path := range matches {
		if err := inspectAndSweepManifest(path, opts.DryRun, nowUnix, report); err != nil {
			return err
		}
	}
	return nil
}

func inspectAndSweepManifest(path string, dryRun bool, nowUnix int64, report *SweepReport) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	if cleaned, _ := m["cleanedUp"].(bool); cleaned {
		return nil
	}
	expFloat, _ := m["expiresAt"].(float64)
	exp := int64(expFloat)
	if exp <= 0 || exp > nowUnix {
		return nil
	}
	runID, _ := m["e2eRunId"].(string)
	item := SweepItem{Kind: "e2e-manifest", Name: path, RunID: runID, ExpiresAt: exp}
	if dryRun {
		item.Action = "would-mark-cleaned"
		report.Items = append(report.Items, item)
		return nil
	}
	m["cleanedUp"] = true
	m["updatedAt"] = time.Unix(nowUnix, 0).UTC().Format(time.RFC3339)
	updated, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(updated, '\n'), 0o644); err != nil {
		return err
	}
	item.Action = "marked-cleaned"
	report.Items = append(report.Items, item)
	return nil
}
