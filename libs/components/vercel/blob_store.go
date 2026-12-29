package vercel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	vercelprov "github.com/pulumiverse/pulumi-vercel/sdk/v5/go/vercel"
	"golang.org/x/sync/errgroup"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatefulResource = (*BlobStore)(nil)
	_ core.Resource         = (*BlobStoreRef)(nil)
)

// BlobStoreArgs configures a per-environment Vercel BlobStore component with automatic token resolution and infra-level BranchConfig seeding.
type BlobStoreArgs struct {
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	// Branch configures unified cross-environment data lineage and eager seeding bounds (defaults to preview-* <- dev; pass Disabled: true to always start empty).
	Branch *core.BranchConfig
	// BranchFrom is the deprecated flat parent environment override.
	//
	// Deprecated: Use Branch (*core.BranchConfig) instead.
	BranchFrom string
	// BranchStackRef is the deprecated flat parent stack reference override.
	//
	// Deprecated: Use Branch.StackRef instead.
	BranchStackRef           string
	Backup                   *bool
	Links                    []core.Resource
	Project                  ProjectInput
	VercelProjectID          pulumi.StringInput
	TeamID                   string
	Access                   string
	Region                   string
	EnableDevEnvironment     bool
	SkipStageEnvironment     bool
	DevCustomEnvironmentID   pulumi.StringInput
	StageCustomEnvironmentID pulumi.StringInput
	// APIToken optionally supplies the Vercel API token for resolving BLOB_READ_WRITE_TOKEN; falls back to vercel:apiToken or VERCEL_API_TOKEN.
	APIToken pulumi.StringInput
	// BlobReadWriteToken optionally overrides automatic token resolution for this store.
	BlobReadWriteToken pulumi.StringInput
	// Seed optionally configures eager BranchFrom blob seeding (disabled flag, source token override, and object/byte caps).
	//
	// Deprecated: Use Branch (*core.BranchConfig) with Branch.Seed (*core.SeedLimits) instead.
	Seed *core.SeedConfig //nolint:staticcheck // Deprecated compatibility shim for existing stacks.
}

// BlobStore is the provisioned per-environment Vercel Blob store handle with isolated storage, resolved token, and BranchFrom seeding.
type BlobStore struct {
	pulumi.ResourceState
	core.StatefulMeta

	Store              *vercelprov.BlobStore
	Connection         *vercelprov.BlobProjectConnection
	SeedHook           *pulumi.ResourceHook
	DevTokenEnvVar     *vercelprov.ProjectEnvironmentVariable
	DevBaseURLEnvVar   *vercelprov.ProjectEnvironmentVariable
	StageTokenEnvVar   *vercelprov.ProjectEnvironmentVariable
	StageBaseURLEnvVar *vercelprov.ProjectEnvironmentVariable
	StoreID            pulumi.StringOutput
	BlobBaseURL        pulumi.StringOutput
	BlobReadWriteToken pulumi.StringOutput
	SeedSourceToken    pulumi.StringOutput
}

// BlobStoreRef provides typed, linkable cross-stack access to a vercel.BlobStore exported in another stack's openbaseManifest.
type BlobStoreRef struct {
	pulumi.ResourceState

	Name               string
	StoreID            pulumi.StringOutput
	BlobBaseURL        pulumi.StringOutput
	BlobReadWriteToken pulumi.StringOutput
}

// LookupBlobStore resolves a linkable vercel.BlobStore by alias name from an openbase.LookupEnv ScopeRef.
func LookupBlobStore(scope *core.ScopeRef, name string) *BlobStoreRef {
	if scope == nil {
		return nil
	}
	alias := []string{name}
	return &BlobStoreRef{
		Name:               name,
		StoreID:            scope.ManifestAttr("vercel-blob", alias, "blobStoreId", "blobStoreId"),
		BlobBaseURL:        scope.ManifestAttr("vercel-blob", alias, "blobBaseUrl"),
		BlobReadWriteToken: pulumi.ToSecret(scope.ManifestAttr("vercel-blob", alias, "blobReadWriteToken")).(pulumi.StringOutput),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up BlobStore handle.
func (r *BlobStoreRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "vercel-blob", Stateful: true}
}

// Link returns the BLOB_BASE_URL and BLOB_READ_WRITE_TOKEN bindings for the looked-up BlobStore.
func (r *BlobStoreRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "vercel-blob",
		Attributes: map[string]pulumi.StringOutput{
			"storeId":            r.StoreID,
			"blobStoreId":        r.StoreID,
			"blobBaseUrl":        r.BlobBaseURL,
			"blobReadWriteToken": r.BlobReadWriteToken,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"BLOB_BASE_URL": r.BlobBaseURL,
				},
				Secrets: map[string]pulumi.StringOutput{
					"BLOB_READ_WRITE_TOKEN": r.BlobReadWriteToken,
				},
			}, nil
		},
	}
}

