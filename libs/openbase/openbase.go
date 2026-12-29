// Package openbase provides CLI-independent core OpenBase primitives for repository config discovery,
// shared Pulumi backend interaction, openbaseManifest parsing, stack coordinate resolution, and service discovery.
package openbase

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

const (
	// ManifestOutputKey is the structured stack output key written by OpenBase Pulumi components.
	ManifestOutputKey = "openbaseManifest"
	// DefaultBypassHeader is the default HTTP header carrying the OpenBase protection bypass secret.
	DefaultBypassHeader = "x-openbase-protection-bypass"
)

var (
	// ErrProjectNotFound reports a missing project when no Pulumi.yaml is found in the current repo tree.
	ErrProjectNotFound = errors.New("openbase: project could not be inferred; pass --project <name>")
	// ErrResourceNotFound reports a missing resource in openbaseManifest.
	ErrResourceNotFound = errors.New("openbase: manifest resource not found")
	// ErrAmbiguousResource reports multiple matching resources when no explicit resource name was supplied.
	ErrAmbiguousResource = errors.New("openbase: ambiguous manifest resource")
	// ErrAttributeNotFound reports a missing attribute key on a manifest resource.
	ErrAttributeNotFound = errors.New("openbase: manifest attribute not found")
	// ErrPrivateServiceNoExternalURL reports attempting external HTTP access against a private cluster-local service.
	ErrPrivateServiceNoExternalURL = errors.New("openbase: private service has no external URL")
)

// Manifest represents the parsed `openbaseManifest` Pulumi stack output.
type Manifest struct {
	// Org is the OpenBase organization scope recorded in the manifest.
	Org string `json:"org"`
	// Project is the OpenBase project slug recorded in the manifest (empty on platform stacks).
	Project string `json:"project"`
	// PlatformStack optionally records the referenced platform stack coordinate.
	PlatformStack string `json:"platformStack,omitempty"`
	// Resources maps logical resource aliases to their kind and exported string attributes.
	Resources map[string]ManifestResource `json:"resources"`
}

// ManifestResource represents one component entry in `openbaseManifest.resources`.
type ManifestResource struct {
	// Kind is the OpenBase resource kind (e.g. "k8s-service", "k8s-cluster", "neon-database").
	Kind string `json:"kind"`
	// Attributes holds stringified manifest attributes exported by the component.
	Attributes map[string]string `json:"attributes"`
}

// StackOutputs pairs a parsed openbaseManifest with raw top-level Pulumi stack outputs.
type StackOutputs struct {
	// StackRef is the resolved Pulumi stack coordinate ("<org>/<project>/<stack>").
	StackRef string
	// Manifest is the decoded openbaseManifest output, when present.
	Manifest Manifest
	// Raw holds all decoded top-level stack outputs.
	Raw map[string]any
}

// RepoConfig captures OpenBase project and Pulumi backend defaults discovered from Pulumi.yaml files.
type RepoConfig struct {
	// Project is the canonical OpenBase project slug (with any "-shared" suffix trimmed).
	Project string
	// BackendURL is the optional backend.url configured in Pulumi.yaml.
	BackendURL string
	// Source is the file path where Project was discovered.
	Source string
}

// ClusterManifest identifies a k8s-cluster entry resolved from the platform stack.
type ClusterManifest struct {
	// Name is the cluster alias in the platform stack's openbaseManifest.
	Name string
	// Attributes holds the cluster's exported manifest attributes.
	Attributes map[string]string
}

// ProjectGroup summarizes one OpenBase project and its active stacks in the shared backend.
type ProjectGroup struct {
	// Project is the canonical OpenBase project slug.
	Project string `json:"project"`
	// Org is the Pulumi organization slug owning the project's stacks.
	Org string `json:"org"`
	// Stacks lists active stack tiers in canonical order (platform, shared, dev, stage, prod, preview-*).
	Stacks []string `json:"stacks"`
}

// LookupMatch represents one resource matched from openbaseManifest.
type LookupMatch struct {
	// Name is the resource alias inside openbaseManifest.resources.
	Name string `json:"name"`
	// Kind is the OpenBase resource kind.
	Kind string `json:"kind"`
	// Attributes holds resource attributes (redacted unless showSecrets is enabled).
	Attributes map[string]string `json:"attributes"`
}

