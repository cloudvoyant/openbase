package crds

import (
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/goutils"
)

// Public API -----------------------------------------------------------------

// BypassSecurityPolicyArgs configures an Envoy Gateway apiKeyAuth SecurityPolicy targeting an HTTPRoute section.
type BypassSecurityPolicyArgs struct {
	// Name, Namespace, RouteName identify the SecurityPolicy and target HTTPRoute.
	Name, Namespace, RouteName string
	// Labels are Kubernetes labels attached to the SecurityPolicy metadata.
	Labels pulumi.StringMap
	// SecretName is the Kubernetes Secret storing the bypass token.
	SecretName string
	// Header and DefaultHeader configure the HTTP header inspected by apiKeyAuth.
	Header        pulumi.StringOutput
	DefaultHeader string
}

// NewBypassSecurityPolicy creates an Envoy Gateway SecurityPolicy enforcing API-key bypass header auth.
func NewBypassSecurityPolicy(
	ctx *pulumi.Context,
	logicalName string,
	args BypassSecurityPolicyArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	spec := args.Header.ApplyT(func(hdr string) map[string]any {
		return map[string]any{
			"targetRefs": routeSectionTarget(args.RouteName, "bypass"),
			"apiKeyAuth": apiKeyAuthSpec(args.SecretName, hdr, args.DefaultHeader),
		}
	})
	return newSecurityPolicy(ctx, logicalName, args.Name, args.Namespace, args.Labels, spec, opts...)
}

// JWTSecurityPolicyArgs configures an Envoy Gateway JWT SecurityPolicy targeting an HTTPRoute section.
type JWTSecurityPolicyArgs struct {
	// Name, Namespace, RouteName identify the SecurityPolicy and target HTTPRoute.
	Name, Namespace, RouteName string
	// Labels are Kubernetes labels attached to the SecurityPolicy metadata.
	Labels pulumi.StringMap
	// IssuerURL, JWKSURI, Audiences configure remote JWKS Bearer token validation.
	IssuerURL, JWKSURI, Audiences pulumi.StringOutput
}

// NewJWTSecurityPolicy creates an Envoy Gateway SecurityPolicy enforcing Bearer JWT validation.
func NewJWTSecurityPolicy(
	ctx *pulumi.Context,
	logicalName string,
	args JWTSecurityPolicyArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	spec := pulumi.All(args.IssuerURL, args.JWKSURI, args.Audiences).ApplyT(func(vs []any) map[string]any {
		issuer, _ := vs[0].(string)
		jwksURI, _ := vs[1].(string)
		audCSV, _ := vs[2].(string)
		return map[string]any{
			"targetRefs": routeSectionTarget(args.RouteName, "jwt"),
			"jwt":        jwtProviderSpec(issuer, jwksURI, audCSV),
		}
	})
	return newSecurityPolicy(ctx, logicalName, args.Name, args.Namespace, args.Labels, spec, opts...)
}

// BrowserSecurityPolicyArgs configures an Envoy Gateway OIDC (or fail-closed apiKeyAuth/JWT) SecurityPolicy.
type BrowserSecurityPolicyArgs struct {
	// Name, Namespace, RouteName identify the SecurityPolicy and target HTTPRoute.
	Name, Namespace, RouteName string
	// Labels are Kubernetes labels attached to the SecurityPolicy metadata.
	Labels pulumi.StringMap
	// BypassSecretName and OIDCSecretName reference the Secrets backing apiKeyAuth and OIDC.
	BypassSecretName, OIDCSecretName string
	// DefaultBypassHeader is the fallback header name for apiKeyAuth.
	DefaultBypassHeader string
	// ExternalURL is used to derive the default /oauth2/callback redirect URL when OIDCRedirectURL is empty.
	ExternalURL pulumi.StringOutput
	// OIDCIssuerURL, OIDCClientID, OIDCRedirectURL, OIDCCookieDomain configure browser OIDC login.
	OIDCIssuerURL, OIDCClientID, OIDCRedirectURL, OIDCCookieDomain pulumi.StringOutput
	// BypassHeader, JWTIssuerURL, JWTJWKSURI, JWTAudiences configure fail-closed fallback auth when OIDC is unset.
	BypassHeader, JWTIssuerURL, JWTJWKSURI, JWTAudiences pulumi.StringOutput
}

