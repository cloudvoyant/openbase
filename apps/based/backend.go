package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Public API -----------------------------------------------------------------

// ManifestOutputKey matches core.ManifestOutputKey written by OpenBase Pulumi components.
const ManifestOutputKey = "openbaseManifest"

var (
	// ErrProjectNotFound reports missing --project when no repo Pulumi.yaml or premise.yaml is found.
	ErrProjectNotFound = errors.New("based: project could not be inferred; pass --project <name>")
	// ErrResourceNotFound reports a missing resource in openbaseManifest.
	ErrResourceNotFound = errors.New("based: manifest resource not found")
	// ErrAmbiguousResource reports multiple matching resources when no explicit resource name was passed.
	ErrAmbiguousResource = errors.New("based: ambiguous manifest resource")
	// ErrAttributeNotFound reports a missing attribute key on a manifest resource.
	ErrAttributeNotFound = errors.New("based: manifest attribute not found")
)

// ExecSpec describes an external CLI invocation executed by CommandRunner.
type ExecSpec struct {
	Name   string
	Args   []string
	Env    []string
	Dir    string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// CommandRunner executes external CLI binaries (pulumi, kubectl, kind, git) for testability.
type CommandRunner interface {
	Run(ctx context.Context, spec ExecSpec) (string, error)
	RunStreaming(ctx context.Context, spec ExecSpec) error
}

// CLIOptions holds shared flags and injectable dependencies for all based subcommands.
type CLIOptions struct {
	BackendURL string
	Org        string
	WorkDir    string
	Runner     CommandRunner
	EnvLookup  func(string) string
	HTTPClient func(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client
}

// StackSummary represents one stack entry from `pulumi stack ls --all --json`.
type StackSummary struct {
	Name          string `json:"name"`
	Current       bool   `json:"current"`
	LastUpdate    string `json:"lastUpdate,omitempty"`
	ResourceCount int    `json:"resourceCount,omitempty"`
}

// ParsedStack splits a Pulumi stack coordinate into org, project, and stack name.
type ParsedStack struct {
	Org      string
	Project  string
	Stack    string
	FullName string
}

// Manifest represents the parsed `openbaseManifest` stack output.
type Manifest struct {
	Org           string                      `json:"org"`
	Project       string                      `json:"project"`
	PlatformStack string                      `json:"platformStack,omitempty"`
	Resources     map[string]ManifestResource `json:"resources"`
}

// ManifestResource represents one component entry in `openbaseManifest.resources`.
type ManifestResource struct {
	Kind       string            `json:"kind"`
	Attributes map[string]string `json:"attributes"`
}

// StackOutputs holds both the parsed openbaseManifest and raw top-level stack outputs.
type StackOutputs struct {
	StackRef string
	Manifest Manifest
	Raw      map[string]any
}

// RepoContext captures project and backend defaults inferred from the current directory tree.
type RepoContext struct {
	Project    string
	BackendURL string
	Source     string
}

// ClusterManifest identifies a k8s-cluster entry resolved from the platform stack.
type ClusterManifest struct {
	Name       string
	Attributes map[string]string
}

// NewDefaultCLIOptions returns production CLIOptions backed by OS processes and stdlib HTTP.
func NewDefaultCLIOptions() *CLIOptions {
	return &CLIOptions{
		Runner:     osCommandRunner{},
		EnvLookup:  os.Getenv,
		HTTPClient: defaultHTTPClient,
	}
}

// Private helpers ------------------------------------------------------------

type osCommandRunner struct{}

func (osCommandRunner) Run(ctx context.Context, spec ExecSpec) (string, error) {
	cmd := buildExecCmd(ctx, spec)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("%s %s failed: %w: %s", spec.Name, strings.Join(spec.Args, " "), err, msg)
	}
	return stdout.String(), nil
}

func (osCommandRunner) RunStreaming(ctx context.Context, spec ExecSpec) error {
	cmd := buildExecCmd(ctx, spec)
	cmd.Stdout = spec.Stdout
	cmd.Stderr = spec.Stderr
	return cmd.Run()
}

func buildExecCmd(ctx context.Context, spec ExecSpec) *exec.Cmd {
	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	if spec.Dir != "" {
		cmd.Dir = spec.Dir
	}
	if spec.Stdin != nil {
		cmd.Stdin = spec.Stdin
	}
	if len(spec.Env) > 0 {
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	return cmd
}

func (o *CLIOptions) runner() CommandRunner {
	if o != nil && o.Runner != nil {
		return o.Runner
	}
	return osCommandRunner{}
}

func (o *CLIOptions) env(key string) string {
	if o != nil && o.EnvLookup != nil {
		return o.EnvLookup(key)
	}
	return os.Getenv(key)
}

func (o *CLIOptions) workDir() string {
	if o != nil && o.WorkDir != "" {
		return o.WorkDir
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func (o *CLIOptions) httpClient(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client {
	if o != nil && o.HTTPClient != nil {
		return o.HTTPClient(gatewayAddr, followRedirects, timeout)
	}
	return defaultHTTPClient(gatewayAddr, followRedirects, timeout)
}

func defaultHTTPClient(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	if addr := strings.TrimSpace(gatewayAddr); addr != "" {
		dialAddr, tlsServer := parseGatewayAddr(addr)
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dialAddr)
		}
		if tlsServer != "" {
			transport.TLSClientConfig = &tls.Config{ServerName: tlsServer, MinVersion: tls.VersionTLS12}
		}
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

func parseGatewayAddr(raw string) (string, string) {
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err == nil && u.Host != "" {
			host := u.Host
			if !strings.Contains(host, ":") {
				if u.Scheme == "https" {
					host += ":443"
				} else {
					host += ":80"
				}
			}
			if u.Scheme == "https" {
				return host, u.Hostname()
			}
			return host, ""
		}
	}
	return raw, ""
}

func (o *CLIOptions) resolvedBackendURL() string {
	if o != nil && strings.TrimSpace(o.BackendURL) != "" {
		return strings.TrimSpace(o.BackendURL)
	}
	if envURL := strings.TrimSpace(o.env("PULUMI_BACKEND_URL")); envURL != "" {
		return envURL
	}
	return discoverRepoContext(o.workDir()).BackendURL
}

func (o *CLIOptions) pulumiEnv() []string {
	env := []string{"PULUMI_SKIP_UPDATE_CHECK=true"}
	if backend := o.resolvedBackendURL(); backend != "" {
		env = append(env, "PULUMI_BACKEND_URL="+backend)
	}
	return env
}

func (o *CLIOptions) listStacks(ctx context.Context) ([]StackSummary, error) {
	out, err := o.runner().Run(ctx, ExecSpec{
		Name: "pulumi",
		Args: []string{"stack", "ls", "--all", "--json"},
		Env:  o.pulumiEnv(),
	})
	if err != nil {
		return nil, fmt.Errorf("list Pulumi stacks: %w", err)
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var stacks []StackSummary
	if err := json.Unmarshal([]byte(trimmed), &stacks); err != nil {
		return nil, fmt.Errorf("parse pulumi stack ls JSON: %w", err)
	}
	return stacks, nil
}

func (o *CLIOptions) readStackOutputs(ctx context.Context, stackRef string) (*StackOutputs, error) {
	out, err := o.runner().Run(ctx, ExecSpec{
		Name: "pulumi",
		Args: []string{"stack", "output", "--stack", stackRef, "--json", "--show-secrets"},
		Env:  o.pulumiEnv(),
	})
	if err != nil {
		return nil, fmt.Errorf("read outputs for stack %q: %w", stackRef, err)
	}
	return parseStackOutputsJSON(stackRef, out)
}

func parseStackOutputsJSON(stackRef, rawJSON string) (*StackOutputs, error) {
	raw := map[string]any{}
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed != "" && trimmed != "null" {
		if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
			return nil, fmt.Errorf("parse outputs JSON for stack %q: %w", stackRef, err)
		}
	}
	manifest := parseManifestValue(raw[ManifestOutputKey])
	return &StackOutputs{
		StackRef: stackRef,
		Manifest: manifest,
		Raw:      raw,
	}, nil
}

func parseManifestValue(v any) Manifest {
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
		res := ManifestResource{
			Attributes: map[string]string{},
		}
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

func stringifyAttr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func parseStackName(full string) ParsedStack {
	trimmed := strings.TrimSpace(full)
	parts := strings.Split(trimmed, "/")
	switch len(parts) {
	case 3:
		return ParsedStack{Org: parts[0], Project: parts[1], Stack: parts[2], FullName: trimmed}
	case 2:
		return ParsedStack{Org: "organization", Project: parts[0], Stack: parts[1], FullName: trimmed}
	default:
		return ParsedStack{Org: "organization", Stack: trimmed, FullName: trimmed}
	}
}

func canonicalOpenBaseProject(pulumiProject string) string {
	if pulumiProject == "platform" {
		return "platform"
	}
	return strings.TrimSuffix(pulumiProject, "-shared")
}

func discoverRepoContext(startDir string) RepoContext {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return RepoContext{}
	}
	for {
		if ctx := inspectDirContext(dir); ctx.Project != "" || ctx.BackendURL != "" {
			return ctx
		}
		if hasGitRoot(dir) {
			return RepoContext{}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return RepoContext{}
		}
		dir = parent
	}
}

func inspectDirContext(dir string) RepoContext {
	candidates := []struct {
		rel       string
		isPremise bool
	}{
		{rel: filepath.Join("infra", "env", "Pulumi.yaml")},
		{rel: filepath.Join("infra", "shared", "Pulumi.yaml")},
		{rel: "Pulumi.yaml"},
		{rel: "premise.yaml", isPremise: true},
	}
	var out RepoContext
	for _, c := range candidates {
		path := filepath.Join(dir, c.rel)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		proj, backend := parseSimpleYAMLConfig(string(data), c.isPremise)
		if out.Project == "" && proj != "" {
			out.Project = canonicalOpenBaseProject(proj)
			out.Source = path
		}
		if out.BackendURL == "" && backend != "" {
			out.BackendURL = backend
		}
	}
	return out
}

func parseSimpleYAMLConfig(content string, isPremise bool) (string, string) {
	var state yamlConfigState
	for _, rawLine := range strings.Split(content, "\n") {
		state.applyLine(rawLine, isPremise)
	}
	return state.project, state.backendURL
}

type yamlConfigState struct {
	project    string
	backendURL string
	section    string
}

func (s *yamlConfigState) applyLine(rawLine string, isPremise bool) {
	line := stripYAMLComment(rawLine)
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return
	}
	key, val, ok := splitYAMLKeyValue(trimmed)
	if !ok {
		return
	}
	indent := len(line) - len(strings.TrimLeft(line, " \t"))
	if indent == 0 {
		s.applyTopLevel(key, val, isPremise)
		return
	}
	s.applyNested(key, val, isPremise)
}

func (s *yamlConfigState) applyTopLevel(key, val string, isPremise bool) {
	s.section = key
	if !isPremise && key == "name" && val != "" {
		s.project = val
	}
}

func (s *yamlConfigState) applyNested(key, val string, isPremise bool) {
	if isPremise && s.section == "workspace" && key == "name" && s.project == "" {
		s.project = val
	}
	if s.section == "backend" && key == "url" && s.backendURL == "" {
		s.backendURL = val
	}
}

func stripYAMLComment(line string) string {
	inSingle, inDouble := false, false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:i]
			}
		}
	}
	return line
}

