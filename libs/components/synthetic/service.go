// Package synthetic provides deterministic offline StatelessResource and StatefulResource components for tests.
package synthetic

import (
	"fmt"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.ServiceResource = (*Service)(nil)
	_ core.Resource        = (*ServiceRef)(nil)
)

// ServiceArgs configures an offline synthetic ServiceResource component.
type ServiceArgs struct {
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	// Visibility selects 3-tier exposure (defaults to core.VisibilityPublic).
	Visibility core.Visibility
	Links      []core.Resource
	Env        map[string]pulumi.StringInput
	Secrets    map[string]pulumi.StringInput
	Endpoint   string
}

// Service is the deterministic offline ServiceResource handle returned by NewService.
type Service struct {
	pulumi.ResourceState
	core.StatelessMeta
	URL          pulumi.StringOutput
	ResolvedEnv  map[string]pulumi.StringOutput
	ResolvedSecs map[string]pulumi.StringOutput
	Granted      []string
	visibility   core.Visibility
}

// ServiceURL returns the deterministic synthetic endpoint URL.
func (s *Service) ServiceURL() pulumi.StringOutput { return s.URL }

// ServiceVisibility returns the normalized 3-tier Visibility mode.
func (s *Service) ServiceVisibility() core.Visibility { return s.visibility }

// ServiceRef provides typed, linkable cross-stack access to a synthetic.Service exported in another stack's openbaseManifest.
type ServiceRef struct {
	pulumi.ResourceState

	Name string
	URL  pulumi.StringOutput
}

// LookupService resolves a linkable synthetic.Service by alias name from an openbase.LookupEnv ScopeRef.
func LookupService(scope *core.ScopeRef, name string) *ServiceRef {
	if scope == nil {
		return nil
	}
	return &ServiceRef{
		Name: name,
		URL:  scope.ManifestAttr("synthetic-service", []string{name}, "url"),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up synthetic service handle.
func (r *ServiceRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "synthetic-service"}
}

// Link returns the <NAME>_URL binding descriptor for the looked-up synthetic service.
func (r *ServiceRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name:       r.Name,
		Kind:       "synthetic-service",
		Attributes: map[string]pulumi.StringOutput{"url": r.URL},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.PeerServiceBindings(r.Name, r.URL), nil
		},
	}
}

// NewService registers a synthetic ServiceResource without cloud provider dependencies.
func NewService(ctx *pulumi.Context, name string, args *ServiceArgs, opts ...pulumi.ResourceOption) (*Service, error) {
	if args == nil {
		args = &ServiceArgs{}
	}
	vis, err := core.ParseVisibility(args.Visibility)
	if err != nil {
		return nil, err
	}
	svc := &Service{visibility: vis}
	meta, err := core.InitStateless(ctx, "openbase:synthetic:Service", "synthetic-service", svc, &svc.StatelessMeta, core.StatelessSpec{
		Name:        name,
		Project:     args.ProjectName,
		Repo:        args.Repo,
		Environment: args.Environment,
		Kind:        args.Kind,
		Links:       args.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	resolved, err := resolveSyntheticServiceLinks(ctx, meta, args.Links)
	if err != nil {
		return nil, err
	}
	svc.ResolvedEnv, svc.ResolvedSecs = core.MergeLinkBindings(resolved.Bindings, args.Env, args.Secrets)
	endpoint := args.Endpoint
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://%s.synthetic.local", meta.CanonicalName)
	}
	svc.URL = pulumi.String(endpoint).ToStringOutput()
	svc.PublishLink(ctx, core.LinkDescriptor{
		Name: name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"url":        svc.URL,
			"visibility": pulumi.String(string(vis)).ToStringOutput(),
		},
		GrantAccess: func(g core.LinkGrantContext) error {
			svc.Granted = append(svc.Granted, g.ConsumerName)
			return nil
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.PeerServiceBindings(meta.Name, svc.URL), nil
		},
	})
	return svc, ctx.RegisterResourceOutputs(svc, pulumi.Map{"url": svc.URL})
}

// Private helpers ------------------------------------------------------------

func resolveSyntheticServiceLinks(ctx *pulumi.Context, meta core.ResourceMeta, links []core.Resource) (core.LinkResolution, error) {
	return core.ResolveLinks(core.LinkGrantContext{
		Ctx:          ctx,
		ConsumerName: meta.CanonicalName,
		ConsumerMeta: meta,
		Environment:  meta.Environment,
		Subject: core.Subject{
			Provider: "synthetic",
			NativeID: pulumi.String(meta.CanonicalName + "@synthetic.local").ToStringOutput(),
		},
	}, links)
}
