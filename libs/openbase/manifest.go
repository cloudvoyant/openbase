package openbase

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Public API -----------------------------------------------------------------

// ManifestOutputKey is the structured stack output key written by OpenBase Pulumi components.
const ManifestOutputKey = "openbaseManifest"

var (
	// ErrResourceNotFound reports a missing resource in openbaseManifest.
	ErrResourceNotFound = errors.New("openbase: manifest resource not found")
	// ErrAmbiguousResource reports multiple matching resources when no explicit resource name was supplied.
	ErrAmbiguousResource = errors.New("openbase: ambiguous manifest resource")
	// ErrAttributeNotFound reports a missing attribute key on a manifest resource.
	ErrAttributeNotFound = errors.New("openbase: manifest attribute not found")
)

// Manifest represents the parsed `openbaseManifest` Pulumi stack output.
type Manifest struct {
	// Org is the OpenBase organization scope recorded in the manifest.
	Org string `json:"org"`
	// Project is the OpenBase project slug recorded in the manifest (empty on platform stacks).
	Project string `json:"project"`
	// PlatformStack optionally records the referenced platform stack coordinate.
	PlatformStack string `json:"platformStack,omitempty"`
	// Resources maps logical resource aliases to their kind and exported string attributes.
	Resources map[string]ManifestResource `json:"resources"`
}

// ManifestResource represents one component entry in `openbaseManifest.resources`.
type ManifestResource struct {
	// Kind is the OpenBase resource kind (e.g. "k8s-service", "k8s-cluster", "neon-database").
	Kind string `json:"kind"`
	// Attributes holds stringified manifest attributes exported by the component.
	Attributes map[string]string `json:"attributes"`
}

// StackOutputs pairs a parsed openbaseManifest with raw top-level Pulumi stack outputs.
type StackOutputs struct {
	// StackRef is the resolved Pulumi stack coordinate ("<org>/<project>/<stack>").
	StackRef string
	// Project is the canonical OpenBase project slug for this stack ("platform" for platform stacks).
	Project string
	// Env is the stack tier ("platform", "shared", "dev", "stage", "prod", or "preview-<slug>").
	Env string
	// Manifest is the decoded openbaseManifest output, when present.
	Manifest Manifest
	// Raw holds all decoded top-level stack outputs.
	Raw map[string]any
}

// LookupMatch represents one resource matched from openbaseManifest.
type LookupMatch struct {
	// Name is the resource alias inside openbaseManifest.resources.
	Name string `json:"name"`
	// Kind is the OpenBase resource kind.
	Kind string `json:"kind"`
	// Attributes holds resource attributes (redacted unless showSecrets is enabled).
	Attributes map[string]string `json:"attributes"`
}

// ParseManifest decodes a raw openbaseManifest JSON object into a typed Manifest.
func ParseManifest(v any) Manifest {
	m := Manifest{Resources: map[string]ManifestResource{}}
	root, ok := v.(map[string]any)
	if !ok {
		return m
	}
	m.Org, _ = root["org"].(string)
	m.Project, _ = root["project"].(string)
	m.PlatformStack, _ = root["platformStack"].(string)
	rawResources, ok := root["resources"].(map[string]any)
	if !ok {
		return m
	}
	for name, entryRaw := range rawResources {
		entryMap, ok := entryRaw.(map[string]any)
		if !ok {
			continue
		}
		res := ManifestResource{Attributes: map[string]string{}}
		res.Kind, _ = entryMap["kind"].(string)
		if attrs, ok := entryMap["attributes"].(map[string]any); ok {
			for k, val := range attrs {
				res.Attributes[k] = stringifyAttr(val)
			}
		}
		m.Resources[name] = res
	}
	return m
}

// FilterManifestResources filters manifest resources by optional kind and logical name, sorted by name.
func FilterManifestResources(m Manifest, kind, name string) []LookupMatch {
	var out []LookupMatch
	for resName, res := range m.Resources {
		if name != "" && resName != name {
			continue
		}
		if kind != "" && res.Kind != kind {
			continue
		}
		out = append(out, LookupMatch{
			Name:       resName,
			Kind:       res.Kind,
			Attributes: res.Attributes,
		})
	}
	slices.SortFunc(out, func(a, b LookupMatch) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// IsSecretAttrKey reports whether a manifest attribute key looks like a credential or secret.
func IsSecretAttrKey(key string) bool {
	lower := strings.ToLower(key)
	for _, needle := range []string{"secret", "password", "token", "kubeconfig", "privatekey", "apikey", "connectionstring", "databaseurl", "dsn"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// RedactAttributes returns a copy of attrs masking secret-like values unless showSecrets is true.
func RedactAttributes(attrs map[string]string, showSecrets bool) map[string]string {
	out := make(map[string]string, len(attrs))
	for k, v := range attrs {
		if !showSecrets && v != "" && IsSecretAttrKey(k) {
			out[k] = "<redacted>"
			continue
		}
		out[k] = v
	}
	return out
}

// Private helpers ------------------------------------------------------------

func stringifyAttr(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