func splitYAMLKeyValue(trimmed string) (string, string, bool) {
	idx := strings.IndexByte(trimmed, ':')
	if idx <= 0 {
		return "", "", false
	}
	key := strings.TrimSpace(trimmed[:idx])
	val := strings.TrimSpace(trimmed[idx+1:])
	val = strings.Trim(val, `"'`)
	return key, val, true
}

func hasGitRoot(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func (o *CLIOptions) resolveStackCoordinate(ctx context.Context, flagProject, flagEnv, flagStack string) (string, string, string, error) {
	if s := strings.TrimSpace(flagStack); s != "" {
		parsed := parseStackName(s)
		return s, canonicalOpenBaseProject(parsed.Project), parsed.Stack, nil
	}
	project := strings.TrimSpace(flagProject)
	if project == "" {
		project = discoverRepoContext(o.workDir()).Project
	}
	env := o.resolveDefaultEnv(ctx, project, flagEnv)
	if env == "platform" && project == "" {
		project = "platform"
	}
	if project == "" {
		return "", "", "", ErrProjectNotFound
	}
	org := o.resolveOrg(ctx, project, env)
	ref := formatStackRef(org, project, env)
	return ref, project, env, nil
}

func (o *CLIOptions) resolveDefaultEnv(ctx context.Context, project, flagEnv string) string {
	if e := strings.TrimSpace(flagEnv); e != "" {
		return e
	}
	if e := strings.TrimSpace(o.env("OPENBASE_ENV")); e != "" {
		return e
	}
	if project == "platform" {
		return "platform"
	}
	if branch := o.detectPreviewBranch(ctx); branch != "" {
		return branch
	}
	return "dev"
}

func (o *CLIOptions) detectPreviewBranch(ctx context.Context) string {
	out, err := o.runner().Run(ctx, ExecSpec{
		Name: "git",
		Args: []string{"rev-parse", "--abbrev-ref", "HEAD"},
		Dir:  o.workDir(),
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

func (o *CLIOptions) resolveOrg(ctx context.Context, project, env string) string {
	if o != nil && strings.TrimSpace(o.Org) != "" {
		return strings.TrimSpace(o.Org)
	}
	stacks, err := o.listStacks(ctx)
	if err != nil || len(stacks) == 0 {
		return "organization"
	}
	for _, s := range stacks {
		p := parseStackName(s.Name)
		if canonicalOpenBaseProject(p.Project) == project && p.Stack == env {
			return p.Org
		}
	}
	return parseStackName(stacks[0].Name).Org
}

func formatStackRef(org, project, env string) string {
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

func (o *CLIOptions) resolvePlatformCluster(ctx context.Context, alias, clusterID string) (*ClusterManifest, error) {
	org := o.resolveOrg(ctx, "platform", "platform")
	outputs, err := o.readStackOutputs(ctx, fmt.Sprintf("%s/platform/platform", org))
	if err != nil {
		return nil, err
	}
	return selectClusterFromManifest(outputs.Manifest, alias, clusterID)
}

func selectClusterFromManifest(m Manifest, alias, clusterID string) (*ClusterManifest, error) {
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

func isSecretAttrKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range []string{"secret", "password", "token", "kubeconfig", "privatekey", "apikey", "connectionstring", "databaseurl", "dsn"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func redactAttributes(attrs map[string]string, showSecrets bool) map[string]string {
	out := make(map[string]string, len(attrs))
	for k, v := range attrs {
		if !showSecrets && v != "" && isSecretAttrKey(k) {
			out[k] = "<redacted>"
			continue
		}
		out[k] = v
	}
	return out
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