// ServiceEntry describes one deployed OpenBase service resolved from openbaseManifest.
type ServiceEntry struct {
	// Name is the logical service name.
	Name string `json:"name"`
	// Kind is the OpenBase service kind (k8s-service, gcp-cloud-run, vercel-web-app, etc.).
	Kind string `json:"kind"`
	// Visibility is the normalized 4-tier visibility mode (public, authenticated, internal, private).
	Visibility string `json:"visibility"`
	// Namespace is the Kubernetes namespace when running on k8s.
	Namespace string `json:"namespace,omitempty"`
	// GatewayAuth summarizes Gateway auth enforcement (none, preview-protected, gateway-auth, internal-protected, cluster-only).
	GatewayAuth string `json:"gatewayAuth"`
	// URL is the primary service endpoint URL.
	URL string `json:"url"`
	// ExternalURL is the external Gateway URL, when exposed.
	ExternalURL string `json:"externalUrl,omitempty"`
	// InternalURL is the cluster-local DNS URL, when running on k8s.
	InternalURL string `json:"internalUrl,omitempty"`
	// ClusterID is the owning Kubernetes cluster identifier, when running on k8s.
	ClusterID string `json:"clusterId,omitempty"`
}

// ServiceAuth represents a resolved HTTP authentication header for calling or proxying an OpenBase service.
type ServiceAuth struct {
	// HeaderName is the HTTP header name (e.g. "x-openbase-protection-bypass" or "Authorization").
	HeaderName string
	// HeaderValue is the HTTP header value.
	HeaderValue string
	// Description is a secret-free human label describing the auth mode.
	Description string
}

// Client interacts with an OpenBase shared Pulumi state backend independently of CLI plumbing.
type Client struct {
	// BackendURL optionally overrides PULUMI_BACKEND_URL and Pulumi.yaml backend.url.
	BackendURL string
	// Org optionally overrides auto-detected Pulumi organization slug.
	Org string
	// WorkDir sets the starting directory for repo config and preview-branch discovery (defaults to os.Getwd).
	WorkDir string
	// Runner executes external commands (defaults to osx.OSRunner).
	Runner osx.CommandRunner
	// EnvLookup reads environment variables (defaults to os.Getenv).
	EnvLookup func(string) string
}

// NewClient returns a Client backed by OS processes and environment variables.
func NewClient(backendURL, org, workDir string) *Client {
	return &Client{
		BackendURL: backendURL,
		Org:        org,
		WorkDir:    workDir,
		Runner:     osx.OSRunner{},
		EnvLookup:  os.Getenv,
	}
}

// CanonicalProject normalizes a Pulumi project name to its OpenBase project slug by trimming "-shared".
func CanonicalProject(pulumiProject string) string {
	if pulumiProject == "platform" {
		return "platform"
	}
	return strings.TrimSuffix(pulumiProject, "-shared")
}

// FormatStackRef maps (org, project, env) into OpenBase's canonical Pulumi stack coordinate.
func FormatStackRef(org, project, env string) string {
	if project == "platform" || env == "platform" {
		return fmt.Sprintf("%s/platform/platform", org)
	}
	if env == "shared" {
		proj := project
		if !strings.HasSuffix(proj, "-shared") {
			proj += "-shared"
		}
		return fmt.Sprintf("%s/%s/shared", org, proj)
	}
	return fmt.Sprintf("%s/%s/%s", org, project, env)
}

// DiscoverRepoConfig walks up from startDir to the Git root looking for OpenBase Pulumi.yaml files.
func DiscoverRepoConfig(startDir string) RepoConfig {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return RepoConfig{}
	}
	for {
		if cfg := inspectDirPulumiYAML(dir); cfg.Project != "" || cfg.BackendURL != "" {
			return cfg
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return RepoConfig{}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return RepoConfig{}
		}
		dir = parent
	}
}