// NewBlobStore provisions a dedicated per-environment Vercel BlobStore satisfying core.StatefulResource.
func NewBlobStore(ctx *pulumi.Context, name string, args *BlobStoreArgs, opts ...pulumi.ResourceOption) (*BlobStore, error) {
	if args == nil {
		args = &BlobStoreArgs{}
	}
	spec := *args
	branchCfg := resolveBlobBranchConfig(ctx, spec)
	res := &BlobStore{}
	meta, err := core.InitStateful(ctx, "openbase:vercel:BlobStore", "vercel-blob", res, &res.StatefulMeta, core.StatefulSpec{
		Name:        name,
		Project:     spec.ProjectName,
		Repo:        spec.Repo,
		Environment: spec.Environment,
		Kind:        spec.Kind,
		BranchFrom:  branchCfg.From,
		Backup:      spec.Backup,
		Links:       spec.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	branchCfg.StackRef = core.DefaultBranchStackRef(ctx, meta.Project, meta.BranchFrom.String(), branchCfg.StackRef)
	if err := provisionBlobStore(ctx, name, meta, spec, branchCfg, res); err != nil {
		return nil, err
	}
	res.PublishLink(ctx, buildBlobLink(meta, res))
	return res, registerBlobOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

func resolveBlobBranchConfig(ctx *pulumi.Context, spec BlobStoreArgs) core.ResolvedBranch {
	env, err := core.ResolveEnvironment(ctx, spec.Environment)
	if err != nil {
		return core.ResolvedBranch{From: spec.BranchFrom, StackRef: spec.BranchStackRef}
	}
	return core.ResolveBranchConfig(ctx, env, core.ResolveProject(ctx, spec.ProjectName), spec.Branch, core.LegacyBranchInputs{
		BranchFrom: spec.BranchFrom,
		StackRef:   spec.BranchStackRef,
		Seed:       spec.Seed,
	}, core.BranchDefaults{
		StageFromProd:  false,
		PreviewFromDev: true,
	})
}

type resolvedBlobRefs struct {
	projectID  pulumi.StringOutput
	teamID     pulumi.StringOutput
	devEnvID   pulumi.StringOutput
	stageEnvID pulumi.StringOutput
}

func provisionBlobStore(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	branchCfg core.ResolvedBranch,
	res *BlobStore,
) error {
	refs := resolveBlobRefs(spec)
	apiToken := resolveVercelAPIToken(ctx, spec.APIToken)

	seedSrcTok, err := resolveBlobSeedSourceToken(ctx, name, meta, branchCfg)
	if err != nil {
		return err
	}
	res.SeedSourceToken = seedSrcTok

	envPrefix := blobConnectionEnvVarPrefix(meta.Environment, name)
	envKey := envPrefix + "_READ_WRITE_TOKEN"

	store, err := createDedicatedBlobStore(ctx, name, meta, spec, refs, res)
	if err != nil {
		return err
	}
	res.Store = store
	res.StoreID = store.ID().ToStringOutput()
	res.BlobBaseURL = DeriveBlobBaseURL(store.ID())

	seedHook, err := registerBlobSeedHook(ctx, name, meta, spec, branchCfg, refs, apiToken, envKey, seedSrcTok, res)
	if err != nil {
		return err
	}
	res.SeedHook = seedHook

	conn, err := connectBlobStoreToProject(ctx, name, meta, spec, refs, store, envPrefix, seedHook, res)
	if err != nil {
		return err
	}
	res.Connection = conn

	res.BlobReadWriteToken = resolveBlobTokenOutput(ctx, spec, refs, apiToken, conn, envKey, res)

	if err := propagateDevBlobEnv(ctx, name, meta, spec, refs, res); err != nil {
		return err
	}
	return propagateStageBlobEnv(ctx, name, meta, spec, refs, res)
}

func resolveBlobRefs(spec BlobStoreArgs) resolvedBlobRefs {
	var refs resolvedBlobRefs
	if spec.VercelProjectID != nil {
		refs.projectID = spec.VercelProjectID.ToStringOutput()
	}
	if tid := strings.TrimSpace(spec.TeamID); tid != "" {
		refs.teamID = pulumi.String(tid).ToStringOutput()
	}
	if spec.DevCustomEnvironmentID != nil {
		refs.devEnvID = spec.DevCustomEnvironmentID.ToStringOutput()
	}
	if spec.StageCustomEnvironmentID != nil {
		refs.stageEnvID = spec.StageCustomEnvironmentID.ToStringOutput()
	}
	applyProjectBlobRefs(&refs, spec.Project)
	if !isOutSet(refs.teamID) {
		refs.teamID = pulumi.String("").ToStringOutput()
	}
	return refs
}

func applyProjectBlobRefs(refs *resolvedBlobRefs, proj ProjectInput) {
	if proj == nil {
		return
	}
	pv := proj.vercelProjectValues()
	fillIfUnset(&refs.projectID, pv.projectID)
	fillIfUnset(&refs.teamID, pv.teamID)
	fillIfUnset(&refs.devEnvID, pv.devCustomEnvironmentID)
	fillIfUnset(&refs.stageEnvID, pv.stageCustomEnvironmentID)
}

func fillIfUnset(dst *pulumi.StringOutput, src pulumi.StringOutput) {
	if !isOutSet(*dst) && isOutSet(src) {
		*dst = src
	}
}

func blobConnectionEnvVarPrefix(env core.Environment, name string) string {
	if env == core.EnvProd {
		return "BLOB"
	}
	raw := fmt.Sprintf("OB_%s_%s_BLOB", env.String(), name)
	var b strings.Builder
	for _, r := range strings.ToUpper(raw) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func blobConnectionEnvironments(env core.Environment) []string {
	if env == core.EnvProd {
		return []string{"production"}
	}
	return []string{"development"}
}

func createDedicatedBlobStore(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	refs resolvedBlobRefs,
	res *BlobStore,
) (*vercelprov.BlobStore, error) {
	return vercelprov.NewBlobStore(ctx, name+"-store", &vercelprov.BlobStoreArgs{
		Name:   pulumi.String(core.BoundedName(meta.CanonicalName, 52)),
		Access: pulumi.String(defaultVercelStr(spec.Access, "public")),
		Region: pulumi.String(defaultVercelStr(spec.Region, "iad1")),
		TeamId: nonEmptyStringPtrOutput(refs.teamID),
	}, core.ChildOptions(res, meta)...)
}

func connectBlobStoreToProject(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	refs resolvedBlobRefs,
	store *vercelprov.BlobStore,
	envPrefix string,
	seedHook *pulumi.ResourceHook,
	res *BlobStore,
) (*vercelprov.BlobProjectConnection, error) {
	if !isOutSet(refs.projectID) {
		return nil, nil
	}
	opts := []pulumi.ResourceOption{pulumi.Parent(res)}
	if seedHook != nil {
		opts = append(opts, pulumi.ResourceHooks(&pulumi.ResourceHookBinding{
			AfterCreate: []*pulumi.ResourceHook{seedHook},
		}))
	}
	return vercelprov.NewBlobProjectConnection(ctx, name+"-conn", &vercelprov.BlobProjectConnectionArgs{
		BlobStoreId:  store.ID(),
		ProjectId:    refs.projectID,
		TeamId:       nonEmptyStringPtrOutput(refs.teamID),
		EnvVarPrefix: pulumi.String(envPrefix),
		Environments: pulumi.ToStringArray(blobConnectionEnvironments(meta.Environment)),
	}, opts...)
}

func resolveBlobTokenOutput(
	ctx *pulumi.Context,
	spec BlobStoreArgs,
	refs resolvedBlobRefs,
	apiToken pulumi.StringOutput,
	conn *vercelprov.BlobProjectConnection,
	envKey string,
	res *BlobStore,
) pulumi.StringOutput {
	if spec.BlobReadWriteToken != nil {
		return pulumi.ToSecret(spec.BlobReadWriteToken.ToStringOutput()).(pulumi.StringOutput)
	}
	if ctx.DryRun() || conn == nil || !isOutSet(refs.projectID) || !core.HasLiveMonitor() {
		return pulumi.ToSecret(pulumi.String("")).(pulumi.StringOutput)
	}
	out := pulumi.All(conn.ID(), refs.projectID, refs.teamID, apiToken).ApplyTWithContext(
		context.Background(),
		func(goCtx context.Context, vs []any) (string, error) {
			projID := strings.TrimSpace(vs[1].(string))
			teamID := strings.TrimSpace(vs[2].(string))
			tok := strings.TrimSpace(vs[3].(string))
			if projID == "" || tok == "" {
				return "", nil
			}
			rwTok, err := fetchVercelBlobToken(goCtx, "", tok, teamID, projID, envKey)
			if err == nil {
				logVercelJSON(ctx, res, "INFO", "openbase.vercel.blob", "vercel.blob.token.resolved", map[string]any{
					"project_id": projID,
					"env_key":    envKey,
				})
			}
			return rwTok, err
		},
	).(pulumi.StringOutput)
	return pulumi.ToSecret(out).(pulumi.StringOutput)
}

func resolveBlobSeedSourceToken(ctx *pulumi.Context, name string, meta core.ResourceMeta, branchCfg core.ResolvedBranch) (pulumi.StringOutput, error) {
	if meta.BranchFrom == "" || branchCfg.Disabled || branchCfg.SeedDisabled {
		return pulumi.ToSecret(pulumi.String("")).(pulumi.StringOutput), nil
	}
	if branchCfg.Source != nil {
		return pulumi.ToSecret(branchCfg.Source.ToStringOutput()).(pulumi.StringOutput), nil
	}
	if branchCfg.StackRef != "" {
		ref, err := pulumi.NewStackReference(ctx, name+"-branch-ref", &pulumi.StackReferenceArgs{
			Name: pulumi.String(branchCfg.StackRef),
		})
		if err != nil {
			return pulumi.StringOutput{}, err
		}
		return pulumi.ToSecret(core.ResolveParentAttr(ref, meta.Kind, name, "blobReadWriteToken", "blobReadWriteToken")).(pulumi.StringOutput), nil
	}
	return pulumi.ToSecret(pulumi.String("")).(pulumi.StringOutput), nil
}

func registerBlobSeedHook(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	branchCfg core.ResolvedBranch,
	refs resolvedBlobRefs,
	apiToken pulumi.StringOutput,
	envKey string,
	seedSrcTok pulumi.StringOutput,
	res *BlobStore,
) (*pulumi.ResourceHook, error) {
	if meta.BranchFrom == "" || branchCfg.Disabled || branchCfg.SeedDisabled || !core.HasLiveMonitor() || !isOutSet(refs.projectID) {
		return nil, nil
	}
	type blobSeedInputs struct {
		srcTok   string
		projID   string
		teamID   string
		apiTok   string
		explicit string
	}
	explicitOut := pulumi.String("").ToStringOutput()
	if spec.BlobReadWriteToken != nil {
		explicitOut = spec.BlobReadWriteToken.ToStringOutput()
	}
	ready := make(chan blobSeedInputs, 1)
	var once sync.Once
	pulumi.All(seedSrcTok, refs.projectID, refs.teamID, apiToken, explicitOut).ApplyT(func(vs []any) string {
		once.Do(func() {
			ready <- blobSeedInputs{
				srcTok:   strings.TrimSpace(vs[0].(string)),
				projID:   strings.TrimSpace(vs[1].(string)),
				teamID:   strings.TrimSpace(vs[2].(string)),
				apiTok:   strings.TrimSpace(vs[3].(string)),
				explicit: strings.TrimSpace(vs[4].(string)),
			}
		})
		return ""
	})
	limits := blobSeedLimits{
		maxObjects: branchCfg.MaxObjects,
		maxBytes:   branchCfg.MaxBytes,
	}
	hookName := fmt.Sprintf("%s-%s-blob-seed", meta.CanonicalName, name)
	return ctx.RegisterResourceHook(hookName, func(_ *pulumi.ResourceHookArgs) error {
		in := <-ready
		return runBlobSeedHook(ctx, res, in.srcTok, in.explicit, in.apiTok, in.teamID, in.projID, envKey, limits)
	}, nil)
}

func runBlobSeedHook(
	ctx *pulumi.Context,
	res *BlobStore,
	srcTok, explicitTok, apiTok, teamID, projID, envKey string,
	limits blobSeedLimits,
) error {
	if srcTok == "" {
		return nil
	}
	dstTok := explicitTok
	if dstTok == "" {
		var err error
		dstTok, err = fetchVercelBlobToken(context.Background(), "", apiTok, teamID, projID, envKey)
		if err != nil {
			return err
		}
	}
	result, err := seedVercelBlobStore(context.Background(), "", srcTok, dstTok, limits)
	if err != nil {
		return err
	}
	logVercelJSON(ctx, res, "INFO", "openbase.vercel.blob", "vercel.blob.seed.completed", map[string]any{
		"copied_objects": result.copiedObjects,
		"copied_bytes":   result.copiedBytes,
	})
	return nil
}

func logVercelJSON(ctx *pulumi.Context, res pulumi.Resource, level, logger, message string, fields map[string]any) {
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      level,
		"logger":     logger,
		"message":    message,
	}
	maps.Copy(rec, fields)
	if raw, err := json.Marshal(rec); err == nil {
		_ = ctx.Log.Info(string(raw), &pulumi.LogArgs{Resource: res})
	}
}

func propagateDevBlobEnv(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	refs resolvedBlobRefs,
	res *BlobStore,
) error {
	hasDevCustom := spec.EnableDevEnvironment || (spec.Project != nil && spec.Project.vercelProjectValues().hasDevCustomEnv)
	if meta.Environment != core.EnvDev || !hasDevCustom || !isOutSet(refs.projectID) || !isOutSet(refs.devEnvID) {
		return nil
	}
	baseVar, tokVar, err := createCustomEnvBlobVars(ctx, name+"-dev", refs.projectID, refs.devEnvID, refs.teamID, res)
	if err != nil {
		return err
	}
	res.DevBaseURLEnvVar = baseVar
	res.DevTokenEnvVar = tokVar
	return nil
}

func propagateStageBlobEnv(
	ctx *pulumi.Context,
	name string,
	meta core.ResourceMeta,
	spec BlobStoreArgs,
	refs resolvedBlobRefs,
	res *BlobStore,
) error {
	if meta.Environment != core.EnvStage || spec.SkipStageEnvironment || !isOutSet(refs.projectID) || !isOutSet(refs.stageEnvID) {
		return nil
	}
	baseVar, tokVar, err := createCustomEnvBlobVars(ctx, name+"-stage", refs.projectID, refs.stageEnvID, refs.teamID, res)
	if err != nil {
		return err
	}
	res.StageBaseURLEnvVar = baseVar
	res.StageTokenEnvVar = tokVar
	return nil
}

func createCustomEnvBlobVars(
	ctx *pulumi.Context,
	prefix string,
	projectID, customEnvID, teamID pulumi.StringOutput,
	res *BlobStore,
) (*vercelprov.ProjectEnvironmentVariable, *vercelprov.ProjectEnvironmentVariable, error) {
	baseVar, err := vercelprov.NewProjectEnvironmentVariable(ctx, prefix+"-base-url", &vercelprov.ProjectEnvironmentVariableArgs{
		ProjectId:            projectID,
		TeamId:               nonEmptyStringPtrOutput(teamID),
		CustomEnvironmentIds: pulumi.StringArray{customEnvID},
		Key:                  pulumi.String("BLOB_BASE_URL"),
		Value:                res.BlobBaseURL,
		Sensitive:            pulumi.Bool(false),
	}, pulumi.Parent(res))
	if err != nil {
		return baseVar, nil, err
	}
	tokVar, err := vercelprov.NewProjectEnvironmentVariable(ctx, prefix+"-rw-token", &vercelprov.ProjectEnvironmentVariableArgs{
		ProjectId:            projectID,
		TeamId:               nonEmptyStringPtrOutput(teamID),
		CustomEnvironmentIds: pulumi.StringArray{customEnvID},
		Key:                  pulumi.String("BLOB_READ_WRITE_TOKEN"),
		Value:                res.BlobReadWriteToken,
		Sensitive:            pulumi.Bool(true),
	}, pulumi.Parent(res))
	return baseVar, tokVar, err
}

func buildBlobLink(meta core.ResourceMeta, res *BlobStore) core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"storeId":            res.StoreID,
			"blobStoreId":        res.StoreID,
			"blobBaseUrl":        res.BlobBaseURL,
			"blobReadWriteToken": res.BlobReadWriteToken,
		},
		StackExports: map[string]pulumi.Input{
			"blobStoreId":        res.StoreID,
			"blobBaseUrl":        res.BlobBaseURL,
			"blobReadWriteToken": res.BlobReadWriteToken,
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"BLOB_BASE_URL": res.BlobBaseURL,
				},
				Secrets: map[string]pulumi.StringOutput{
					"BLOB_READ_WRITE_TOKEN": res.BlobReadWriteToken,
				},
			}, nil
		},
	}
}

func registerBlobOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *BlobStore) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName":      pulumi.String(meta.CanonicalName),
		"storeId":            res.StoreID,
		"blobStoreId":        res.StoreID,
		"blobBaseUrl":        res.BlobBaseURL,
		"blobReadWriteToken": res.BlobReadWriteToken,
		"branchFrom":         pulumi.String(meta.BranchFrom.String()),
	})
}

func isOutSet(out pulumi.StringOutput) bool {
	return !reflect.ValueOf(out).IsZero()
}

const (
	defaultBlobAPIBaseURL     = "https://blob.vercel-storage.com"
	defaultBlobSeedMaxObjects = 500
	defaultBlobSeedMaxBytes   = int64(100 << 20)
	blobSeedWorkerCount       = 8
)

type blobSeedLimits struct {
	maxObjects int
	maxBytes   int64
}

func (l blobSeedLimits) normalized() blobSeedLimits {
	if l.maxObjects <= 0 {
		l.maxObjects = defaultBlobSeedMaxObjects
	}
	if l.maxBytes <= 0 {
		l.maxBytes = defaultBlobSeedMaxBytes
	}
	return l
}

type blobSeedResult struct {
	copiedObjects int
	copiedBytes   int64
}

type vercelBlobItem struct {
	URL         string `json:"url"`
	Pathname    string `json:"pathname"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType"`
}

