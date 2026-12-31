package openbase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Public API -----------------------------------------------------------------

// DefaultBypassHeader is the default HTTP header carrying the OpenBase protection bypass secret.
const DefaultBypassHeader = "x-openbase-protection-bypass"

// ErrPrivateServiceNoExternalURL reports attempting external HTTP access against a private cluster-local service.
var ErrPrivateServiceNoExternalURL = errors.New("openbase: private service has no external URL")

// Service represents one deployed OpenBase service across any provider (k8s, gcp, vercel, synthetic, custom).
// When resolved via Env or Stack, it carries its owning Client and StackOutputs to execute requests, proxies, and port-forwards directly.
type Service struct {
	// Name is the logical service name.
	Name string `json:"name"`
	// Kind is the OpenBase service kind (k8s-service, gcp-cloud-run, vercel-webapp, synthetic-service, etc.).
	Kind string `json:"kind"`
	// Provider is the normalized provider prefix derived from Kind (k8s, gcp, vercel, synthetic, etc.).
	Provider string `json:"provider"`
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

	client  *Client
	outputs *StackOutputs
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

// RequestOptions configures an HTTP request created via (*Service).NewRequest.
type RequestOptions struct {
	// Method is the HTTP verb (defaults to GET).
	Method string
	// Headers lists optional extra HTTP headers formatted as "Key: Value".
	Headers []string
	// Body optionally supplies a request body string.
	Body string
	// Unauth omits automatic bypass/JWT auth headers and disables redirect following.
	Unauth bool
	// JWT optionally supplies a Bearer JWT overriding protectionBypassSecret.
	JWT string
	// GatewayAddr optionally overrides the TCP dial target (host:port) while preserving the Host header.
	GatewayAddr string
	// Timeout overrides the HTTP request timeout (defaults to 30s).
	Timeout time.Duration
}

// ServiceRequest represents a configured HTTP request against a Service ready to execute via Run.
type ServiceRequest struct {
	// Service is the target OpenBase Service.
	Service *Service
	// Path is the request path appended to the service URL (defaults to "/").
	Path string
	// Options holds the request configuration.
	Options RequestOptions
}

// ExtractServices extracts all deployed OpenBase services from m for env, sorted by name.
func ExtractServices(m Manifest, env string) []*Service {
	var out []*Service
	for name, res := range m.Resources {
		if !isServiceResource(res) {
			continue
		}
		vis := res.Attributes["visibility"]
		if vis == "" {
			vis = "public"
		}
		primaryURL := firstNonEmpty(res.Attributes["url"], res.Attributes["externalUrl"], res.Attributes["internalUrl"])
		out = append(out, &Service{
			Name:        name,
			Kind:        res.Kind,
			Provider:    ProviderFromKind(res.Kind),
			Visibility:  vis,
			Namespace:   res.Attributes["namespace"],
			GatewayAuth: resolveGatewayAuthLabel(vis, env, res.Attributes),
			URL:         primaryURL,
			ExternalURL: res.Attributes["externalUrl"],
			InternalURL: res.Attributes["internalUrl"],
			ClusterID:   res.Attributes["clusterId"],
		})
	}
	slices.SortFunc(out, func(a, b *Service) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// FindService locates a named service inside outputs.Manifest for env.
func FindService(outputs *StackOutputs, env, svcName string) (*Service, error) {
	for _, s := range ExtractServices(outputs.Manifest, env) {
		if s.Name == svcName {
			s.outputs = outputs
			return s, nil
		}
	}
	return nil, fmt.Errorf("%w: service %q in stack %q", ErrResourceNotFound, svcName, outputs.StackRef)
}

// ResolveServiceTargetURL resolves the full target URL and Host header for svc + reqPath + optional gatewayAddr.
func ResolveServiceTargetURL(svc *Service, reqPath, gatewayAddr string) (*url.URL, string, error) {
	base := firstNonEmpty(svc.ExternalURL, svc.URL)
	parsed, err := url.Parse(base)
	if err != nil || parsed.Host == "" {
		return nil, "", fmt.Errorf("invalid service URL %q for %q", base, svc.Name)
	}
	hostHeader := parsed.Host
	if reqPath != "" {
		if !strings.HasPrefix(reqPath, "/") {
			reqPath = "/" + reqPath
		}
		rel, err := url.Parse(reqPath)
		if err != nil {
			return nil, "", fmt.Errorf("invalid request path %q: %w", reqPath, err)
		}
		parsed = parsed.ResolveReference(rel)
	}
	if gatewayAddr != "" && !strings.HasPrefix(gatewayAddr, "https://") {
		parsed.Scheme = "http"
	}
	return parsed, hostHeader, nil
}

// ResolveAuth resolves Bearer JWT or protection bypass headers for calling or proxying this Service.
func (s *Service) ResolveAuth(ctx context.Context, flagJWT string) ServiceAuth {
	c := s.effectiveClient()
	if jwt := firstNonEmpty(flagJWT, c.Env("OPENBASE_JWT_TOKEN")); jwt != "" {
		return ServiceAuth{
			HeaderName:  "Authorization",
			HeaderValue: "Bearer " + jwt,
			Description: "Authorization: Bearer <jwt>",
		}
	}
	header := DefaultBypassHeader
	if envBypass := c.Env("OPENBASE_PROTECTION_BYPASS"); envBypass != "" {
		return ServiceAuth{HeaderName: header, HeaderValue: envBypass, Description: header}
	}
	if s.outputs != nil {
		if topSecret, ok := s.outputs.Raw["protectionBypassSecret"].(string); ok && topSecret != "" {
			return ServiceAuth{HeaderName: header, HeaderValue: topSecret, Description: header}
		}
	}
	cluster, err := c.Platform().ClusterByID(ctx, s.ClusterID)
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

// NewRequest constructs an HTTP ServiceRequest targeting path on this Service.
func (s *Service) NewRequest(path string, opts RequestOptions) *ServiceRequest {
	return &ServiceRequest{
		Service: s,
		Path:    firstNonEmpty(path, "/"),
		Options: opts,
	}
}

// Run executes the configured ServiceRequest using the owning Client's HTTPClient and Logger.
func (r *ServiceRequest) Run(ctx context.Context) (*http.Response, error) {
	s := r.Service
	if s.Visibility == "private" {
		return nil, fmt.Errorf("%w: %q is cluster-local; use proxy/port-forward instead", ErrPrivateServiceNoExternalURL, s.Name)
	}
	c := s.effectiveClient()
	gwAddr := firstNonEmpty(r.Options.GatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	targetURL, hostHeader, err := ResolveServiceTargetURL(s, firstNonEmpty(r.Path, "/"), gwAddr)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(firstNonEmpty(r.Options.Method, http.MethodGet))
	var body io.Reader
	if r.Options.Body != "" {
		body = strings.NewReader(r.Options.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL.String(), body)
	if err != nil {
		return nil, err
	}
	req.Host = hostHeader
	if !r.Options.Unauth {
		auth := s.ResolveAuth(ctx, r.Options.JWT)
		if auth.HeaderName != "" && auth.HeaderValue != "" {
			req.Header.Set(auth.HeaderName, auth.HeaderValue)
		}
	}
	if err := applyCustomHeaders(req.Header, r.Options.Headers); err != nil {
		return nil, err
	}
	if c.Logger != nil {
		c.Logger.Debug("openbase.service.request", "service", s.Name, "method", method, "url", targetURL.String(), "host", hostHeader, "unauth", r.Options.Unauth)
	}
	httpClient := c.BuildHTTPClient(gwAddr, !r.Options.Unauth, r.Options.Timeout)
	return httpClient.Do(req)
}

// NewReverseProxy builds a ReverseProxy injecting Gateway auth headers and Host rewriting for this Service.
func (s *Service) NewReverseProxy(ctx context.Context, gatewayAddr, flagJWT string) (*httputil.ReverseProxy, string, ServiceAuth, error) {
	c := s.effectiveClient()
	gwAddr := firstNonEmpty(gatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	targetURL, hostHeader, err := ResolveServiceTargetURL(s, "/", gwAddr)
	if err != nil {
		return nil, "", ServiceAuth{}, err
	}
	auth := s.ResolveAuth(ctx, flagJWT)
	httpClient := c.BuildHTTPClient(gwAddr, false, 0)
	proxy := &httputil.ReverseProxy{
		Transport: httpClient.Transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.Host = hostHeader
			if auth.HeaderName != "" && auth.HeaderValue != "" {
				pr.Out.Header.Set(auth.HeaderName, auth.HeaderValue)
			}
		},
	}
	return proxy, targetURL.Scheme + "://" + hostHeader, auth, nil
}

// Private helpers ------------------------------------------------------------

func (s *Service) effectiveClient() *Client {
	if s != nil && s.client != nil {
		return s.client
	}
	return NewClient(ClientConfig{})
}

func bindServices(c *Client, outputs *StackOutputs, env string) []*Service {
	svcs := ExtractServices(outputs.Manifest, env)
	for _, s := range svcs {
		s.client = c
		s.outputs = outputs
	}
	return svcs
}

func findBoundService(c *Client, outputs *StackOutputs, env, svcName string) (*Service, error) {
	for _, s := range bindServices(c, outputs, env) {
		if s.Name == svcName {
			return s, nil
		}
	}
	return nil, fmt.Errorf("%w: service %q in stack %q", ErrResourceNotFound, svcName, outputs.StackRef)
}

func isServiceResource(res ManifestResource) bool {
	switch res.Kind {
	case "openbase-service", "k8s-service", "gcp-cloud-run", "vercel-webapp", "vercel-web-app", "synthetic-service":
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

func applyCustomHeaders(dst http.Header, items []string) error {
	for _, raw := range items {
		k, v, ok := strings.Cut(raw, ":")
		if !ok || strings.TrimSpace(k) == "" {
			return fmt.Errorf("invalid header %q (expected 'Key: Value')", raw)
		}
		dst.Add(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	return nil
}
