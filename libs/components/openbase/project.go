package openbase

import (
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
	"github.com/cloudvoyant/openbase/libs/goutils"
)

// Public API -----------------------------------------------------------------

var _ core.StatelessResource = (*Project)(nil)

// ProjectArgs configures per-application OpenBase cluster placement defaults in infra/shared.
type ProjectArgs struct {
	// ProjectName overrides ctx.Project() in canonical naming and labels.
	ProjectName string
	// Repo optionally records the source repository slug in canonical OpenBase labels.
	Repo string
	// DefaultCluster pins the platform cluster name (for example "gcp-shared" or "aws-prod") used by all openbase.Service and openbase.SandboxPool resources in this project.
	DefaultCluster string
}

// Project is the provisioned infra/shared OpenBase project placement handle.
type Project struct {
	pulumi.ResourceState
	core.StatelessMeta

	// DefaultCluster is the pinned platform cluster name exported in openbaseManifest for infra/env placement resolution.
	DefaultCluster pulumi.StringOutput
}

// ProjectRef provides typed cross-stack access to a shared openbase.Project exported in infra/shared.
type ProjectRef struct {
	// DefaultCluster is the pinned platform cluster name read from openbaseManifest.
	DefaultCluster pulumi.StringOutput
}

// NewProject records per-project OpenBase placement defaults (such as DefaultCluster) on the shared stack.
func NewProject(ctx *pulumi.Context, name string, args *ProjectArgs, opts ...pulumi.ResourceOption) (*Project, error) {
	if err := core.RequireSharedStack(ctx); err != nil {
		return nil, err
	}
	if args == nil {
		args = &ProjectArgs{}
	}
	name = goutils.OrDefault(strings.TrimSpace(name), "openbase")
	res := &Project{
		DefaultCluster: pulumi.String(strings.TrimSpace(args.DefaultCluster)).ToStringOutput(),
	}
	meta, err := core.InitStateless(ctx, "openbase:openbase:Project", "openbase-project", res, &res.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: string(core.EnvShared),
	}, opts...)
	if err != nil {
		return nil, err
	}
	res.PublishLink(ctx, core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"defaultCluster": res.DefaultCluster,
		},
		StackExports: map[string]pulumi.Input{
			"defaultCluster": res.DefaultCluster,
		},
	})
	return res, ctx.RegisterResourceOutputs(res, pulumi.Map{
		"defaultCluster": res.DefaultCluster,
	})
}

// LookupProject resolves a shared openbase.Project from an infra/shared ScopeRef.
func LookupProject(shared *core.ScopeRef, name ...string) *ProjectRef {
	if shared == nil {
		return nil
	}
	return &ProjectRef{
		DefaultCluster: shared.ManifestAttr("openbase-project", name, "defaultCluster"),
	}
}
