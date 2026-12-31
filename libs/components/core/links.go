package core

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
)

// Public API -----------------------------------------------------------------

// ErrDuplicateLinkBinding reports an unresolvable env/secret key collision between two linked resources with the same name.
var ErrDuplicateLinkBinding = errors.New("core: duplicate link binding key")

// Subject identifies a workload caller across cloud providers without coupling core to provider SDKs.
type Subject struct {
	Provider string
	NativeID pulumi.StringOutput
	Claims   map[string]pulumi.StringOutput
}

// PrincipalGrant holds a federated cloud IAM member resolved for an external workload Subject.
type PrincipalGrant struct {
	Provider string
	Member   pulumi.StringOutput
}

// IdentityBroker translates an external OIDC Subject into a target-cloud IAM member once per consumer.
type IdentityBroker interface {
	BrokerProvider() string
	ResolvePrincipal(ctx *pulumi.Context, consumer ResourceMeta, sub Subject) (PrincipalGrant, error)
}

// PlatformBrokerFactory builds default IdentityBroker instances from a platform ScopeRef for a consumer subject provider (e.g. "vercel", "k8s").
type PlatformBrokerFactory func(ctx *pulumi.Context, plat *ScopeRef, subjectProvider string) []IdentityBroker

// RegisterPlatformBrokerFactory registers a provider's platform IdentityBroker factory (called in provider init()).
func RegisterPlatformBrokerFactory(name string, fn PlatformBrokerFactory) {
	if strings.TrimSpace(name) == "" || fn == nil {
		return
	}
	brokerFactoryMu.Lock()
	defer brokerFactoryMu.Unlock()
	platformBrokerFactories[name] = fn
}

// AutoPlatformBrokers resolves all registered default IdentityBrokers from plat for subjectProvider in deterministic order.
func AutoPlatformBrokers(ctx *pulumi.Context, plat *ScopeRef, subjectProvider string) []IdentityBroker {
	if ctx == nil || plat == nil || strings.TrimSpace(subjectProvider) == "" {
		return nil
	}
	brokerFactoryMu.RLock()
	names := make([]string, 0, len(platformBrokerFactories))
	for k := range platformBrokerFactories {
		names = append(names, k)
	}
	slices.Sort(names)
	fns := make([]PlatformBrokerFactory, 0, len(names))
	for _, k := range names {
		fns = append(fns, platformBrokerFactories[k])
	}
	brokerFactoryMu.RUnlock()

	var out []IdentityBroker
	for _, fn := range fns {
		out = append(out, fn(ctx, plat, subjectProvider)...)
	}
	return out
}

// LinkGrantContext supplies consumer identity details and brokered cloud principals to linked resources.
type LinkGrantContext struct {
	Ctx          *pulumi.Context
	ConsumerName string
	ConsumerMeta ResourceMeta
	Environment  Environment
	Subject      Subject
	Principals   map[string]pulumi.StringOutput
	Brokers      []IdentityBroker
}

// LinkBindings carries default non-secret environment variables and secret bindings advertised by a linked Resource.
type LinkBindings struct {
	// Env holds default non-secret runtime environment variables exported by the linked resource.
	Env map[string]pulumi.StringOutput
	// Secrets holds default secret runtime environment variables exported by the linked resource.
	Secrets map[string]pulumi.StringOutput
}

// LinkResolution returns both resolved cloud IAM principals and merged default runtime env/secret bindings.
type LinkResolution struct {
	// Principals maps cloud provider keys (such as "gcp") to resolved IAM member outputs.
	Principals map[string]pulumi.StringOutput
	// Bindings holds merged default env and secret variables emitted by all linked resources.
	Bindings LinkBindings
}

// LinkDescriptor describes the attributes, stack exports, IAM/OIDC access grants, and default runtime bindings of a Resource.
type LinkDescriptor struct {
	Name         string
	Kind         string
	Attributes   map[string]pulumi.StringOutput
	StackExports map[string]pulumi.Input
	GrantAccess  func(LinkGrantContext) error
	Bindings     func(LinkGrantContext) (LinkBindings, error)
}

// ResolveLinks resolves brokered cloud principals, executes GrantAccess, and collects default runtime Bindings for every linked Resource.
func ResolveLinks(grantCtx LinkGrantContext, links []Resource) (LinkResolution, error) {
	if err := populatePrincipals(&grantCtx); err != nil {
		return LinkResolution{}, err
	}
	merged := LinkBindings{
		Env:     map[string]pulumi.StringOutput{},
		Secrets: map[string]pulumi.StringOutput{},
	}
	claimed := map[string]string{}
	for _, res := range links {
		if err := applySingleLink(grantCtx, res, &merged, claimed); err != nil {
			return LinkResolution{}, err
		}
	}
	return LinkResolution{
		Principals: grantCtx.Principals,
		Bindings:   merged,
	}, nil
}

