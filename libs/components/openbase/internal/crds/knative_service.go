package crds

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

// KnativeServiceArgs configures a cluster-local serving.knative.dev/v1 Service custom resource.
type KnativeServiceArgs struct {
	// Name is the Knative Service resource name.
	Name string
	// Namespace is the Kubernetes namespace hosting the Knative Service.
	Namespace string
	// Labels are canonical OpenBase labels stamped onto both the ksvc and pod template metadata.
	Labels pulumi.StringMap
	// Image is the OCI container image reference.
	Image pulumi.StringInput
	// Command optionally overrides the container entrypoint.
	Command []string
	// ContainerArgs optionally overrides container command arguments.
	ContainerArgs []string
	// Port is the container listening port.
	Port int
	// H2C enables HTTP/2 cleartext ("h2c") container port naming instead of "http1".
	H2C bool
	// ServiceAccountName is the Kubernetes ServiceAccount assigned to pods.
	ServiceAccountName pulumi.StringOutput
	// Env sets plain environment variables on the container.
	Env map[string]pulumi.StringOutput
	// EnvSecretName optionally mounts an Opaque Secret via envFrom.
	EnvSecretName string
	// CPURequest, MemoryRequest, CPULimit, MemoryLimit set container resource requests and limits.
	CPURequest, MemoryRequest, CPULimit, MemoryLimit pulumi.StringOutput
	// ReadyPath and HealthPath optionally set HTTP readiness and liveness probe paths (empty omits HTTP probes).
	ReadyPath, HealthPath string
	// MinScale, MaxScale, IdleDownSecs, TimeoutSecs configure Knative scaling and revision request timeout/drain.
	MinScale, MaxScale, IdleDownSecs, TimeoutSecs int
}

// NewKnativeService creates a cluster-local serving.knative.dev/v1 Service resource.
func NewKnativeService(
	ctx *pulumi.Context,
	logicalName string,
	args KnativeServiceArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	ksvcLabels := maps.Clone(args.Labels)
	// Always mark ksvc cluster-local so OpenBase's HTTPRoute + Envoy SecurityPolicy owns external Gateway routing cleanly.
	ksvcLabels["networking.knative.dev/visibility"] = pulumi.String("cluster-local")

	podAnnotations := map[string]string{
		"autoscaling.knative.dev/min-scale": strconv.Itoa(args.MinScale),
		"autoscaling.knative.dev/max-scale": strconv.Itoa(args.MaxScale),
	}
	if args.MinScale == 0 {
		podAnnotations["autoscaling.knative.dev/scale-to-zero-pod-retention-period"] = fmt.Sprintf("%ds", args.IdleDownSecs)
	}
	podSpec := map[string]any{
		"serviceAccountName": args.ServiceAccountName,
		"timeoutSeconds":     args.TimeoutSecs,
		"containers":         []any{buildKnativeContainer(args)},
	}
	// Note: serving.knative.dev/v1 Service CRD rejects podSpec.terminationGracePeriodSeconds in Kubernetes API schema validation;
	// Knative manages graceful drain via timeoutSeconds instead.
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("serving.knative.dev/v1"),
		Kind:       pulumi.String("Service"),
		Metadata:   &metav1.ObjectMetaArgs{Name: pulumi.String(args.Name), Namespace: pulumi.String(args.Namespace), Labels: ksvcLabels},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"template": map[string]any{
					"metadata": map[string]any{"labels": args.Labels, "annotations": podAnnotations},
					"spec":     podSpec,
				},
			},
		},
	}, opts...)
}

// Private helpers ------------------------------------------------------------

func buildKnativeContainer(args KnativeServiceArgs) map[string]any {
	portName := "http1"
	if args.H2C {
		portName = "h2c"
	}
	container := map[string]any{
		"name":  core.BoundedName(args.Name, 63),
		"image": args.Image,
		"ports": []map[string]any{{"name": portName, "containerPort": args.Port}},
		"resources": map[string]any{
			"requests": map[string]any{"cpu": args.CPURequest, "memory": args.MemoryRequest},
			"limits":   map[string]any{"cpu": args.CPULimit, "memory": args.MemoryLimit},
		},
	}
	if len(args.Command) > 0 {
		container["command"] = args.Command
	}
	if len(args.ContainerArgs) > 0 {
		container["args"] = args.ContainerArgs
	}
	if len(args.Env) > 0 {
		keys := make([]string, 0, len(args.Env))
		for k := range args.Env {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		envList := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			envList = append(envList, map[string]any{"name": k, "value": args.Env[k]})
		}
		container["env"] = envList
	}
	if args.EnvSecretName != "" {
		container["envFrom"] = []map[string]any{{"secretRef": map[string]any{"name": args.EnvSecretName}}}
	}
	if p := strings.TrimSpace(args.ReadyPath); p != "" && p != "-" {
		container["readinessProbe"] = map[string]any{"httpGet": map[string]any{"path": p, "port": args.Port}}
	}
	if p := strings.TrimSpace(args.HealthPath); p != "" && p != "-" {
		container["livenessProbe"] = map[string]any{"httpGet": map[string]any{"path": p, "port": args.Port}}
	}
	return container
}