func doVercelHTTP(ctx context.Context, client *http.Client, method, target, token string, headers map[string]string, body []byte) ([]byte, string, error) {
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bodyReader)
	if err != nil {
		return nil, "", err
	}
	if tok := strings.TrimSpace(token); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("%s %s: status %d: %s", method, target, resp.StatusCode, string(raw))
	}
	return raw, resp.Header.Get("Content-Type"), nil
}

func fetchVercelBlobToken(ctx context.Context, apiBaseURL, apiToken, teamID, projectID, envKey string) (string, error) {
	if strings.TrimSpace(apiToken) == "" || strings.TrimSpace(projectID) == "" || strings.TrimSpace(envKey) == "" {
		return "", errors.New("vercel: API token, project ID, and env key are required to resolve BLOB_READ_WRITE_TOKEN")
	}
	base := strings.TrimRight(defaultVercelStr(apiBaseURL, defaultVercelAPIBaseURL), "/")
	client := &http.Client{Timeout: 30 * time.Second}
	q := url.Values{"decrypt": {"true"}}
	if tid := strings.TrimSpace(teamID); tid != "" {
		q.Set("teamId", tid)
	}
	raw, _, err := doVercelHTTP(ctx, client, http.MethodGet, fmt.Sprintf("%s/v10/projects/%s/env?%s", base, url.PathEscape(projectID), q.Encode()), apiToken, nil, nil)
	if err != nil {
		return "", fmt.Errorf("vercel: list project env vars: %w", err)
	}
	return resolveBlobEnvValue(ctx, client, base, apiToken, teamID, projectID, envKey, raw)
}

