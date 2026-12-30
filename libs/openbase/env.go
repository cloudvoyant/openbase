package openbase

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Public API -----------------------------------------------------------------

// Environment identifies a canonical deployable OpenBase environment tier (dev, stage, prod, or preview-<slug>).
type Environment string

const (
	// EnvDev is the mutable integration environment.
	EnvDev Environment = "dev"
	// EnvStage mirrors production topology before promotion.
	EnvStage Environment = "stage"
	// EnvProd is the protected customer-facing environment.
	EnvProd Environment = "prod"
	// PreviewPrefix marks ephemeral branch environments ("preview-<slug>").
	PreviewPrefix = "preview-"
)

// ErrInvalidEnvironment reports an unsupported or malformed OpenBase environment tier.
var ErrInvalidEnvironment = errors.New("openbase: invalid environment (expected dev, stage, prod, or preview-<slug>)")

// Env represents one deployable environment scope (<org>/<project>/<env>) bound to a Project and Backend.
type Env struct {
	project *Project
	env     Environment
}

// SupportedEnvironments returns the canonical deployable environment tiers and preview prefix.
func SupportedEnvironments() []string {
	return []string{string(EnvDev), string(EnvStage), string(EnvProd), PreviewPrefix + "*"}
}

// ParseEnvironment validates and normalizes a deployable OpenBase environment string (dev, stage, prod, or preview-<slug>).
func ParseEnvironment(raw string) (Environment, error) {
	trimmed := strings.TrimSpace(raw)
	switch Environment(trimmed) {
	case EnvDev, EnvStage, EnvProd:
		return Environment(trimmed), nil
	}
	if !strings.HasPrefix(trimmed, PreviewPrefix) {
		return "", fmt.Errorf("%w: %q", ErrInvalidEnvironment, raw)
	}
	slug := strings.TrimPrefix(trimmed, PreviewPrefix)
	if !envSlugPattern.MatchString(slug) {
		return "", fmt.Errorf("%w: %q", ErrInvalidEnvironment, raw)
	}
	return Environment(trimmed), nil
}

// PreviewEnv builds and validates an ephemeral preview-<slug> Environment.
func PreviewEnv(slug string) (Environment, error) {
	return ParseEnvironment(PreviewPrefix + strings.TrimSpace(slug))
}

// String returns the raw environment identifier.
func (e Environment) String() string { return string(e) }

// IsPreview reports whether the environment is an ephemeral preview-<slug> stack.
func (e Environment) IsPreview() bool { return strings.HasPrefix(string(e), PreviewPrefix) }

// PreviewID returns <slug> for preview-<slug> stacks and "" otherwise.
func (e Environment) PreviewID() string {
	if !e.IsPreview() {
		return ""
	}
	return strings.TrimPrefix(string(e), PreviewPrefix)
}

// IsProtected reports whether stateful resources require deletion protection and backups.
func (e Environment) IsProtected() bool { return e == EnvProd || e == EnvStage }

// IsEphemeral reports whether the environment is torn down automatically on branch close.
func (e Environment) IsEphemeral() bool { return e.IsPreview() }

// IsPersistent reports whether the environment is a long-lived tier (dev, stage, prod).
func (e Environment) IsPersistent() bool { return e == EnvDev || e == EnvStage || e == EnvProd }

// Project returns the canonical project name owning this environment.
func (e *Env) Project() string {
	if e == nil || e.project == nil {
		return ""
	}
	return e.project.name
}

// Environment returns the canonical Environment tier for this scope.
func (e *Env) Environment() Environment {
	if e == nil {
		return ""
	}
	return e.env
}

// StackRef validates the environment and resolves its canonical Pulumi stack reference (<org>/<project>/<env>).
func (e *Env) StackRef(ctx context.Context) (string, error) {
	if e == nil || e.project == nil || e.project.backend == nil {
		return "", ErrProjectNotFound
	}
	if strings.TrimSpace(e.project.name) == "" {
		return "", ErrProjectNotFound
	}
	validated, err := ParseEnvironment(string(e.env))
	if err != nil {
		return "", err
	}
	org := e.project.backend.ResolveOrg(ctx, e.project.name, validated.String())
	return FormatStackRef(org, e.project.name, validated.String()), nil
}

// Outputs reads stack outputs and openbaseManifest for this environment.
func (e *Env) Outputs(ctx context.Context) (*StackOutputs, error) {
	ref, err := e.StackRef(ctx)
	if err != nil {
		return nil, err
	}
	return e.project.backend.ReadStackOutputs(ctx, ref)
}

// Services reads this environment's stack outputs and extracts all deployed OpenBase services.
func (e *Env) Services(ctx context.Context) ([]ServiceEntry, *StackOutputs, error) {
	outputs, err := e.Outputs(ctx)
	if err != nil {
		return nil, nil, err
	}
	return ExtractServices(outputs.Manifest, e.env.String()), outputs, nil
}

// Service locates one deployed service by logical name in this environment.
func (e *Env) Service(ctx context.Context, name string) (ServiceEntry, *StackOutputs, error) {
	outputs, err := e.Outputs(ctx)
	if err != nil {
		return ServiceEntry{}, nil, err
	}
	svc, err := FindService(outputs, e.env.String(), name)
	if err != nil {
		return ServiceEntry{}, nil, err
	}
	return svc, outputs, nil
}

// Private helpers ------------------------------------------------------------

var envSlugPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
