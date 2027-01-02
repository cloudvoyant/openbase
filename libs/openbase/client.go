package openbase

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// Client is the top-level OpenBase SDK handle scoped to one organization and Pulumi state backend.
// Multi-org or multi-backend consumers instantiate one Client per organization/backend.
type Client struct {
	// BackendURL optionally overrides PULUMI_BACKEND_URL and Pulumi.yaml backend.url.
	BackendURL string
	// Org optionally overrides the auto-detected Pulumi organization slug.
	Org string
	// WorkDir sets the starting directory for repo config and preview-branch discovery (defaults to os.Getwd).
	WorkDir string
	// Logger optionally emits structured slog events across backend, HTTP, and OS operations.
	Logger *slog.Logger
	// HTTPClient optionally supplies a custom base *http.Client for service probes and proxies.
	HTTPClient *http.Client
	// EnvLookup reads environment variables (defaults to os.Getenv).
	EnvLookup func(string) string
}

// PlatformAccount describes one Tier-1 organization account or foundation resource in the platform stack.
type PlatformAccount struct {
	// Name is the logical alias inside the platform stack's openbaseManifest (e.g. "gcp", "vercel", "k8s").
	Name string `json:"name"`
	// Kind is the OpenBase resource kind (e.g. "gcp-account", "vercel-account", "neon-account", "kinde-account", "k8s-cluster").
	Kind string `json:"kind"`
	// Provider is the normalized provider prefix derived from Kind (e.g. "gcp", "vercel", "neon", "kinde", "k8s").
	Provider string `json:"provider"`
	// Attributes holds the resource's exported manifest attributes.
	Attributes map[string]string `json:"attributes"`
}

// Platform represents the organization-wide platform scope (<org>/platform/platform) on a Client.
type Platform struct {
	client *Client
}

// Stack represents an explicit stack reference (such as shared or a raw --stack override) on a Client.
type Stack struct {
	client  *Client
	rawRef  string
	project string
	env     string
}

// NewClient constructs an OpenBase SDK Client scoped to one organization/backend from cfg.
func NewClient(cfg ClientConfig) *Client {
	envLookup := cfg.EnvLookup
	if envLookup == nil {
		envLookup = os.Getenv
	}
	return &Client{
		BackendURL: strings.TrimSpace(cfg.BackendURL),
		Org:        strings.TrimSpace(cfg.Org),
		WorkDir:    cfg.WorkDir,
		Logger:     cfg.Logger,
		HTTPClient: cfg.HTTPClient,
		EnvLookup:  envLookup,
	}
}

// Platform returns a handle to the organization's platform stack (<org>/platform/platform).
func (c *Client) Platform() *Platform {
	return &Platform{client: c}
}

// Stack returns a handle targeting an explicit Pulumi stack reference (<org>/<project>/<stack>).
func (c *Client) Stack(rawRef string) *Stack {
	return &Stack{client: c, rawRef: strings.TrimSpace(rawRef)}
}

// ProviderFromKind extracts the normalized provider identifier from an OpenBase resource kind (e.g. "gcp-account" -> "gcp").
func ProviderFromKind(kind string) string {
	trimmed := strings.TrimSpace(kind)
	if trimmed == "" {
		return ""
	}
	if prefix, _, ok := strings.Cut(trimmed, "-"); ok {
		return prefix
	}
	return trimmed
}

// Outputs reads the platform stack's outputs and openbaseManifest (preferring <org>/openbase/platform with fallback to legacy <org>/platform/platform).
func (p *Platform) Outputs(ctx context.Context) (*StackOutputs, error) {
	if override := strings.TrimSpace(p.client.Env("OPENBASE_PLATFORM_STACK")); override != "" {
		return p.client.ReadStackOutputs(ctx, override)
	}
	org := p.client.ResolveOrg(ctx, "openbase", "platform")
	if out, err := p.client.ReadStackOutputs(ctx, FormatStackRef(org, "openbase", "platform")); err == nil {
		return out, nil
	}
	// Legacy fallback retained while live platform stacks (e.g. cloudvoyant/platform) still use Pulumi project name "platform" (<org>/platform/platform).
	legacyOrg := p.client.ResolveOrg(ctx, "platform", "platform")
	return p.client.ReadStackOutputs(ctx, FormatStackRef(legacyOrg, "platform", "platform"))
}

// Accounts lists all Tier-1 organization accounts and foundations exported in the platform stack's openbaseManifest.
func (p *Platform) Accounts(ctx context.Context) ([]PlatformAccount, error) {
	outputs, err := p.Outputs(ctx)
	if err != nil {
		return nil, err
	}
	return ExtractPlatformAccounts(outputs.Manifest), nil
}