// ParseManifest decodes a raw openbaseManifest JSON object into a typed Manifest.
func ParseManifest(v any) Manifest {
	m := Manifest{Resources: map[string]ManifestResource{}}
	root, ok := v.(map[string]any)
	if !ok {
		return m
	}
	m.Org, _ = root["org"].(string)
	m.Project, _ = root["project"].(string)
	m.PlatformStack, _ = root["platformStack"].(string)
	rawResources, ok := root["resources"].(map[string]any)
	if !ok {
		return m
	}
	for name, entryRaw := range rawResources {
		entryMap, ok := entryRaw.(map[string]any)
		if !ok {
			continue
		}
		res := ManifestResource{Attributes: map[string]string{}}
		res.Kind, _ = entryMap["kind"].(string)
		if attrs, ok := entryMap["attributes"].(map[string]any); ok {
			for k, val := range attrs {
				res.Attributes[k] = stringifyAttr(val)
			}
		}
		m.Resources[name] = res
	}
	return m
}

// GroupStacksByProject groups Pulumi stack summaries by canonical OpenBase project in tier order.
func GroupStacksByProject(stacks []pulumix.StackSummary) []ProjectGroup {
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

// FilterManifestResources filters manifest resources by optional kind and logical name, sorted by name.
func FilterManifestResources(m Manifest, kind, name string) []LookupMatch {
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

// SelectClusterFromManifest selects a k8s-cluster entry by alias or clusterId, failing on ambiguity.
func SelectClusterFromManifest(m Manifest, alias, clusterID string) (*ClusterManifest, error) {
	if alias != "" {
		res, ok := m.Resources[alias]
		if !ok {
			return nil, fmt.Errorf("%w: cluster %q in platform stack", ErrResourceNotFound, alias)
		}
		return &ClusterManifest{Name: alias, Attributes: res.Attributes}, nil
	}
	var matches []ClusterManifest
	for name, res := range m.Resources {
		if res.Kind != "k8s-cluster" {
			continue
		}
		if clusterID != "" && res.Attributes["clusterId"] != clusterID {
			continue
		}
		matches = append(matches, ClusterManifest{Name: name, Attributes: res.Attributes})
	}
	slices.SortFunc(matches, func(a, b ClusterManifest) int { return strings.Compare(a.Name, b.Name) })
	if len(matches) == 0 {
		return nil, fmt.Errorf("%w: no k8s-cluster entry in platform stack", ErrResourceNotFound)
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, c := range matches {
			names[i] = c.Name
		}
		return nil, fmt.Errorf("%w: multiple k8s-cluster entries (%s); pass --cluster <alias>", ErrAmbiguousResource, strings.Join(names, ", "))
	}
	return &matches[0], nil
}

// ExtractServices extracts all deployed OpenBase services from m for env, sorted by name.
func ExtractServices(m Manifest, env string) []ServiceEntry {
	var out []ServiceEntry
	for name, res := range m.Resources {
		if !isServiceResource(res) {
			continue
		}
		vis := res.Attributes["visibility"]
		if vis == "" {
			vis = "public"
		}
		primaryURL := firstNonEmpty(res.Attributes["url"], res.Attributes["externalUrl"], res.Attributes["internalUrl"])
		out = append(out, ServiceEntry{
			Name:        name,
			Kind:        res.Kind,
			Visibility:  vis,
			Namespace:   res.Attributes["namespace"],
			GatewayAuth: resolveGatewayAuthLabel(vis, env, res.Attributes),
			URL:         primaryURL,
			ExternalURL: res.Attributes["externalUrl"],
			InternalURL: res.Attributes["internalUrl"],
			ClusterID:   res.Attributes["clusterId"],
		})
	}
	slices.SortFunc(out, func(a, b ServiceEntry) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// IsSecretAttrKey reports whether a manifest attribute key looks like a credential or secret.
func IsSecretAttrKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range []string{"secret", "password", "token", "kubeconfig", "privatekey", "apikey", "connectionstring", "databaseurl", "dsn"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// RedactAttributes returns a copy of attrs masking secret-like values unless showSecrets is true.
func RedactAttributes(attrs map[string]string, showSecrets bool) map[string]string {
	out := make(map[string]string, len(attrs))
	for k, v := range attrs {
		if !showSecrets && v != "" && IsSecretAttrKey(k) {
			out[k] = "<redacted>"
			continue
		}
		out[k] = v
	}
	return out
}

// ResolvedBackendURL resolves the effective Pulumi backend URL from explicit config, env, or repo Pulumi.yaml.
func (c *Client) ResolvedBackendURL() string {
	if c != nil && strings.TrimSpace(c.BackendURL) != "" {
		return strings.TrimSpace(c.BackendURL)
	}
	if envURL := strings.TrimSpace(c.env("PULUMI_BACKEND_URL")); envURL != "" {
		return envURL
	}
	return DiscoverRepoConfig(c.workDir()).BackendURL
}

// ListStacks returns all Pulumi stacks in the configured shared backend.
func (c *Client) ListStacks(ctx context.Context) ([]pulumix.StackSummary, error) {
	return pulumix.ListStacks(ctx, c.runner(), c.ResolvedBackendURL())
}

// ListProjects returns all OpenBase projects and active environment stacks grouped in canonical tier order.
func (c *Client) ListProjects(ctx context.Context) ([]ProjectGroup, error) {
	stacks, err := c.ListStacks(ctx)
	if err != nil {
		return nil, err
	}
	return GroupStacksByProject(stacks), nil
}

// ReadStackOutputs reads and decodes top-level stack outputs and openbaseManifest for stackRef.
func (c *Client) ReadStackOutputs(ctx context.Context, stackRef string) (*StackOutputs, error) {
	raw, err := pulumix.ReadStackOutputs(ctx, c.runner(), c.ResolvedBackendURL(), stackRef)
	if err != nil {
		return nil, err
	}
	return &StackOutputs{
		StackRef: stackRef,
		Manifest: ParseManifest(raw[ManifestOutputKey]),
		Raw:      raw,
	}, nil
}

// ResolveOrg resolves the Pulumi organization slug from explicit Org or backend stacks, defaulting to "organization".
func (c *Client) ResolveOrg(ctx context.Context, project, env string) string {
	if c != nil && strings.TrimSpace(c.Org) != "" {
		return strings.TrimSpace(c.Org)
	}
	stacks, err := c.ListStacks(ctx)
	if err != nil || len(stacks) == 0 {
		return "organization"
	}
	for _, s := range stacks {
		p := pulumix.ParseStackName(s.Name)
		if CanonicalProject(p.Project) == project && p.Stack == env {
			return p.Org
		}
	}
	return pulumix.ParseStackName(stacks[0].Name).Org
}

// ResolveStackCoordinate resolves explicit flags or repo defaults into (stackRef, project, env).
func (c *Client) ResolveStackCoordinate(ctx context.Context, flagProject, flagEnv, flagStack string) (string, string, string, error) {
	if s := strings.TrimSpace(flagStack); s != "" {
		parsed := pulumix.ParseStackName(s)
		return s, CanonicalProject(parsed.Project), parsed.Stack, nil
	}
	project := strings.TrimSpace(flagProject)
	if project == "" {
		project = DiscoverRepoConfig(c.workDir()).Project
	}
	env := c.resolveDefaultEnv(ctx, project, flagEnv)
	if env == "platform" && project == "" {
		project = "platform"
	}
	if project == "" {
		return "", "", "", ErrProjectNotFound
	}
	org := c.ResolveOrg(ctx, project, env)
	return FormatStackRef(org, project, env), project, env, nil
}

// ResolvePlatformCluster reads the platform stack's openbaseManifest and resolves a k8s-cluster entry.
func (c *Client) ResolvePlatformCluster(ctx context.Context, alias, clusterID string) (*ClusterManifest, error) {
	org := c.ResolveOrg(ctx, "platform", "platform")
	outputs, err := c.ReadStackOutputs(ctx, FormatStackRef(org, "platform", "platform"))
	if err != nil {
		return nil, err
	}
	return SelectClusterFromManifest(outputs.Manifest, alias, clusterID)
}

// FindService locates a named service inside outputs.Manifest for env.
func FindService(outputs *StackOutputs, env, svcName string) (ServiceEntry, error) {
	for _, s := range ExtractServices(outputs.Manifest, env) {
		if s.Name == svcName {
			return s, nil
		}
	}
	return ServiceEntry{}, fmt.Errorf("%w: service %q in stack %q", ErrResourceNotFound, svcName, outputs.StackRef)
}

// ResolveServiceAuth resolves Bearer JWT or protection bypass headers for calling or proxying svc.
func (c *Client) ResolveServiceAuth(ctx context.Context, outputs *StackOutputs, svc ServiceEntry, flagJWT string) ServiceAuth {
	if jwt := firstNonEmpty(flagJWT, c.env("OPENBASE_JWT_TOKEN")); jwt != "" {
		return ServiceAuth{
			HeaderName:  "Authorization",
			HeaderValue: "Bearer " + jwt,
			Description: "Authorization: Bearer <jwt>",
		}
	}
	header := DefaultBypassHeader
	if envBypass := c.env("OPENBASE_PROTECTION_BYPASS"); envBypass != "" {
		return ServiceAuth{HeaderName: header, HeaderValue: envBypass, Description: header}
	}
	if outputs != nil {
		if topSecret, ok := outputs.Raw["protectionBypassSecret"].(string); ok && topSecret != "" {
			return ServiceAuth{HeaderName: header, HeaderValue: topSecret, Description: header}
		}
	}
	cluster, err := c.ResolvePlatformCluster(ctx, "", svc.ClusterID)
	if err != nil || cluster == nil {
		return ServiceAuth{}
	}
	if h := cluster.Attributes["protectionBypassHeader"]; h != "" {
		header = h
	}
	if sec := cluster.Attributes["protectionBypassSecret"]; sec != "" {
		return ServiceAuth{HeaderName: header, HeaderValue: sec, Description: header}
	}
	return ServiceAuth{}
}

// Env reads an environment variable through Client.EnvLookup (falling back to os.Getenv).
func (c *Client) Env(key string) string { return c.env(key) }

// RunnerOrDefault returns Client.Runner or osx.OSRunner when nil.
func (c *Client) RunnerOrDefault() osx.CommandRunner { return c.runner() }

// Private helpers ------------------------------------------------------------

func (c *Client) runner() osx.CommandRunner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return osx.OSRunner{}
}

func (c *Client) env(key string) string {
	if c != nil && c.EnvLookup != nil {
		return c.EnvLookup(key)
	}
	return os.Getenv(key)
}

func (c *Client) workDir() string {
	if c != nil && c.WorkDir != "" {
		return c.WorkDir
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func (c *Client) resolveDefaultEnv(ctx context.Context, project, flagEnv string) string {
	if e := strings.TrimSpace(flagEnv); e != "" {
		return e
	}
	if e := strings.TrimSpace(c.env("OPENBASE_ENV")); e != "" {
		return e
	}
	if project == "platform" {
		return "platform"
	}
	if branch := c.detectPreviewBranch(ctx); branch != "" {
		return branch
	}
	return "dev"
}

func (c *Client) detectPreviewBranch(ctx context.Context) string {
	out, err := c.runner().Run(ctx, osx.ExecSpec{
		Name: "git",
		Args: []string{"rev-parse", "--abbrev-ref", "HEAD"},
		Dir:  c.workDir(),
	})
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(out)
	if strings.HasPrefix(branch, "preview-") {
		return branch
	}
	return ""
}

func inspectDirPulumiYAML(dir string) RepoConfig {
	candidates := []string{
		filepath.Join("infra", "env", "Pulumi.yaml"),
		filepath.Join("infra", "shared", "Pulumi.yaml"),
		"Pulumi.yaml",
	}
	var out RepoConfig
	for _, rel := range candidates {
		path := filepath.Join(dir, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		proj, backend := pulumix.ParsePulumiYAML(string(data))
		if out.Project == "" && proj != "" {
			out.Project = CanonicalProject(proj)
			out.Source = path
		}
		if out.BackendURL == "" && backend != "" {
			out.BackendURL = backend
		}
	}
	return out
}

func stringifyAttr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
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

func isServiceResource(res ManifestResource) bool {
	switch res.Kind {
	case "k8s-service", "gcp-cloud-run", "vercel-web-app":
		return true
	default:
		_, hasVis := res.Attributes["visibility"]
		_, hasURL := res.Attributes["url"]
		return hasVis && hasURL
	}
}

func resolveGatewayAuthLabel(visibility, env string, attrs map[string]string) string {
	if explicit := firstNonEmpty(attrs["gatewayAuth"], attrs["edgeAuth"]); explicit != "" {
		return explicit
	}
	switch visibility {
	case "private":
		return "cluster-only"
	case "internal":
		return "internal-protected"
	case "authenticated":
		return "gateway-auth"
	default:
		if strings.HasPrefix(env, "preview-") && attrs["protectPreviews"] != "false" {
			return "preview-protected"
		}
		return "none"
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
