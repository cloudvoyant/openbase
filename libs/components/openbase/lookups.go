// Package openbase provides portable, cloud-agnostic OpenBase Pulumi IaC components (ManagedCluster, Project, Service, SandboxPool)
// built on provisioned ClusterTargets and per-context memoized platform/shared stack lookups.
package openbase

import (
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	components "github.com/cloudvoyant/openbase/libs/components"
	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

// LookupOption customizes cross-project environment stack resolution for LookupEnv.
type LookupOption = components.LookupOption

// LookupPlatform returns the memoized infra/platform ScopeRef for ctx (defaulting to "<org>/openbase/platform").
func LookupPlatform(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error) {
	return components.LookupPlatform(ctx, stackRef...)
}

// LookupShared returns the memoized infra/shared ScopeRef for ctx (defaulting to "<org>/<project>-shared/shared").
func LookupShared(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error) {
	return components.LookupShared(ctx, stackRef...)
}

// LookupEnv resolves another OpenBase project's environment stack using tier-matched defaults (preview-* -> dev).
func LookupEnv(ctx *pulumi.Context, project string, opts ...LookupOption) (*core.ScopeRef, error) {
	return components.LookupEnv(ctx, project, opts...)
}

// WithEnv overrides the target environment tier resolved by LookupEnv.
func WithEnv(env string) LookupOption {
	return components.WithEnv(env)
}

// WithStackRef overrides the full Pulumi stack reference coordinate resolved by LookupEnv.
func WithStackRef(stackRef string) LookupOption {
	return components.WithStackRef(stackRef)
}