// MergeLinkBindings overlays explicit caller Env and Secrets maps on top of link defaults so caller entries always win.
func MergeLinkBindings(
	bindings LinkBindings,
	callerEnv, callerSecrets map[string]pulumi.StringInput,
) (map[string]pulumi.StringOutput, map[string]pulumi.StringOutput) {
	plain := make(map[string]pulumi.StringOutput, len(bindings.Env)+len(callerEnv))
	secrets := make(map[string]pulumi.StringOutput, len(bindings.Secrets)+len(callerSecrets))
	maps.Copy(plain, bindings.Env)
	for k, v := range bindings.Secrets {
		secrets[k] = pulumi.ToSecret(v).(pulumi.StringOutput)
	}
	for k, v := range callerEnv {
		plain[k] = v.ToStringOutput()
		delete(secrets, k)
	}
	for k, v := range callerSecrets {
		secrets[k] = pulumi.ToSecret(v.ToStringOutput()).(pulumi.StringOutput)
		delete(plain, k)
	}
	return plain, secrets
}

// PeerServiceBindings builds the standard <NAME>_URL default binding for a linked peer ServiceResource.
func PeerServiceBindings(name string, url pulumi.StringOutput) LinkBindings {
	prefix := sanitizeEnvVarPrefix(name)
	if prefix == "" || !isStringOutputSet(url) {
		return LinkBindings{}
	}
	return LinkBindings{
		Env: map[string]pulumi.StringOutput{
			prefix + "_URL": url,
		},
	}
}

// Private helpers ------------------------------------------------------------

var (
	brokerFactoryMu         sync.RWMutex
	platformBrokerFactories = map[string]PlatformBrokerFactory{}
)

func applySingleLink(
	grantCtx LinkGrantContext,
	res Resource,
	merged *LinkBindings,
	claimed map[string]string,
) error {
	if res == nil {
		return nil
	}
	desc := res.Link()
	if desc.GrantAccess != nil && grantCtx.Ctx != nil {
		if err := desc.GrantAccess(grantCtx); err != nil {
			return err
		}
	}
	if desc.Bindings == nil {
		return nil
	}
	lb, err := desc.Bindings(grantCtx)
	if err != nil {
		return err
	}
	if err := mergeBindingMap(desc.Name, lb.Env, merged.Env, claimed, false); err != nil {
		return err
	}
	return mergeBindingMap(desc.Name, lb.Secrets, merged.Secrets, claimed, true)
}

func mergeBindingMap(
	resName string,
	src map[string]pulumi.StringOutput,
	dst map[string]pulumi.StringOutput,
	claimed map[string]string,
	asSecret bool,
) error {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		val := src[k]
		if !isStringOutputSet(val) {
			continue
		}
		targetKey, err := resolveBindingTargetKey(resName, k, claimed)
		if err != nil {
			return err
		}
		claimed[targetKey] = resName
		if asSecret {
			dst[targetKey] = pulumi.ToSecret(val).(pulumi.StringOutput)
		} else {
			dst[targetKey] = val
		}
	}
	return nil
}

func resolveBindingTargetKey(resName, key string, claimed map[string]string) (string, error) {
	if _, exists := claimed[key]; !exists {
		return key, nil
	}
	prefix := sanitizeEnvVarPrefix(resName)
	if prefix == "" || strings.HasPrefix(key, prefix+"_") {
		return "", fmt.Errorf("%w: %q (resource %q)", ErrDuplicateLinkBinding, key, resName)
	}
	prefixed := prefix + "_" + key
	if _, exists := claimed[prefixed]; exists {
		return "", fmt.Errorf("%w: %q (resource %q)", ErrDuplicateLinkBinding, prefixed, resName)
	}
	return prefixed, nil
}

func isStringOutputSet(out pulumi.StringOutput) bool {
	return !reflect.ValueOf(out).IsZero()
}

func populatePrincipals(grantCtx *LinkGrantContext) error {
	if grantCtx.Principals == nil {
		grantCtx.Principals = map[string]pulumi.StringOutput{}
	}
	if grantCtx.Subject.Provider != "" {
		if _, exists := grantCtx.Principals[grantCtx.Subject.Provider]; !exists {
			grantCtx.Principals[grantCtx.Subject.Provider] = grantCtx.Subject.NativeID
		}
	}
	if grantCtx.Ctx == nil || grantCtx.Subject.Provider == "" {
		return nil
	}
	for _, broker := range grantCtx.Brokers {
		if err := runSingleBroker(grantCtx, broker); err != nil {
			return err
		}
	}
	return nil
}

func runSingleBroker(grantCtx *LinkGrantContext, broker IdentityBroker) error {
	if broker == nil {
		return nil
	}
	target := broker.BrokerProvider()
	if _, exists := grantCtx.Principals[target]; exists {
		return nil
	}
	grant, err := broker.ResolvePrincipal(grantCtx.Ctx, grantCtx.ConsumerMeta, grantCtx.Subject)
	if err != nil {
		return err
	}
	grantCtx.Principals[target] = grant.Member
	return nil
}
