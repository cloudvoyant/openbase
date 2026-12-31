package crds

import (
	"sort"
	"strconv"
	"strings"

	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes"
	"github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/apiextensions"
	metav1 "github.com/pulumi/pulumi-kubernetes/sdk/v4/go/kubernetes/meta/v1"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/goutils"
)

// Public API -----------------------------------------------------------------

// Toleration models a Kubernetes Pod Toleration for scheduling sandboxes onto tainted runtime node pools.
type Toleration struct {
	Key, Operator, Value, Effect string
}

// SandboxTemplateArgs configures an extensions.agents.x-k8s.io/v1beta1 SandboxTemplate custom resource.
type SandboxTemplateArgs struct {
	// Name is the SandboxTemplate resource name.
	Name string
	// Namespace is the isolated sandbox namespace.
	Namespace string
	// Labels are canonical OpenBase labels stamped onto both SandboxTemplate and podTemplate metadata.
	Labels pulumi.StringMap
	// IdleTTLSecs and MaxSandboxes are recorded as OpenBase policy annotations.
	IdleTTLSecs, MaxSandboxes int
	// BaseImage, Command, ContainerArgs, and Env configure the default sandbox container.
	BaseImage     pulumi.StringInput
	Command       []string
	ContainerArgs []string
	Env           map[string]pulumi.StringOutput
	// ServiceAccountName is the least-privilege ServiceAccount assigned to sandbox pods.
	ServiceAccountName string
	// RuntimeClassName optionally selects the sandbox isolation runtime (such as "gvisor" or "kata").
	RuntimeClassName string
	// NodeSelector and Tolerations constrain scheduling onto dedicated sandbox node pools.
	NodeSelector map[string]string
	Tolerations  []Toleration
	// CPURequest, MemoryRequest, CPULimit, MemoryLimit, and optional EphemeralStorage bounds set sandbox container resources.
	CPURequest, MemoryRequest, CPULimit, MemoryLimit pulumi.StringOutput
	EphemeralStorageRequest, EphemeralStorageLimit   string
}

// NewSandboxTemplate creates an extensions.agents.x-k8s.io/v1beta1 SandboxTemplate resource.
func NewSandboxTemplate(
	ctx *pulumi.Context,
	logicalName string,
	args SandboxTemplateArgs,
	opts ...pulumi.ResourceOption,
) (*apiextensions.CustomResource, error) {
	requests := map[string]any{"cpu": args.CPURequest, "memory": args.MemoryRequest}
	limits := map[string]any{"cpu": args.CPULimit, "memory": args.MemoryLimit}
	if req := strings.TrimSpace(args.EphemeralStorageRequest); req != "" {
		requests["ephemeral-storage"] = req
	}
	if lim := strings.TrimSpace(args.EphemeralStorageLimit); lim != "" {
		limits["ephemeral-storage"] = lim
	}
	container := map[string]any{
		"name":            "sandbox",
		"image":           args.BaseImage,
		"resources":       map[string]any{"requests": requests, "limits": limits},
		"securityContext": map[string]any{"allowPrivilegeEscalation": false, "capabilities": map[string]any{"drop": []string{"ALL"}}},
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
		sort.Strings(keys)
		envList := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			envList = append(envList, map[string]any{"name": k, "value": args.Env[k]})
		}
		container["env"] = envList
	}
	podSpec := map[string]any{
		"serviceAccountName":           args.ServiceAccountName,
		"automountServiceAccountToken": false,
		"containers":                   []any{container},
	}
	if rc := strings.TrimSpace(args.RuntimeClassName); rc != "" {
		podSpec["runtimeClassName"] = rc
	}
	if len(args.NodeSelector) > 0 {
		podSpec["nodeSelector"] = args.NodeSelector
	}
	if len(args.Tolerations) > 0 {
		tols := make([]map[string]any, 0, len(args.Tolerations))
		for _, t := range args.Tolerations {
			op := goutils.OrDefault(t.Operator, "Equal")
			entry := map[string]any{"key": t.Key, "operator": op}
			if op == "Equal" && t.Value != "" {
				entry["value"] = t.Value
			}
			if t.Effect != "" {
				entry["effect"] = t.Effect
			}
			tols = append(tols, entry)
		}
		podSpec["tolerations"] = tols
	}
	return apiextensions.NewCustomResource(ctx, logicalName, &apiextensions.CustomResourceArgs{
		ApiVersion: pulumi.String("extensions.agents.x-k8s.io/v1beta1"),
		Kind:       pulumi.String("SandboxTemplate"),
		Metadata: &metav1.ObjectMetaArgs{
			Name: pulumi.String(args.Name), Namespace: pulumi.String(args.Namespace), Labels: args.Labels,
			Annotations: pulumi.StringMap{
				"openbase.io/idle-ttl-secs": pulumi.String(strconv.Itoa(args.IdleTTLSecs)),
				"openbase.io/max-sandboxes": pulumi.String(strconv.Itoa(args.MaxSandboxes)),
			},
		},
		OtherFields: kubernetes.UntypedArgs{
			"spec": map[string]any{
				"networkPolicyManagement": "Unmanaged",
				"podTemplate":             map[string]any{"metadata": map[string]any{"labels": args.Labels}, "spec": podSpec},
			},
		},
	}, opts...)
}
