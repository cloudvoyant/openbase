package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Private helpers ------------------------------------------------------------

type serviceScopeFlags struct {
	project string
	env     string
	stack   string
}

type serviceCurlFlags struct {
	serviceScopeFlags
	unauth      bool
	method      string
	headers     []string
	data        string
	jwt         string
	gatewayAddr string
	include     bool
	timeout     time.Duration
}

type serviceProxyFlags struct {
	serviceScopeFlags
	port        int
	bind        string
	targetPort  int
	gatewayAddr string
	kubeconfig  string
	jwt         string
}

func newServiceCommand(bctx *BasedContext) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "service",
		Aliases: []string{"svc"},
		Short:   "Inspect, curl, and proxy OpenBase services across environments",
	}
	cmd.AddCommand(
		newServiceListCommand(bctx),
		newServiceCurlCommand(bctx),
		newServiceProxyCommand(bctx),
	)
	return cmd
}

func addServiceScopeFlags(cmd *cobra.Command, f *serviceScopeFlags) {
	cmd.Flags().StringVarP(&f.project, "project", "p", "", "OpenBase project name (inferred from repo if omitted)")
	cmd.Flags().StringVarP(&f.env, "env", "e", "", "Target stack environment (dev, stage, prod, preview-*)")
	cmd.Flags().StringVar(&f.stack, "stack", "", "Explicit Pulumi stack coordinate (<org>/<project>/<stack>)")
}

func newServiceListCommand(bctx *BasedContext) *cobra.Command {
	var scope serviceScopeFlags
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "ls",
		Aliases: []string{"list"},
		Short:   "List deployed services with visibility, namespace, Gateway auth status, and URL",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c := bctx.client()
			stackRef, _, env, err := c.ResolveStackCoordinate(cmd.Context(), scope.project, scope.env, scope.stack)
			if err != nil {
				return err
			}
			outputs, err := c.ReadStackOutputs(cmd.Context(), stackRef)
			if err != nil {
				return err
			}
			services := openbase.ExtractServices(outputs.Manifest, env)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), services)
			}
			return renderServicesTable(cmd.OutOrStdout(), services)
		},
	}
	addServiceScopeFlags(cmd, &scope)
	cmd.Flags().BoolVar(&asJSON, "json", false, "Output service list as JSON")
	return cmd
}

func newServiceCurlCommand(bctx *BasedContext) *cobra.Command {
	var f serviceCurlFlags
	cmd := &cobra.Command{
		Use:   "curl <service> [path]",
		Short: "Send an authenticated (or --unauth) HTTP request to an OpenBase service",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := "/"
			if len(args) == 2 {
				path = args[1]
			}
			return runServiceCurl(cmd, bctx, args[0], path, f)
		},
	}
	addServiceScopeFlags(cmd, &f.serviceScopeFlags)
	cmd.Flags().BoolVar(&f.unauth, "unauth", false, "Omit bypass/JWT headers and stop on redirects to verify Gateway auth blocking")
	cmd.Flags().StringVarP(&f.method, "method", "X", http.MethodGet, "HTTP request method")
	cmd.Flags().StringArrayVarP(&f.headers, "header", "H", nil, "Additional HTTP header (Key: Value)")
	cmd.Flags().StringVarP(&f.data, "data", "d", "", "Optional HTTP request body")
	cmd.Flags().StringVar(&f.jwt, "jwt", "", "Bearer JWT token (overrides protection bypass secret)")
	cmd.Flags().StringVar(&f.gatewayAddr, "gateway-addr", "", "Optional Envoy Gateway address override (host:port) for port-forwarded clusters")
	cmd.Flags().BoolVarP(&f.include, "include", "i", false, "Include all response headers in output")
	cmd.Flags().DurationVar(&f.timeout, "timeout", 30*time.Second, "HTTP request timeout")
	return cmd
}

func newServiceProxyCommand(bctx *BasedContext) *cobra.Command {
	var f serviceProxyFlags
	cmd := &cobra.Command{
		Use:   "proxy <service>",
		Short: "Expose a private, internal, or preview-protected service on localhost",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runServiceProxy(cmd, bctx, args[0], f)
		},
	}
	addServiceScopeFlags(cmd, &f.serviceScopeFlags)
	cmd.Flags().IntVar(&f.port, "port", 8080, "Local listening port")
	cmd.Flags().StringVar(&f.bind, "bind", "127.0.0.1", "Local bind address")
	cmd.Flags().IntVar(&f.targetPort, "target-port", 80, "Target Kubernetes Service port for private port-forward")
	cmd.Flags().StringVar(&f.gatewayAddr, "gateway-addr", "", "Optional Envoy Gateway address override (host:port) for port-forwarded clusters")
	cmd.Flags().StringVar(&f.kubeconfig, "kubeconfig", "", "Explicit kubeconfig path for private service port-forward")
	cmd.Flags().StringVar(&f.jwt, "jwt", "", "Bearer JWT token (overrides protection bypass secret)")
	return cmd
}

