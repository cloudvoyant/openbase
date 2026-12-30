package crds

import (
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// EnvoyBackendArgs configures a gateway.envoyproxy.io/v1alpha1 Backend routing to an FQDN endpoint.
type EnvoyBackendArgs struct {
	// Name is the Envoy Backend resource name.
	Name string
	// Namespace is the Kubernetes namespace hosting the Backend.
	Namespace string
	// Labels are Kubernetes labels attached to the Backend metadata.
	Labels pulumi.StringMap
	// Hostname is the target cluster-local service FQDN.
	Hostname string
	// Port is the target service port.
	Port int
	// H2C enables HTTP/2 cleartext upstream protocol ("gateway.envoyproxy.io/h2c").
	H2C bool
}

// NewEnvoyBackend creates a gateway.envoyproxy.io/v1alpha1 Backend resource.
func NewEnvoyBackend(
	ctx *pulumi.Context,
	logicalName string,
	args EnvoyBackendArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	spec := map[string]any{
		"endpoints": []map[string]any{{"fqdn": map[string]any{"hostname": args.Hostname, "port": args.Port}}},
	}
	if args.H2C {
		spec["appProtocols"] = []string{"gateway.envoyproxy.io/h2c"}
	}
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion:  pulumi.String("gateway.envoyproxy.io/v1alpha1"),
		Kind:        pulumi.String("Backend"),
		Metadata:    &metav1.ObjectMetaArgs{Name: pulumi.String(args.Name), Namespace: pulumi.String(args.Namespace), Labels: args.Labels},
		OtherFields: kubernetes.UntypedArgs{"spec": spec},
	}, opts...)
}
