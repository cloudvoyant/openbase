package openbase

import (
	"context"
	"slices"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// Project represents one OpenBase project scoped to a Client, exposing Shared and enforced Env handles.
type Project struct {
	client *Client
	name   string
}

// ProjectGroup summarizes one OpenBase project and its active stacks in a state backend.
type ProjectGroup struct {
	// Project is the canonical OpenBase project slug.
	Project string `json:"project"`
	// Org is the Pulumi organization slug owning the project's stacks.
	Org string `json:"org"`
	// Stacks lists active stack tiers in canonical order (platform, shared, dev, stage, prod, preview-*).
	Stacks []string `json:"stacks"`
}

// Project returns a handle to the named OpenBase project on this Client (normalizing any "-shared" suffix).
func (c *Client) Project(name string) *Project {
	return &Project{client: c, name: CanonicalProject(strings.TrimSpace(name))}
}

// CurrentProject infers the active OpenBase project from Pulumi.yaml in Client.WorkDir.
func (c *Client) CurrentProject() (*Project, error) {
	name := DiscoverRepoConfig(c.workDir()).Project
	if name == "" {
		return nil, ErrProjectNotFound
	}
	return c.Project(name), nil
}

// Name returns the canonical OpenBase project slug.
func (p *Project) Name() string {
	if p == nil {
		return ""
	}
	return p.name
}

// Shared returns a Stack handle targeting this project's shared stack (<org>/<project>-shared/shared).
func (p *Project) Shared() *Stack {
	return &Stack{client: p.client, project: p.name, env: "shared"}
}

// Env returns an Env handle targeting a deployable environment tier (dev, stage, prod, or preview-<slug>).
func (p *Project) Env(env Environment) *Env {
	return &Env{project: p, env: env}
}

// ResolveEnv resolves an explicit environment, OPENBASE_ENV, a preview-* git branch, or EnvDev, validating with ParseEnvironment.
func (p *Project) ResolveEnv(ctx context.Context, explicit string) (*Env, error) {
	raw := strings.TrimSpace(explicit)
	if raw == "" && p != nil && p.client != nil {
		raw = strings.TrimSpace(p.client.Env("OPENBASE_ENV"))
	}
	if raw == "" && p != nil && p.client != nil {
		raw = p.client.detectPreviewBranch(ctx)
	}
	if raw == "" {
		return p.Env(EnvDev), nil
	}
	parsed, err := ParseEnvironment(raw)
	if err != nil {
		return nil, err
	}
	return p.Env(parsed), nil
}

// ListEnvironments lists active deployable Environment tiers (dev, stage, prod, preview-*) for this project in canonical order.
func (p *Project) ListEnvironments(ctx context.Context) ([]Environment, error) {
	if p == nil || p.client == nil || strings.TrimSpace(p.name) == "" {
		return nil, ErrProjectNotFound
	}
	stacks, err := p.client.ListStacks(ctx)
	if err != nil {
		return nil, err
	}
	seen := map[Environment]bool{}
	var envs []Environment
	for _, item := range stacks {
		parsed := pulumix.ParseStackName(item.Name)
		if CanonicalProject(parsed.Project) != p.name {
			continue
		}
		env, err := ParseEnvironment(parsed.Stack)
		if err != nil || seen[env] {
			continue
		}
		seen[env] = true
		envs = append(envs, env)
	}
	slices.SortFunc(envs, func(a, b Environment) int { return compareStackTier(a.String(), b.String()) })
	return envs, nil
}

// GroupStacksByProject groups remote Pulumi stack summaries by canonical OpenBase project in tier order.
func GroupStacksByProject(stacks []pulumix.RemoteStackSummary) []ProjectGroup {
	byProject := map[string]*ProjectGroup{}
	seenStacks := map[string]map[string]bool{}
	for _, item := range stacks {
		parsed := pulumix.ParseStackName(item.Name)
		if parsed.Project == "" && parsed.Stack == "" {
			continue
		}
		project := CanonicalProject(parsed.Project)
		if project == "" {
			project = parsed.Stack
		}
		group, ok := byProject[project]
		if !ok {
			group = &ProjectGroup{Project: project, Org: parsed.Org}
			byProject[project] = group
			seenStacks[project] = map[string]bool{}
		}
		if parsed.Stack != "" && !seenStacks[project][parsed.Stack] {
			seenStacks[project][parsed.Stack] = true
			group.Stacks = append(group.Stacks, parsed.Stack)
		}
	}
	groups := make([]ProjectGroup, 0, len(byProject))
	for _, g := range byProject {
		slices.SortFunc(g.Stacks, compareStackTier)
		groups = append(groups, *g)
	}
	slices.SortFunc(groups, compareProjectGroup)
	return groups
}

// ListProjects lists all OpenBase projects and active environment stacks in this Client's state backend.
func (c *Client) ListProjects(ctx context.Context) ([]ProjectGroup, error) {
	stacks, err := c.ListStacks(ctx)
	if err != nil {
		return nil, err
	}
	return GroupStacksByProject(stacks), nil
}

// Private helpers ------------------------------------------------------------

func compareProjectGroup(a, b ProjectGroup) int {
	aPlat := a.Project == "openbase" || a.Project == "platform"
	bPlat := b.Project == "openbase" || b.Project == "platform"
	if aPlat && !bPlat {
		return -1
	}
	if bPlat && !aPlat {
		return 1
	}
	return strings.Compare(a.Project, b.Project)
}

func compareStackTier(a, b string) int {
	ra, rb := stackTierRank(a), stackTierRank(b)
	if ra != rb {
		return ra - rb
	}
	return strings.Compare(a, b)
}

func stackTierRank(stack string) int {
	switch {
	case stack == "platform":
		return 0
	case stack == "shared":
		return 1
	case stack == string(EnvDev):
		return 2
	case stack == string(EnvStage):
		return 3
	case stack == string(EnvProd):
		return 4
	case strings.HasPrefix(stack, PreviewPrefix):
		return 5
	default:
		return 6
	}
}