func renderServicesTable(w io.Writer, services []openbase.ServiceEntry) error {
	if len(services) == 0 {
		_, err := fmt.Fprintln(w, "No OpenBase services found in stack.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "SERVICE\tVISIBILITY\tNAMESPACE\tGATEWAY AUTH\tURL"); err != nil {
		return err
	}
	for _, s := range services {
		ns := s.Namespace
		if ns == "" {
			ns = "-"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, s.Visibility, ns, s.GatewayAuth, s.URL); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func runServiceCurl(cmd *cobra.Command, bctx *BasedContext, svcName, reqPath string, f serviceCurlFlags) error {
	c := bctx.client()
	stackRef, _, env, err := c.ResolveStackCoordinate(cmd.Context(), f.project, f.env, f.stack)
	if err != nil {
		return err
	}
	outputs, err := c.ReadStackOutputs(cmd.Context(), stackRef)
	if err != nil {
		return err
	}
	svc, err := openbase.FindService(outputs, env, svcName)
	if err != nil {
		return err
	}
	if svc.Visibility == "private" {
		return fmt.Errorf("%w: %q is cluster-local; run 'based service proxy %s' instead", openbase.ErrPrivateServiceNoExternalURL, svc.Name, svc.Name)
	}
	gwAddr := firstNonEmpty(f.gatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	req, err := buildServiceHTTPRequest(cmd.Context(), c, outputs, svc, reqPath, f, gwAddr)
	if err != nil {
		return err
	}
	client := bctx.httpClient(gwAddr, !f.unauth, f.timeout)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request %s failed: %w", req.URL.String(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	return writeCurlResponse(cmd.OutOrStdout(), resp, f.include)
}

func buildServiceHTTPRequest(
	ctx context.Context,
	c *openbase.Client,
	outputs *openbase.StackOutputs,
	svc openbase.ServiceEntry,
	reqPath string,
	f serviceCurlFlags,
	gwAddr string,
) (*http.Request, error) {
	targetURL, hostHeader, err := resolveServiceTargetURL(svc, reqPath, gwAddr)
	if err != nil {
		return nil, err
	}
	var body io.Reader
	if f.data != "" {
		body = strings.NewReader(f.data)
	}
	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(f.method), targetURL.String(), body)
	if err != nil {
		return nil, err
	}
	req.Host = hostHeader
	if !f.unauth {
		auth := c.ResolveServiceAuth(ctx, outputs, svc, f.jwt)
		if auth.HeaderName != "" && auth.HeaderValue != "" {
			req.Header.Set(auth.HeaderName, auth.HeaderValue)
		}
	}
	if err := applyCustomHeaders(req.Header, f.headers); err != nil {
		return nil, err
	}
	return req, nil
}

func resolveServiceTargetURL(svc openbase.ServiceEntry, reqPath, gwAddr string) (*url.URL, string, error) {
	base := svc.ExternalURL
	if base == "" {
		base = svc.URL
	}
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
	if gwAddr != "" && !strings.HasPrefix(gwAddr, "https://") {
		parsed.Scheme = "http"
	}
	return parsed, hostHeader, nil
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

func writeCurlResponse(w io.Writer, resp *http.Response, includeAll bool) error {
	if _, err := fmt.Fprintf(w, "%s %s\n", resp.Proto, resp.Status); err != nil {
		return err
	}
	if err := writeCurlHeaders(w, resp, includeAll); err != nil {
		return err
	}
	return writeCurlBody(w, resp.Body)
}

func writeCurlHeaders(w io.Writer, resp *http.Response, includeAll bool) error {
	if includeAll {
		if err := writeSortedHeaders(w, resp.Header); err != nil {
			return err
		}
		_, err := fmt.Fprintln(w)
		return err
	}
	if loc := resp.Header.Get("Location"); loc != "" && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_, err := fmt.Fprintf(w, "location: %s\n", loc)
		return err
	}
	return nil
}

func writeCurlBody(w io.Writer, bodyReader io.Reader) error {
	body, err := io.ReadAll(bodyReader)
	if err != nil || len(body) == 0 {
		return err
	}
	if _, err := w.Write(body); err != nil {
		return err
	}
	if body[len(body)-1] != '\n' {
		_, err := fmt.Fprintln(w)
		return err
	}
	return nil
}

func writeSortedHeaders(w io.Writer, hdr http.Header) error {
	keys := make([]string, 0, len(hdr))
	for k := range hdr {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		for _, v := range hdr.Values(k) {
			if _, err := fmt.Fprintf(w, "%s: %s\n", strings.ToLower(k), v); err != nil {
				return err
			}
		}
	}
	return nil
}

func runServiceProxy(cmd *cobra.Command, bctx *BasedContext, svcName string, f serviceProxyFlags) error {
	c := bctx.client()
	stackRef, _, env, err := c.ResolveStackCoordinate(cmd.Context(), f.project, f.env, f.stack)
	if err != nil {
		return err
	}
	outputs, err := c.ReadStackOutputs(cmd.Context(), stackRef)
	if err != nil {
		return err
	}
	svc, err := openbase.FindService(outputs, env, svcName)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if svc.Visibility == "private" {
		return runPrivatePortForward(ctx, cmd, c, svc, f)
	}
	return runBypassReverseProxy(ctx, cmd, bctx, outputs, svc, f)
}

func runPrivatePortForward(ctx context.Context, cmd *cobra.Command, c *openbase.Client, svc openbase.ServiceEntry, f serviceProxyFlags) error {
	if svc.Namespace == "" {
		return fmt.Errorf("private service %q has no namespace attribute in openbaseManifest", svc.Name)
	}
	kcPath, cleanup, err := resolveKubeconfigFile(ctx, c, f.kubeconfig, svc.ClusterID)
	if err != nil {
		return err
	}
	defer cleanup()
	k8sSvc := resolvePrivateK8sServiceName(ctx, c, kcPath, svc.Namespace, svc.Name)
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forwarding private service %s (ns=%s, svc=%s) -> http://%s:%d\n",
		svc.Name, svc.Namespace, k8sSvc, f.bind, f.port)
	args := buildKubectlArgs(kcPath, "port-forward", "--address", f.bind, "-n", svc.Namespace,
		"svc/"+k8sSvc, fmt.Sprintf("%d:%d", f.port, f.targetPort))
	err = c.RunnerOrDefault().RunStreaming(ctx, osx.ExecSpec{
		Name:   "kubectl",
		Args:   args,
		Stdout: cmd.OutOrStdout(),
		Stderr: cmd.ErrOrStderr(),
	})
	if err != nil && ctx.Err() != nil {
		return nil
	}
	return err
}

func resolvePrivateK8sServiceName(ctx context.Context, c *openbase.Client, kcPath, namespace, svcName string) string {
	direct := svcName + "-direct"
	args := buildKubectlArgs(kcPath, "get", "svc", direct, "-n", namespace, "-o", "name")
	if _, err := c.RunnerOrDefault().Run(ctx, osx.ExecSpec{Name: "kubectl", Args: args}); err == nil {
		return direct
	}
	return svcName
}

func runBypassReverseProxy(ctx context.Context, cmd *cobra.Command, bctx *BasedContext, outputs *openbase.StackOutputs, svc openbase.ServiceEntry, f serviceProxyFlags) error {
	c := bctx.client()
	gwAddr := firstNonEmpty(f.gatewayAddr, c.Env("OPENBASE_GATEWAY_ADDR"))
	targetURL, hostHeader, err := resolveServiceTargetURL(svc, "/", gwAddr)
	if err != nil {
		return err
	}
	auth := c.ResolveServiceAuth(ctx, outputs, svc, f.jwt)
	proxy := buildServiceReverseProxy(bctx, targetURL, hostHeader, auth, gwAddr)
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", f.bind, f.port))
	if err != nil {
		return fmt.Errorf("listen on %s:%d: %w", f.bind, f.port, err)
	}
	authLabel := firstNonEmpty(auth.Description, "none")
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Proxying %s (%s) -> http://%s (upstream: %s, auth: %s)\n",
		svc.Name, svc.Visibility, ln.Addr().String(), targetURL.Scheme+"://"+hostHeader, authLabel)
	srv := &http.Server{Handler: proxy, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func buildServiceReverseProxy(bctx *BasedContext, targetURL *url.URL, hostHeader string, auth openbase.ServiceAuth, gwAddr string) *httputil.ReverseProxy {
	client := bctx.httpClient(gwAddr, false, 0)
	return &httputil.ReverseProxy{
		Transport: client.Transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(targetURL)
			pr.Out.Host = hostHeader
			if auth.HeaderName != "" && auth.HeaderValue != "" {
				pr.Out.Header.Set(auth.HeaderName, auth.HeaderValue)
			}
		},
	}
}

func resolveKubeconfigFile(ctx context.Context, c *openbase.Client, explicitPath, clusterID string) (string, func(), error) {
	noop := func() {}
	if p := strings.TrimSpace(explicitPath); p != "" {
		return p, noop, nil
	}
	if p := strings.TrimSpace(c.Env("KUBECONFIG")); p != "" {
		return p, noop, nil
	}
	cluster, err := c.ResolvePlatformCluster(ctx, "", clusterID)
	if err == nil && cluster != nil && strings.TrimSpace(cluster.Attributes["kubeconfig"]) != "" {
		return osx.WriteTempFile("based-kubeconfig-*.yaml", cluster.Attributes["kubeconfig"], 0o600)
	}
	return "", noop, nil
}

func buildKubectlArgs(kcPath string, rest ...string) []string {
	if kcPath == "" {
		return rest
	}
	return append([]string{"--kubeconfig", kcPath}, rest...)
}