// NewBrowserSecurityPolicy creates an Envoy Gateway SecurityPolicy enforcing OIDC or fail-closed fallback auth on the browser rule.
func NewBrowserSecurityPolicy(
	ctx *pulumi.Context,
	logicalName string,
	args BrowserSecurityPolicyArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	spec := pulumi.All(
		args.OIDCIssuerURL, args.OIDCClientID, args.OIDCRedirectURL, args.OIDCCookieDomain,
		args.BypassHeader, args.ExternalURL, args.JWTIssuerURL, args.JWTJWKSURI, args.JWTAudiences,
	).ApplyT(func(vs []any) map[string]any {
		issuer, _ := vs[0].(string)
		clientID, _ := vs[1].(string)
		redirectURL, _ := vs[2].(string)
		cookieDomain, _ := vs[3].(string)
		bypassHdr, _ := vs[4].(string)
		extURL, _ := vs[5].(string)
		jwtIssuer, _ := vs[6].(string)
		jwtJWKS, _ := vs[7].(string)
		jwtAuds, _ := vs[8].(string)
		out := map[string]any{"targetRefs": routeSectionTarget(args.RouteName, "browser")}
		if issuer != "" {
			oidcSpec := map[string]any{
				"provider":     map[string]any{"issuer": issuer},
				"clientID":     clientID,
				"clientSecret": map[string]any{"name": args.OIDCSecretName},
				"logoutPath":   "/oauth2/logout",
			}
			if custom := strings.TrimSpace(redirectURL); custom != "" {
				oidcSpec["redirectURL"] = custom
			} else if extURL != "" {
				oidcSpec["redirectURL"] = strings.TrimRight(extURL, "/") + "/oauth2/callback"
			}
			if domain := strings.TrimSpace(cookieDomain); domain != "" {
				oidcSpec["cookieDomain"] = domain
			}
			out["oidc"] = oidcSpec
			return out
		}
		if args.BypassSecretName != "" {
			out["apiKeyAuth"] = apiKeyAuthSpec(args.BypassSecretName, bypassHdr, args.DefaultBypassHeader)
			return out
		}
		out["jwt"] = jwtProviderSpec(jwtIssuer, jwtJWKS, jwtAuds)
		return out
	})
	return newSecurityPolicy(ctx, logicalName, args.Name, args.Namespace, args.Labels, spec, opts...)
}

// Private helpers ------------------------------------------------------------

func newSecurityPolicy(
	ctx *pulumi.Context,
	logicalName, name, ns string,
	labels pulumi.StringMap,
	spec pulumi.Output,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:        pulumi.String("SecurityPolicy"),
		Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(name), Namespace: pulumi.String(ns), Labels: labels},
		OtherFields: kubernetes.UntypedArgs{"spec": spec},
	}, opts...)
}

func routeSectionTarget(routeName, section string) []map[string]any {
	return []map[string]any{{"group": "gateway.networking.k8s.io", "kind": "HTTPRoute", "name": routeName, "sectionName": section}}
}

func apiKeyAuthSpec(secretName, header, defaultHeader string) map[string]any {
	return map[string]any{
		"credentialRefs": []map[string]any{{"group": "", "kind": "Secret", "name": secretName}},
		"extractFrom":    []map[string]any{{"headers": []string{goutils.DefaultString(header, defaultHeader)}}},
	}
}

func jwtProviderSpec(issuer, jwksURI, audCSV string) map[string]any {
	provider := map[string]any{"name": "openbase-jwt", "issuer": issuer, "remoteJWKS": map[string]any{"uri": jwksURI}}
	if auds := goutils.SplitCSV(audCSV); len(auds) > 0 {
		provider["audiences"] = auds
	}
	return map[string]any{"providers": []map[string]any{provider}}
}
