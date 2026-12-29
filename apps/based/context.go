package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

// BasedContext holds shared CLI flags, the core OpenBase client, and HTTP transport factories.
type BasedContext struct {
	// Client is the CLI-independent OpenBase backend and manifest client.
	Client *openbase.Client
	// HTTPClient builds an *http.Client with optional gateway address override and redirect policy.
	HTTPClient func(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client
}

// NewDefaultBasedContext returns a production BasedContext backed by OS processes and stdlib HTTP.
func NewDefaultBasedContext() *BasedContext {
	return &BasedContext{
		Client:     openbase.NewClient("", "", ""),
		HTTPClient: defaultHTTPClient,
	}
}

// Private helpers ------------------------------------------------------------

func (b *BasedContext) client() *openbase.Client {
	if b != nil && b.Client != nil {
		return b.Client
	}
	return openbase.NewClient("", "", "")
}

func (b *BasedContext) httpClient(gatewayAddr string, followRedirects bool, timeout time.Duration) *http.Client {
	if b != nil && b.HTTPClient != nil {
		return b.HTTPClient(gatewayAddr, followRedirects, timeout)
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
	client := &http.Client{Transport: transport, Timeout: timeout}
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

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
