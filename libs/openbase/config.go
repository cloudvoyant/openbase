// Package openbase is the OpenBase SDK layer modeling configuration, multi-backend/multi-tenant Pulumi state backends,
// openbaseManifest discovery, projects, services, and platform Kubernetes clusters independently of CLI plumbing.
package openbase

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/cloudvoyant/openbase/libs/goutils/pulumix"
)

// Public API -----------------------------------------------------------------

// ErrProjectNotFound reports a missing project when no Pulumi.yaml is found in the current repo tree.
var ErrProjectNotFound = errors.New("openbase: project could not be inferred; pass --project <name>")

// RepoConfig captures OpenBase project and Pulumi backend defaults discovered from Pulumi.yaml files.
type RepoConfig struct {
	// Project is the canonical OpenBase project slug (with any "-shared" suffix trimmed).
	Project string
	// BackendURL is the optional backend.url configured in Pulumi.yaml.
	BackendURL string
	// Source is the file path where Project was discovered.
	Source string
}

// BackendConfig configures one named Pulumi state backend managed by OpenBase (enabling multi-backend and multi-tenant setups).
type BackendConfig struct {
	// Name is the logical backend alias (defaults to "default").
	Name string
	// Tenant optionally scopes this backend to a tenant or organization identifier.
	Tenant string
	// URL is the Pulumi backend URL (e.g. "gs://org-pulumi-state" or "file:///...").
	URL string
	// Org optionally pins the Pulumi organization slug for this backend.
	Org string
}

// CanonicalProject normalizes a Pulumi project name to its OpenBase project slug by trimming "-shared".
func CanonicalProject(pulumiProject string) string {
	if pulumiProject == "platform" {
		return "platform"
	}
	return strings.TrimSuffix(pulumiProject, "-shared")
}

// FormatStackRef maps (org, project, env) into OpenBase's canonical Pulumi stack coordinate.
func FormatStackRef(org, project, env string) string {
	if project == "platform" || env == "platform" {
		return fmt.Sprintf("%s/platform/platform", org)
	}
	if env == "shared" {
		proj := project
		if !strings.HasSuffix(proj, "-shared") {
			proj += "-shared"
		}
		return fmt.Sprintf("%s/%s/shared", org, proj)
	}
	return fmt.Sprintf("%s/%s/%s", org, project, env)
}

// DiscoverRepoConfig walks up from startDir to the Git root looking for OpenBase Pulumi.yaml files.
func DiscoverRepoConfig(startDir string) RepoConfig {
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return RepoConfig{}
	}
	for {
		if cfg := inspectDirPulumiYAML(dir); cfg.Project != "" || cfg.BackendURL != "" {
			return cfg
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return RepoConfig{}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return RepoConfig{}
		}
		dir = parent
	}
}

// Private helpers ------------------------------------------------------------

func inspectDirPulumiYAML(dir string) RepoConfig {
	candidates := []string{
		filepath.Join("infra", "env", "Pulumi.yaml"),
		filepath.Join("infra", "shared", "Pulumi.yaml"),
		"Pulumi.yaml",
	}
	var out RepoConfig
	for _, rel := range candidates {
		path := filepath.Join(dir, rel)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		proj, backend := pulumix.ParsePulumiYAML(string(data))
		if out.Project == "" && proj != "" {
			out.Project = CanonicalProject(proj)
			out.Source = path
		}
		if out.BackendURL == "" && backend != "" {
			out.BackendURL = backend
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
