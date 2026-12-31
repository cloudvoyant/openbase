package crds

import (
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// ExtraTLSListener describes an additional SNI HTTPS listener attached to a Gateway for a vanity domain.
type ExtraTLSListener struct {
	// Domain is the exact or wildcard vanity hostname (such as "difflab.io" or "*.difflab.io").
	Domain string
	// Slug is the DNS-safe suffix used to build a unique Gateway listener name.
	Slug string
	// SecretName optionally overrides the TLS Secret name for this listener (defaults to GatewayArgs.TLSSecretName).
	SecretName string
}

// GatewayArgs configures a gateway.networking.k8s.io/v1 Gateway custom resource.
type GatewayArgs struct {
	// Name is the Kubernetes Gateway resource name.
	Name string
	// Namespace is the Kubernetes namespace hosting the Gateway.
	Namespace string
	// Labels are Kubernetes labels attached to the Gateway metadata.
	Labels pulumi.StringMap
	// GatewayClassName selects the GatewayClass controller (such as "eg").
	GatewayClassName string
	// BaseDomain is the wildcard base domain attached to the primary HTTPS listener.
	BaseDomain pulumi.StringOutput
	// TLSSecretName is the TLS Secret name terminating HTTPS on the primary listener.
	TLSSecretName pulumi.StringOutput
	// ExtraListeners lists optional vanity-domain SNI HTTPS listeners added on port 443.
	ExtraListeners []ExtraTLSListener
}

// NewGateway creates a gateway.networking.k8s.io/v1 Gateway resource with an unrestricted HTTP listener and optional SNI HTTPS listeners.
func NewGateway(
	ctx *pulumi.Context,
	logicalName string,
	args GatewayArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	listeners := pulumi.All(args.BaseDomain, args.TLSSecretName).ApplyT(func(vs []any) []map[string]any {
		domain, _ := vs[0].(string)
		tlsSecret, _ := vs[1].(string)
		allowed := map[string]any{"namespaces": map[string]any{"from": "All"}}
		// Keep port 80 unrestricted by hostname so both *.<BaseDomain> and vanity HTTPRoutes attach cleanly.
		out := []map[string]any{
			{"name": "http", "protocol": "HTTP", "port": 80, "allowedRoutes": allowed},
		}
		if tlsSecret != "" {
			httpsListener := map[string]any{
				"name": "https", "protocol": "HTTPS", "port": 443, "allowedRoutes": allowed,
				"tls": map[string]any{"mode": "Terminate", "certificateRefs": []map[string]any{{"kind": "Secret", "name": tlsSecret}}},
			}
			if domain != "" {
				httpsListener["hostname"] = "*." + domain
			}
			out = append(out, httpsListener)
		}
		for _, ed := range args.ExtraListeners {
			sec := ed.SecretName
			if sec == "" {
				sec = tlsSecret
			}
			if sec == "" {
				continue
			}
			out = append(out, map[string]any{
				"name": "https-" + ed.Slug, "protocol": "HTTPS", "port": 443, "hostname": ed.Domain, "allowedRoutes": allowed,
				"tls": map[string]any{"mode": "Terminate", "certificateRefs": []map[string]any{{"kind": "Secret", "name": sec}}},
			})
		}
		return out
	})
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("gateway.networking.k8s.io/v1"),
		Kind:       pulumi.String("Gateway"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      pulumi.String(args.Name),
			Namespace: pulumi.String(args.Namespace),
			Labels:    args.Labels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"gatewayClassName": args.GatewayClassName,
				"listeners":        listeners,
			},
		},
	}, opts...)
}
