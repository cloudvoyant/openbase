package crds

import (
	"fmt"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils"
	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// HTTPRouteArgs configures a gateway.networking.k8s.io/v1 HTTPRoute with ordered OpenBase auth rules.
type HTTPRouteArgs struct {
	// Name is the HTTPRoute resource name.
	Name string
	// Namespace is the Kubernetes namespace hosting the HTTPRoute.
	Namespace string
	// Labels are Kubernetes labels attached to the HTTPRoute metadata.
	Labels pulumi.StringMap
	// GatewayName and GatewayNamespace identify the parent Gateway API Gateway.
	GatewayName, GatewayNamespace pulumi.StringOutput
	// PrimaryHostname is the resolved primary external hostname.
	PrimaryHostname pulumi.StringOutput
	// ExtraHostnames lists optional additional vanity hostnames attached to the same HTTPRoute.
	ExtraHostnames []string
	// ServiceName is the Kubernetes v1 Service name used when KnativeBackendName is empty.
	ServiceName string
	// KnativeBackendName and KnativeRewriteHost target an Envoy Backend with Host header URLRewrite for Knative.
	KnativeBackendName, KnativeRewriteHost string
	// AuthActive enables ordered PublicPaths / bypass / jwt / browser HTTPRoute rule splitting.
	AuthActive bool
	// NeedsBrowserRule adds the browser catch-all rule when OIDC or remote-cluster auth is active.
	NeedsBrowserRule bool
	// DefaultBypassHeader is the fallback header name when BypassHeader is empty.
	DefaultBypassHeader string
	// BypassHeader, BypassSecret, JWTIssuerURL, PublicPaths drive ordered auth rule emission.
	BypassHeader, BypassSecret, JWTIssuerURL, PublicPaths pulumi.StringOutput
}

// NewHTTPRoute creates a gateway.networking.k8s.io/v1 HTTPRoute resource.
func NewHTTPRoute(
	ctx *pulumi.Context,
	logicalName string,
	args HTTPRouteArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	rules := buildHTTPRouteRules(args)
	spec := pulumi.All(args.GatewayName, args.GatewayNamespace, args.PrimaryHostname, rules).ApplyT(func(vs []any) map[string]any {
		gw, _ := vs[0].(string)
		ns, _ := vs[1].(string)
		h, _ := vs[2].(string)
		out := map[string]any{
			"parentRefs": []map[string]any{{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": gw, "namespace": ns}},
			"rules":      vs[3],
		}
		if hosts := collectHostnames(h, args.ExtraHostnames); len(hosts) > 0 {
			out["hostnames"] = hosts
		}
		return out
	})
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion:  pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:        pulumi.String("HTTPRoute"),
		Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(args.Name), Namespace: pulumi.String(args.Namespace), Labels: args.Labels},
		OtherFields: kubernetes.UntypedArgs{"spec": spec},
	}, opts...)
}

// Private helpers ------------------------------------------------------------

type routeBackend struct {
	refs, filters []map[string]any
}

func collectHostnames(primary string, extra []string) []string {
	var hosts []string
	seen := map[string]bool{}
	add := func(raw string) {
		if norm := core.NormalizeDomain(raw); norm != "" && !seen[norm] {
			seen[norm] = true
			hosts = append(hosts, norm)
		}
	}
	add(primary)
	for _, h := range extra {
		add(h)
	}
	return hosts
}

func buildHTTPRouteRules(args HTTPRouteArgs) pulumi.Output {
	backend := routeBackend{refs: []map[string]any{{"name": args.ServiceName, "port": 80}}}
	if args.KnativeBackendName != "" {
		backend = routeBackend{
			refs:    []map[string]any{{"group": "gateway.envoyproxy.io", "kind": "Backend", "name": args.KnativeBackendName}},
			filters: []map[string]any{{"type": "URLRewrite", "urlRewrite": map[string]any{"hostname": args.KnativeRewriteHost}}},
		}
	}
	if !args.AuthActive {
		return pulumi.ToOutput([]map[string]any{
			newHTTPRouteRule("default", []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}, backend),
		})
	}
	hasBypassOut := pulumix.Unsecret(args.BypassSecret).ApplyT(func(s string) bool {
		return strings.TrimSpace(s) != ""
	}).(pulumi.BoolOutput)
	return pulumi.All(args.BypassHeader, hasBypassOut, args.JWTIssuerURL, args.PublicPaths).ApplyT(func(vs []any) []map[string]any {
		header, _ := vs[0].(string)
		hasBypass, _ := vs[1].(bool)
		jwtIssuer, _ := vs[2].(string)
		pubPathsCSV, _ := vs[3].(string)
		return assembleAuthRules(backend, header, args.DefaultBypassHeader, hasBypass, jwtIssuer != "", args.NeedsBrowserRule, goutils.SplitCSV(pubPathsCSV))
	})
}

func assembleAuthRules(backend routeBackend, header, defaultHeader string, hasBypass, hasJWT, needsBrowser bool, pubPaths []string) []map[string]any {
	var rules []map[string]any
	for i, p := range pubPaths {
		rules = append(rules, newHTTPRouteRule(fmt.Sprintf("public-%d", i), []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": p}}}, backend))
	}
	catchAll := []map[string]any{{"path": map[string]any{"type": "PathPrefix", "value": "/"}}}
	if !needsBrowser && hasBypass && !hasJWT {
		return append(rules, newHTTPRouteRule("bypass", catchAll, backend))
	}
	if hasBypass {
		rules = append(rules, newHTTPRouteRule("bypass", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": goutils.OrDefault(header, defaultHeader), "value": ".+"}},
		}}, backend))
	}
	if !needsBrowser {
		return append(rules, newHTTPRouteRule("jwt", catchAll, backend))
	}
	if hasJWT {
		rules = append(rules, newHTTPRouteRule("jwt", []map[string]any{{
			"path":    map[string]any{"type": "PathPrefix", "value": "/"},
			"headers": []map[string]any{{"type": "RegularExpression", "name": "Authorization", "value": "^Bearer .+$"}},
		}}, backend))
	}
	return append(rules, newHTTPRouteRule("browser", catchAll, backend))
}

func newHTTPRouteRule(ruleName string, matches []map[string]any, backend routeBackend) map[string]any {
	rule := map[string]any{"name": ruleName, "matches": matches, "backendRefs": backend.refs}
	if len(backend.filters) > 0 {
		rule["filters"] = backend.filters
	}
	return rule
}
