package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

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
			services, err := resolveServices(cmd.Context(), bctx.client(), scope)
			if err != nil {
				return err
			}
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

func renderServicesTable(w io.Writer, services []*openbase.Service) error {
	if len(services) == 0 {
		_, err := fmt.Fprintln(w, "No OpenBase services found in stack.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "SERVICE\tVISIBILITY\tNAMESPACE\tGATEWAY AUTH\tURL"); err != nil {
		return err
	}
	for _, s := range services {
		ns := firstNonEmpty(s.Namespace, "-")
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.Name, s.Visibility, ns, s.GatewayAuth, s.URL); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func resolveServices(ctx context.Context, c *openbase.Client, scope serviceScopeFlags) ([]*openbase.Service, error) {
	if s := strings.TrimSpace(scope.stack); s != "" {
		return c.Stack(s).Services(ctx)
	}
	proj, err := resolveProjectHandle(c, scope.project)
	if err != nil {
		return nil, err
	}
	envHandle, err := proj.ResolveEnv(ctx, scope.env)
	if err != nil {
		return nil, err
	}
	return envHandle.Services(ctx)
}

func resolveService(ctx context.Context, c *openbase.Client, scope serviceScopeFlags, svcName string) (*openbase.Service, error) {
	if s := strings.TrimSpace(scope.stack); s != "" {
		return c.Stack(s).Service(ctx, svcName)
	}
	proj, err := resolveProjectHandle(c, scope.project)
	if err != nil {
		return nil, err
	}
	envHandle, err := proj.ResolveEnv(ctx, scope.env)
	if err != nil {
		return nil, err
	}
	return envHandle.Service(ctx, svcName)
}

func runServiceCurl(cmd *cobra.Command, bctx *BasedContext, svcName, reqPath string, f serviceCurlFlags) error {
	svc, err := resolveService(cmd.Context(), bctx.client(), f.serviceScopeFlags, svcName)
	if err != nil {
		return err
	}
	resp, err := svc.NewRequest(reqPath, openbase.RequestOptions{
		Method:      f.method,
		Headers:     f.headers,
		Body:        f.data,
		Unauth:      f.unauth,
		JWT:         f.jwt,
		GatewayAddr: f.gatewayAddr,
		Timeout:     f.timeout,
	}).Run(cmd.Context())
	if err != nil {
		if errors.Is(err, openbase.ErrPrivateServiceNoExternalURL) {
			return fmt.Errorf("%w: %q is cluster-local; run 'based service proxy %s' instead", openbase.ErrPrivateServiceNoExternalURL, svc.Name, svc.Name)
		}
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	return writeCurlResponse(cmd.OutOrStdout(), resp, f.include)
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
	svc, err := resolveService(cmd.Context(), bctx.client(), f.serviceScopeFlags, svcName)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if svc.Visibility == "private" {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Forwarding private service %s (ns=%s) -> http://%s:%d\n",
			svc.Name, svc.Namespace, f.bind, f.port)
		_, err := svc.PortForward(ctx, f.kubeconfig, f.bind, f.port, f.targetPort, cmd.OutOrStdout(), cmd.ErrOrStderr())
		return err
	}
	return runBypassReverseProxy(ctx, cmd, svc, f)
}

func runBypassReverseProxy(ctx context.Context, cmd *cobra.Command, svc *openbase.Service, f serviceProxyFlags) error {
	proxy, upstream, auth, err := svc.NewReverseProxy(ctx, f.gatewayAddr, f.jwt)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", f.bind, f.port))
	if err != nil {
		return fmt.Errorf("listen on %s:%d: %w", f.bind, f.port, err)
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Proxying %s (%s) -> http://%s (upstream: %s, auth: %s)\n",
		svc.Name, svc.Visibility, ln.Addr().String(), upstream, firstNonEmpty(auth.Description, "none"))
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
