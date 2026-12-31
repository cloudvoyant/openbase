// Package crds provides typed Pulumi Go wrappers for Kubernetes CRDs used by libs/components/openbase.
package crds

import (
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// CertificateArgs configures a cert-manager.io/v1 Certificate custom resource.
type CertificateArgs struct {
	// Name is the Kubernetes Certificate resource name.
	Name pulumi.StringInput
	// Namespace is the Kubernetes namespace hosting the Certificate and minted TLS Secret.
	Namespace string
	// Labels are Kubernetes labels attached to the Certificate metadata.
	Labels pulumi.StringMap
	// SecretName is the TLS Secret name populated by cert-manager.
	SecretName pulumi.StringInput
	// ClusterIssuer is the cert-manager ClusterIssuer name signing the certificate.
	ClusterIssuer string
	// DNSNames lists DNS SANs (exact or wildcard) covered by the Certificate.
	DNSNames pulumi.StringArrayInput
}

// NewCertificate creates a cert-manager.io/v1 Certificate resource.
func NewCertificate(
	ctx *pulumi.Context,
	logicalName string,
	args CertificateArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("cert-manager.io/v1"),
		Kind:       pulumi.String("Certificate"),
		Metadata: &metav1.ObjectMetaArgs{
			Name:      args.Name,
			Namespace: pulumi.String(args.Namespace),
			Labels:    args.Labels,
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"secretName": args.SecretName,
				"issuerRef":  map[string]any{"name": args.ClusterIssuer, "kind": "ClusterIssuer"},
				"dnsNames":   args.DNSNames,
			},
		},
	}, opts...)
}