func resolveBlobEnvValue(ctx context.Context, client *http.Client, base, apiToken, teamID, projectID, envKey string, raw []byte) (string, error) {
	var payload struct {
		Envs []struct {
			ID    string `json:"id"`
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"envs"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("vercel: parse project env vars: %w", err)
	}
	for _, ev := range payload.Envs {
		if ev.Key != envKey {
			continue
		}
		if strings.HasPrefix(ev.Value, "vercel_blob_rw_") {
			return ev.Value, nil
		}
		if ev.ID != "" {
			return fetchDecryptedProjectEnv(ctx, client, base, apiToken, teamID, projectID, ev.ID)
		}
	}
	return "", fmt.Errorf("vercel: env var %s not found on project %s", envKey, projectID)
}

func fetchDecryptedProjectEnv(ctx context.Context, client *http.Client, base, apiToken, teamID, projectID, envID string) (string, error) {
	target := fmt.Sprintf("%s/v9/projects/%s/env/%s", base, url.PathEscape(projectID), url.PathEscape(envID))
	if tid := strings.TrimSpace(teamID); tid != "" {
		target += "?" + url.Values{"teamId": {tid}}.Encode()
	}
	raw, _, err := doVercelHTTP(ctx, client, http.MethodGet, target, apiToken, nil, nil)
	if err != nil {
		return "", err
	}
	var detail struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return "", err
	}
	if detail.Value == "" {
		return "", fmt.Errorf("vercel: decrypted env %s returned empty value", envID)
	}
	return detail.Value, nil
}