// Providers returns the sorted, deduplicated provider names provisioned on this organization's platform (e.g. "gcp", "k8s", "neon", "vercel").
func (p *Platform) Providers(ctx context.Context) ([]string, error) {
	accounts, err := p.Accounts(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var providers []string
	for _, acc := range accounts {
		if acc.Provider == "" || seen[acc.Provider] {
			continue
		}
		seen[acc.Provider] = true
		providers = append(providers, acc.Provider)
	}
	slices.Sort(providers)
	return providers, nil
}

// ExtractPlatformAccounts extracts all platform stack manifest entries sorted by name.
func ExtractPlatformAccounts(m Manifest) []PlatformAccount {
	accounts := make([]PlatformAccount, 0, len(m.Resources))
	for name, res := range m.Resources {
		accounts = append(accounts, PlatformAccount{
			Name:       name,
			Kind:       res.Kind,
			Provider:   ProviderFromKind(res.Kind),
			Attributes: res.Attributes,
		})
	}
	slices.SortFunc(accounts, func(a, b PlatformAccount) int { return strings.Compare(a.Name, b.Name) })
	return accounts
}

// Outputs reads stack outputs and openbaseManifest for this Stack handle.
func (s *Stack) Outputs(ctx context.Context) (*StackOutputs, error) {
	if s.rawRef != "" {
		return s.client.ReadStackOutputs(ctx, s.rawRef)
	}
	if strings.TrimSpace(s.project) == "" {
		return nil, ErrProjectNotFound
	}
	org := s.client.ResolveOrg(ctx, s.project, s.env)
	return s.client.ReadStackOutputs(ctx, FormatStackRef(org, s.project, s.env))
}

// Services reads this stack's outputs and returns all deployed OpenBase Services.
func (s *Stack) Services(ctx context.Context) ([]*Service, error) {
	outputs, err := s.Outputs(ctx)
	if err != nil {
		return nil, err
	}
	return bindServices(s.client, outputs, outputs.Env), nil
}

// Service locates one deployed Service by logical name in this stack.
func (s *Stack) Service(ctx context.Context, name string) (*Service, error) {
	outputs, err := s.Outputs(ctx)
	if err != nil {
		return nil, err
	}
	return findBoundService(s.client, outputs, outputs.Env, name)
}

// ResolvedBackendURL resolves the effective Pulumi backend URL from Client.BackendURL, PULUMI_BACKEND_URL, or repo Pulumi.yaml.
func (c *Client) ResolvedBackendURL() string {
	if c != nil && strings.TrimSpace(c.BackendURL) != "" {
		return strings.TrimSpace(c.BackendURL)
	}
	if envURL := strings.TrimSpace(c.Env("PULUMI_BACKEND_URL")); envURL != "" {
		return envURL
	}
	return DiscoverRepoConfig(c.workDir()).BackendURL
}

// ListStacks returns all Pulumi stacks stored in this Client's remote state backend.
func (c *Client) ListStacks(ctx context.Context) ([]pulumix.RemoteStackSummary, error) {
	return pulumix.ListRemoteStacks(ctx, c.ResolvedBackendURL(), c.Logger)
}

// ReadStackOutputs reads top-level outputs and parses openbaseManifest for stackRef from this Client's state backend.
func (c *Client) ReadStackOutputs(ctx context.Context, stackRef string) (*StackOutputs, error) {
	raw, err := pulumix.ReadRemoteStackOutputs(ctx, c.ResolvedBackendURL(), stackRef, c.Logger)
	if err != nil {
		return nil, err
	}
	parsed := pulumix.ParseStackName(stackRef)
	return &StackOutputs{
		StackRef: stackRef,
		Project:  CanonicalProject(parsed.Project),
		Env:      parsed.Stack,
		Manifest: ParseManifest(raw[ManifestOutputKey]),
		Raw:      raw,
	}, nil
}

// ResolveOrg resolves the Pulumi organization slug from Client.Org or remote stacks, defaulting to "organization".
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

// Env reads an environment variable via Client.EnvLookup (falling back to os.Getenv).
func (c *Client) Env(key string) string {
	if c != nil && c.EnvLookup != nil {
		return c.EnvLookup(key)
	}
	return os.Getenv(key)
}

// BuildHTTPClient constructs an *http.Client honoring Client.HTTPClient, optional gatewayAddr dial override, redirect policy, and timeout.
func (c *Client) BuildHTTPClient(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var baseTransport http.RoundTripper
	if c != nil && c.HTTPClient != nil && c.HTTPClient.Transport != nil {
		baseTransport = c.HTTPClient.Transport
	}
	transport := buildTransport(baseTransport, gatewayAddr)
	client := &http.Client{Transport: transport, Timeout: timeout}
	if !followRedirects {
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
	}
	return client
}

// Private helpers ------------------------------------------------------------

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

func (c *Client) detectPreviewBranch(ctx context.Context) string {
	out, err := osx.Run(ctx, osx.ExecSpec{
		Name:   "git",
		Args:   []string{"rev-parse", "--abbrev-ref", "HEAD"},
		Dir:    c.workDir(),
		Logger: c.Logger,
	})
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(out)
	if strings.HasPrefix(branch, PreviewPrefix) {
		return branch
	}
	return ""
}

func buildTransport(base http.RoundTripper, gatewayAddr string) http.RoundTripper {
	addr := strings.TrimSpace(gatewayAddr)
	if addr == "" && base != nil {
		return base
	}
	var tr *http.Transport
	if existing, ok := base.(*http.Transport); ok && existing != nil {
		tr = existing.Clone()
	} else {
		tr = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		}
	}
	if addr != "" {
		dialAddr, tlsServer := parseGatewayAddr(addr)
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dialAddr)
		}
		if tlsServer != "" {
			tr.TLSClientConfig = &tls.Config{ServerName: tlsServer, MinVersion: tls.VersionTLS12}
		}
	}
	return tr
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
