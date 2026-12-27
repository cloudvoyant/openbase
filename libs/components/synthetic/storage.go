package synthetic

import (
	"fmt"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var _ core.StatefulResource = (*Storage)(nil)

// StorageArgs configures an offline synthetic StatefulResource component supporting BranchConfig overlays.
type StorageArgs struct {
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	// Branch configures unified cross-environment data lineage (From, StageFrom, PreviewFrom, Disabled).
	Branch *core.BranchConfig
	// BranchFrom is the deprecated flat parent environment override.
	//
	// Deprecated: Use Branch (*core.BranchConfig) instead.
	BranchFrom string
	Backup     *bool
	Links      []core.Resource
}

// Storage is the deterministic offline StatefulResource handle returned by NewStorage.
type Storage struct {
	pulumi.ResourceState
	core.StatefulMeta
	BucketName         pulumi.StringOutput
	FallbackBucketName pulumi.StringOutput
	GrantedConsumers   []string
}

// NewStorage registers a synthetic StatefulResource without cloud provider dependencies.
func NewStorage(ctx *pulumi.Context, name string, args *StorageArgs, opts ...pulumi.ResourceOption) (*Storage, error) {
	if args == nil {
		args = &StorageArgs{}
	}
	branchFrom := args.BranchFrom
	if env, err := core.ResolveEnvironment(ctx, args.Environment); err == nil {
		resolved := core.ResolveBranchConfig(ctx, env, core.ResolveProject(ctx, args.ProjectName), args.Branch, core.LegacyBranchInputs{
			BranchFrom: args.BranchFrom,
		}, core.BranchDefaults{})
		branchFrom = resolved.From
	}
	st := &Storage{}
	meta, err := core.InitStateful(ctx, "openbase:synthetic:Storage", "synthetic-storage", st, &st.StatefulMeta, core.StatefulSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
		Kind:        args.Kind,
		BranchFrom:  branchFrom,
		Backup:      args.Backup,
		Links:       args.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	fallback, err := computeSyntheticFallback(meta, name)
	if err != nil {
		return nil, err
	}
	st.BucketName = pulumi.String(meta.CanonicalName).ToStringOutput()
	st.FallbackBucketName = pulumi.String(fallback).ToStringOutput()
	st.PublishLink(ctx, core.LinkDescriptor{
		Name: name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"bucketName":         st.BucketName,
			"fallbackBucketName": st.FallbackBucketName,
		},
		GrantAccess: func(g core.LinkGrantContext) error {
			st.GrantedConsumers = append(st.GrantedConsumers, fmt.Sprintf("%s:%s", g.Environment, g.ConsumerName))
			return nil
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			env := map[string]pulumi.StringOutput{
				"STORAGE_BUCKET": st.BucketName,
			}
			if fallback != "" {
				env["STORAGE_FALLBACK_BUCKET"] = st.FallbackBucketName
			}
			return core.LinkBindings{Env: env}, nil
		},
	})
	return st, ctx.RegisterResourceOutputs(st, pulumi.Map{
		"bucket":         st.BucketName,
		"fallbackBucket": st.FallbackBucketName,
	})
}

// Private helpers ------------------------------------------------------------

func computeSyntheticFallback(meta core.ResourceMeta, name string) (string, error) {
	if meta.Environment.IsPreview() && meta.BranchFrom != "" {
		return core.CanonicalName(meta.Project, meta.BranchFrom, name)
	}
	return "", nil
}