func seedVercelBlobStore(ctx context.Context, blobBaseURL, srcToken, dstToken string, limits blobSeedLimits) (blobSeedResult, error) {
	srcTok, dstTok := strings.TrimSpace(srcToken), strings.TrimSpace(dstToken)
	if srcTok == "" || dstTok == "" || srcTok == dstTok {
		return blobSeedResult{}, nil
	}
	base := strings.TrimRight(defaultVercelStr(blobBaseURL, defaultBlobAPIBaseURL), "/")
	lim := limits.normalized()
	client := &http.Client{Timeout: 45 * time.Second}

	items, err := listVercelBlobs(ctx, client, base, srcTok)
	if err != nil {
		return blobSeedResult{}, err
	}
	var totalBytes int64
	for _, it := range items {
		totalBytes += it.Size
	}
	if len(items) > lim.maxObjects {
		return blobSeedResult{}, fmt.Errorf("vercel: seed source store has %d blobs, exceeding SeedMaxObjects (%d)", len(items), lim.maxObjects)
	}
	if totalBytes > lim.maxBytes {
		return blobSeedResult{}, fmt.Errorf("vercel: seed source store has %d bytes, exceeding SeedMaxBytes (%d)", totalBytes, lim.maxBytes)
	}
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(blobSeedWorkerCount)
	for _, item := range items {
		g.Go(func() error { return copyVercelBlob(gCtx, client, base, srcTok, dstTok, item) })
	}
	if err := g.Wait(); err != nil {
		return blobSeedResult{}, err
	}
	return blobSeedResult{copiedObjects: len(items), copiedBytes: totalBytes}, nil
}

