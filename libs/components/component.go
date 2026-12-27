// Package components provides shared cross-stack lookup helpers and environment conventions for OpenBase Pulumi Go components.
package components

import (
	"fmt"
	"strings"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

// LibraryName identifies the OpenBase Go Pulumi component package.
const LibraryName = "openbase-components"

// LookupOption customizes cross-project stack lookup resolution for LookupEnv.
type LookupOption func(*lookupConfig)

// WithEnv overrides the target environment stack for LookupEnv (for example "preview-pr-99" in coordinated cross-repo PR tests).
func WithEnv(env string) LookupOption {
	return func(c *lookupConfig) {
		c.env = strings.TrimSpace(env)
	}
}

// WithStackRef overrides the full Pulumi stack reference ("<org>/<project>/<stack>") for LookupEnv.
func WithStackRef(stackRef string) LookupOption {
	return func(c *lookupConfig) {
		c.stackRef = strings.TrimSpace(stackRef)
	}
}

// LookupPlatform creates a Pulumi StackReference to an organization platform stack (defaulting to "<org>/platform/platform").
func LookupPlatform(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error) {
	stackOrg := defaultStr(ctx.Organization(), "organization")
	ref := fmt.Sprintf("%s/platform/platform", stackOrg)
	if len(stackRef) > 0 && stackRef[0] != "" {
		ref = stackRef[0]
	}
	sr, err := pulumi.NewStackReference(ctx, "openbase-platform-ref", &pulumi.StackReferenceArgs{
		Name: pulumi.String(ref),
	})
	if err != nil {
		return nil, err
	}
	return core.NewStackScopeRef(ref, sr), nil
}

// LookupShared creates a Pulumi StackReference to a project's shared stack (defaulting to "<org>/<project>-shared/shared").
func LookupShared(ctx *pulumi.Context, stackRef ...string) (*core.ScopeRef, error) {
	stackOrg := defaultStr(ctx.Organization(), "organization")
	proj := core.ResolveProject(ctx, "")
	ref := fmt.Sprintf("%s/%s-shared/shared", stackOrg, proj)
	if len(stackRef) > 0 && stackRef[0] != "" {
		ref = stackRef[0]
	}
	sr, err := pulumi.NewStackReference(ctx, "openbase-shared-ref", &pulumi.StackReferenceArgs{
		Name: pulumi.String(ref),
	})
	if err != nil {
		return nil, err
	}
	return core.NewStackScopeRef(ref, sr), nil
}

// LookupEnv creates a ScopeRef for another OpenBase project's matching environment stack on the shared backend.
// Default mapping: prod -> prod, stage -> stage, dev -> dev, preview-* -> dev (override with WithEnv or WithStackRef).
func LookupEnv(ctx *pulumi.Context, project string, opts ...LookupOption) (*core.ScopeRef, error) {
	if err := core.ValidateIdentifier("project", project); err != nil {
		return nil, err
	}
	var cfg lookupConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	ref, resKey, err := resolveEnvLookupTarget(ctx, project, cfg)
	if err != nil {
		return nil, err
	}
	sr, err := pulumi.NewStackReference(ctx, resKey, &pulumi.StackReferenceArgs{
		Name: pulumi.String(ref),
	})
	if err != nil {
		return nil, err
	}
	return core.NewStackScopeRef(ref, sr), nil
}

// SupportedEnvironments returns the fixed environment tiers plus the preview prefix.
func SupportedEnvironments() []string {
	return []string{
		core.EnvShared.String(),
		core.EnvDev.String(),
		core.EnvStage.String(),
		core.EnvProd.String(),
		core.PreviewPrefix + "<slug>",
	}
}

// Private helpers ------------------------------------------------------------

type lookupConfig struct {
	env      string
	stackRef string
}

func resolveEnvLookupTarget(ctx *pulumi.Context, project string, cfg lookupConfig) (string, string, error) {
	if cfg.stackRef != "" {
		slug := core.BoundedName(project+"-"+sanitizeLookupRef(cfg.stackRef), 44)
		return cfg.stackRef, fmt.Sprintf("openbase-env-%s-ref", slug), nil
	}
	targetEnv, err := resolveLookupTargetEnv(ctx, cfg.env)
	if err != nil {
		return "", "", err
	}
	stackOrg := defaultStr(ctx.Organization(), "organization")
	ref := fmt.Sprintf("%s/%s/%s", stackOrg, project, targetEnv)
	slug := core.BoundedName(project+"-"+targetEnv.String(), 44)
	return ref, fmt.Sprintf("openbase-env-%s-ref", slug), nil
}

func resolveLookupTargetEnv(ctx *pulumi.Context, explicit string) (core.Environment, error) {
	if explicit != "" {
		env, err := core.ParseEnvironment(explicit)
		if err != nil {
			return "", err
		}
		if env == core.EnvShared {
			return "", fmt.Errorf("%w: LookupEnv targets environment stacks (use LookupShared for shared)", core.ErrInvalidEnvironment)
		}
		return env, nil
	}
	current, err := core.ResolveEnvironment(ctx, "")
	if err != nil {
		return "", err
	}
	switch {
	case current == core.EnvProd, current == core.EnvStage, current == core.EnvDev:
		return current, nil
	case current.IsPreview():
		return core.EnvDev, nil
	default:
		return "", fmt.Errorf("%w: LookupEnv requires an environment stack or WithEnv override, got %q", core.ErrInvalidEnvironment, current)
	}
}

func sanitizeLookupRef(ref string) string {
	return strings.NewReplacer("/", "-", ":", "-", "_", "-").Replace(strings.ToLower(ref))
}

func defaultStr(val, fallback string) string {
	if val != "" {
		return val
	}
	return fallback
}
