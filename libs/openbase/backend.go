package openbase

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// DefaultBackendName is the logical name used when a Client configures a single default backend.
const DefaultBackendName = "default"

// ErrBackendNotFound reports requesting an unregistered named backend on Client.
var ErrBackendNotFound = errors.New("openbase: backend not found")

// Backend connects OpenBase entity queries (and future mutations) to one remote Pulumi state backend.
type Backend struct {
	// Name is the logical backend alias (defaults to DefaultBackendName).
	Name string
	// Tenant optionally scopes operations to a tenant identifier.
	Tenant string
	// URL optionally overrides PULUMI_BACKEND_URL and Pulumi.yaml backend.url.
	URL string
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

// Client is the top-level OpenBase SDK handle managing one or more named Backends with shared Logger and HTTPClient.
type Client struct {
	// Logger is the shared structured logger inherited by registered Backends.
	Logger *slog.Logger
	// HTTPClient is the optional shared base HTTP client inherited by registered Backends.
	HTTPClient *http.Client
	// ActiveBackend names the currently selected backend (defaults to DefaultBackendName).
	ActiveBackend string

	backends map[string]*Backend
}

// Platform represents the organization-wide platform scope (<org>/platform/platform) on a Backend.
type Platform struct {
	backend *Backend
}

// Stack represents an explicit stack reference (such as shared or a raw --stack override) on a Backend.
type Stack struct {
	backend *Backend
	rawRef  string
	project string
	env     string
}

// ClientOption configures NewClient.
type ClientOption func(*Client)

// WithLogger injects a structured *slog.Logger into Client and its Backends.
func WithLogger(logger *slog.Logger) ClientOption {
	return func(c *Client) { c.Logger = logger }
}

// WithHTTPClient injects a custom *http.Client into Client and its Backends.
func WithHTTPClient(client *http.Client) ClientOption {
	return func(c *Client) { c.HTTPClient = client }
}

// WithBackend registers an additional named BackendConfig on Client.
func WithBackend(cfg BackendConfig) ClientOption {
	return func(c *Client) { c.AddBackend(cfg) }
}

// NewClient constructs an OpenBase SDK Client with a default Backend and optional Logger, HTTPClient, or extra Backends.
func NewClient(defaultCfg BackendConfig, workDir string, opts ...ClientOption) *Client {
	c := &Client{
		ActiveBackend: firstNonEmpty(defaultCfg.Name, DefaultBackendName),
		backends:      map[string]*Backend{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	b := NewBackend(defaultCfg, workDir, c.Logger, c.HTTPClient)
	c.backends[b.Name] = b
	for _, existing := range c.backends {
		if existing.Logger == nil {
			existing.Logger = c.Logger
		}
		if existing.HTTPClient == nil {
			existing.HTTPClient = c.HTTPClient
		}
		if existing.WorkDir == "" {
			existing.WorkDir = workDir
		}
	}
	return c
}

// NewBackend creates a single Backend handle from cfg.
func NewBackend(cfg BackendConfig, workDir string, logger *slog.Logger, httpClient *http.Client) *Backend {
	return &Backend{
		Name:       firstNonEmpty(cfg.Name, DefaultBackendName),
		Tenant:     strings.TrimSpace(cfg.Tenant),
		URL:        strings.TrimSpace(cfg.URL),
		Org:        strings.TrimSpace(cfg.Org),
		WorkDir:    workDir,
		Logger:     logger,
		HTTPClient: httpClient,
		EnvLookup:  os.Getenv,
	}
}

// AddBackend registers or replaces a named Backend on Client.
func (c *Client) AddBackend(cfg BackendConfig) *Backend {
	if c.backends == nil {
		c.backends = map[string]*Backend{}
	}
	b := NewBackend(cfg, "", c.Logger, c.HTTPClient)
	c.backends[b.Name] = b
	return b
}

// Backend returns the named Backend (or ActiveBackend when name is omitted).
func (c *Client) Backend(name ...string) (*Backend, error) {
	key := c.ActiveBackend
	if len(name) > 0 && strings.TrimSpace(name[0]) != "" {
		key = strings.TrimSpace(name[0])
	}
	if key == "" {
		key = DefaultBackendName
	}
	if c != nil && c.backends != nil {
		if b, ok := c.backends[key]; ok {
			return b, nil
		}
	}
	return nil, fmt.Errorf("%w: %q", ErrBackendNotFound, key)
}

// DefaultBackend returns the active Backend (creating an empty OS-backed default if nil).
func (c *Client) DefaultBackend() *Backend {
	if b, err := c.Backend(); err == nil {
		return b
	}
	return NewBackend(BackendConfig{}, "", nil, nil)
}

// Platform returns a handle to the backend's organization platform stack (<org>/platform/platform).
func (b *Backend) Platform() *Platform {
	return &Platform{backend: b}
}

// Stack returns a handle targeting an explicit Pulumi stack reference (<org>/<project>/<stack>).
func (b *Backend) Stack(rawRef string) *Stack {
	return &Stack{backend: b, rawRef: strings.TrimSpace(rawRef)}
}

// Outputs reads the platform stack's outputs and openbaseManifest.
func (p *Platform) Outputs(ctx context.Context) (*StackOutputs, error) {
	org := p.backend.ResolveOrg(ctx, "platform", "platform")
	return p.backend.ReadStackOutputs(ctx, FormatStackRef(org, "platform", "platform"))
}

// Outputs reads stack outputs and openbaseManifest for this Stack handle.
func (s *Stack) Outputs(ctx context.Context) (*StackOutputs, error) {
	if s.rawRef != "" {
		return s.backend.ReadStackOutputs(ctx, s.rawRef)
	}
	if strings.TrimSpace(s.project) == "" {
		return nil, ErrProjectNotFound
	}
	org := s.backend.ResolveOrg(ctx, s.project, s.env)
	return s.backend.ReadStackOutputs(ctx, FormatStackRef(org, s.project, s.env))
}

// ResolvedURL resolves the effective Pulumi backend URL from Backend.URL, PULUMI_BACKEND_URL, or repo Pulumi.yaml.
func (b *Backend) ResolvedURL() string {
	if b != nil && strings.TrimSpace(b.URL) != "" {
		return strings.TrimSpace(b.URL)
	}
	if envURL := strings.TrimSpace(b.Env("PULUMI_BACKEND_URL")); envURL != "" {
		return envURL
	}
	return DiscoverRepoConfig(b.workDir()).BackendURL
}

// ListStacks returns all Pulumi stacks stored in this remote backend.
func (b *Backend) ListStacks(ctx context.Context) ([]pulumix.RemoteStackSummary, error) {
	return pulumix.ListRemoteStacks(ctx, b.ResolvedURL(), b.Logger)
}

// ReadStackOutputs reads top-level outputs and parses openbaseManifest for stackRef from this backend.
func (b *Backend) ReadStackOutputs(ctx context.Context, stackRef string) (*StackOutputs, error) {
	raw, err := pulumix.ReadRemoteStackOutputs(ctx, b.ResolvedURL(), stackRef, b.Logger)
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

// ResolveOrg resolves the Pulumi organization slug from Backend.Org or remote stacks, defaulting to "organization".
func (b *Backend) ResolveOrg(ctx context.Context, project, env string) string {
	if b != nil && strings.TrimSpace(b.Org) != "" {
		return strings.TrimSpace(b.Org)
	}
	stacks, err := b.ListStacks(ctx)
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

// Env reads an environment variable via Backend.EnvLookup (falling back to os.Getenv).
func (b *Backend) Env(key string) string {
	if b != nil && b.EnvLookup != nil {
		return b.EnvLookup(key)
	}
	return os.Getenv(key)
}

// BuildHTTPClient constructs an *http.Client honoring Backend.HTTPClient, optional gatewayAddr dial override, redirect policy, and timeout.
func (b *Backend) BuildHTTPClient(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var baseTransport http.RoundTripper
	if b != nil && b.HTTPClient != nil && b.HTTPClient.Transport != nil {
		baseTransport = b.HTTPClient.Transport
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

func (b *Backend) workDir() string {
	if b != nil && b.WorkDir != "" {
		return b.WorkDir
	}
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

func (b *Backend) detectPreviewBranch(ctx context.Context) string {
	out, err := osx.Run(ctx, osx.ExecSpec{
		Name:   "git",
		Args:   []string{"rev-parse", "--abbrev-ref", "HEAD"},
		Dir:    b.workDir(),
		Logger: b.Logger,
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
