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

// ServiceEntry describes one deployed OpenBase service across any provider (k8s, gcp, vercel, synthetic, custom).
type ServiceEntry struct {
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

// ServiceRequestOptions configures an HTTP request sent via Backend.DoServiceRequest.
type ServiceRequestOptions struct {
	// Method is the HTTP verb (defaults to GET).
	Method string
	// Path is the request path appended to the service URL (defaults to "/").
	Path string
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
	slices.SortFunc(out, func(a, b ServiceEntry) int { return strings.Compare(a.Name, b.Name) })
	return out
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

// ResolveServiceTargetURL resolves the full target URL and Host header for svc + reqPath + optional gatewayAddr.
func ResolveServiceTargetURL(svc ServiceEntry, reqPath, gatewayAddr string) (*url.URL, string, error) {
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

// ResolveServiceAuth resolves Bearer JWT or protection bypass headers for calling or proxying svc.
func (c *Client) ResolveServiceAuth(ctx context.Context, outputs *StackOutputs, svc ServiceEntry, flagJWT string) ServiceAuth {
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
	if outputs != nil {
		if topSecret, ok := outputs.Raw["protectionBypassSecret"].(string); ok && topSecret != "" {
			return ServiceAuth{HeaderName: header, HeaderValue: topSecret, Description: header}
		}
	}
	cluster, err := c.Platform().ClusterByID(ctx, svc.ClusterID)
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

// DoServiceRequest executes an HTTP request against svc using Client's injected HTTPClient and Logger.
func (c *Client) DoServiceRequest(ctx context.Context, outputs *StackOutputs, svc ServiceEntry, opts ServiceRequestOptions) (*http.Response, error) {
	if svc.Visibility == "private" {
		return nil, fmt.Errorf("%w: %q is cluster-local; use proxy/port-forward instead", ErrPrivateServiceNoExternalURL, svc.Name)
	}
	gwAddr := firstNonEmpty(opts.GatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	targetURL, hostHeader, err := ResolveServiceTargetURL(svc, firstNonEmpty(opts.Path, "/"), gwAddr)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(firstNonEmpty(opts.Method, http.MethodGet))
	var body io.Reader
	if opts.Body != "" {
		body = strings.NewReader(opts.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL.String(), body)
	if err != nil {
		return nil, err
	}
	req.Host = hostHeader
	if !opts.Unauth {
		auth := c.ResolveServiceAuth(ctx, outputs, svc, opts.JWT)
		if auth.HeaderName != "" && auth.HeaderValue != "" {
			req.Header.Set(auth.HeaderName, auth.HeaderValue)
		}
	}
	if err := applyCustomHeaders(req.Header, opts.Headers); err != nil {
		return nil, err
	}
	if c.Logger != nil {
		c.Logger.Debug("openbase.service.request", "service", svc.Name, "method", method, "url", targetURL.String(), "host", hostHeader, "unauth", opts.Unauth)
	}
	client := c.BuildHTTPClient(gwAddr, !opts.Unauth, opts.Timeout)
	return client.Do(req)
}

// NewServiceReverseProxy builds a ReverseProxy injecting Gateway auth headers and Host rewriting for svc.
func (c *Client) NewServiceReverseProxy(ctx context.Context, outputs *StackOutputs, svc ServiceEntry, gatewayAddr, flagJWT string) (*httputil.ReverseProxy, string, ServiceAuth, error) {
	gwAddr := firstNonEmpty(gatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	targetURL, hostHeader, err := ResolveServiceTargetURL(svc, "/", gwAddr)
	if err != nil {
		return nil, "", ServiceAuth{}, err
	}
	auth := c.ResolveServiceAuth(ctx, outputs, svc, flagJWT)
	client := c.BuildHTTPClient(gwAddr, false, 0)
	proxy := &httputil.ReverseProxy{
		Transport: client.Transport,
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

func isServiceResource(res ManifestResource) bool {
	switch res.Kind {
	case "k8s-service", "gcp-cloud-run", "vercel-webapp", "vercel-web-app", "synthetic-service":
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