func copyVercelBlob(ctx context.Context, client *http.Client, base, srcTok, dstTok string, item vercelBlobItem) error {
	data, respCT, err := doVercelHTTP(ctx, client, http.MethodGet, item.URL, srcTok, nil, nil)
	if err != nil {
		return fmt.Errorf("vercel: download seed blob %s: %w", item.Pathname, err)
	}
	headers := map[string]string{
		"x-api-version":       "7",
		"x-add-random-suffix": "0",
		"x-allow-overwrite":   "1",
		"x-content-type":      defaultVercelStr(item.ContentType, respCT),
	}
	_, _, err = doVercelHTTP(ctx, client, http.MethodPut, base+"/"+strings.TrimLeft(item.Pathname, "/"), dstTok, headers, data)
	return err
}

func listVercelBlobs(ctx context.Context, client *http.Client, base, rwToken string) ([]vercelBlobItem, error) {
	var all []vercelBlobItem
	for cursor := ""; ; {
		q := url.Values{"limit": {"1000"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		raw, _, err := doVercelHTTP(ctx, client, http.MethodGet, base+"?"+q.Encode(), rwToken, map[string]string{"x-api-version": "7"}, nil)
		if err != nil {
			return nil, fmt.Errorf("vercel: list blobs: %w", err)
		}
		var page struct {
			Blobs   []vercelBlobItem `json:"blobs"`
			HasMore bool             `json:"hasMore"`
			Cursor  string           `json:"cursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("vercel: parse blob list: %w", err)
		}
		all = append(all, page.Blobs...)
		if !page.HasMore || page.Cursor == "" {
			return all, nil
		}
		cursor = page.Cursor
	}
}
