package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"time"

	gcs "cloud.google.com/go/storage"
	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/storage"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/iterator"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var (
	_ core.StatefulResource = (*Bucket)(nil)
	_ core.Resource         = (*BucketRef)(nil)
)

func init() {
	core.RegisterRemoteGrantHandler("gcp-bucket", grantRemoteBucketAccess)
}

// BucketCORSRule configures direct browser uploads or reads on a GCS bucket.
type BucketCORSRule struct {
	Origins         []string
	Methods         []string
	ResponseHeaders []string
	MaxAgeSeconds   int
}

// BucketArgs configures a Google Cloud Storage Bucket component.
type BucketArgs struct {
	// ProjectName overrides the OpenBase logical application slug used in naming and labels (defaults to ctx.Project(); does not select a GCP project).
	ProjectName string
	Repo        string
	Environment string
	Kind        string
	// Branch configures cross-environment data lineage and eager seeding bounds (defaults to preview-* <- dev; pass Disabled: true to always start empty).
	Branch *core.BranchConfig
	Backup *bool
	Links  []core.Resource
	// Account optionally supplies a legacy fallback GCP project only when Project is nil.
	//
	// Deprecated: Pass Project (gcp.LookupProject(shared, "gcp")) so product buckets target the product's own GCP project (tracked for removal in DIFF-453).
	Account AccountInput
	// Project links the product's shared gcp.Project (or gcp.LookupProject(shared, "gcp")) so the bucket is provisioned in the product's dedicated Google Cloud project (never falling back to Account when set).
	Project         ProjectInput
	GCPProject      pulumi.StringPtrInput
	BucketNamespace string
	Location        string
	StorageClass    string
	// Seed optionally configures eager bucket object seeding (temporary shim for difflab-io; tracked in DIFF-451/DIFF-452/DIFF-453).
	//
	// Deprecated: Use Branch (*core.BranchConfig) with Branch.Seed (*core.SeedLimits) instead.
	Seed         *core.SeedConfig //nolint:staticcheck // Temporary compatibility shim for difflab-io (DIFF-451).
	CORS         []BucketCORSRule
	ExtraLabels  map[string]string
	ForceDestroy *bool
}

// Bucket is the provisioned GCS bucket handle with tier-aware backups, protection, and infra-level BranchFrom seeding.
type Bucket struct {
	pulumi.ResourceState
	core.StatefulMeta

	Bucket     *storage.Bucket
	SeedHook   *pulumi.ResourceHook
	SeedSource pulumi.StringOutput
	BucketName pulumi.StringOutput
	BucketURL  pulumi.StringOutput
}

// BucketRef provides typed, linkable cross-stack access to a gcp.Bucket exported in another stack's openbaseManifest.
type BucketRef struct {
	pulumi.ResourceState

	Name       string
	BucketName pulumi.StringOutput
	BucketURL  pulumi.StringOutput
	GCPProject pulumi.StringOutput
}

// LookupBucket resolves a linkable gcp.Bucket by alias name from an infra/shared or openbase.LookupEnv ScopeRef.
func LookupBucket(scope *core.ScopeRef, name string) *BucketRef {
	if scope == nil {
		return nil
	}
	alias := []string{name}
	return &BucketRef{
		Name:       name,
		BucketName: scope.ManifestAttr("gcp-bucket", alias, "bucketName"),
		BucketURL:  scope.ManifestAttr("gcp-bucket", alias, "bucketUrl"),
		GCPProject: scope.ManifestAttr("gcp-bucket", alias, "gcpProject"),
	}
}

// OpenBaseMeta returns minimal metadata for the looked-up bucket handle.
func (r *BucketRef) OpenBaseMeta() core.ResourceMeta {
	return core.ResourceMeta{Name: r.Name, Kind: "gcp-bucket", Stateful: true}
}

// Link returns the IAM grant and STORAGE_BUCKET / STORAGE_BUCKET_URL bindings for the looked-up bucket.
func (r *BucketRef) Link() core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: r.Name,
		Kind: "gcp-bucket",
		Attributes: map[string]pulumi.StringOutput{
			"bucketName": r.BucketName,
			"bucketUrl":  r.BucketURL,
			"gcpProject": r.GCPProject,
		},
		GrantAccess: func(g core.LinkGrantContext) error {
			return grantNamedBucketAccess(r.Name, r.BucketName, g)
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			return core.LinkBindings{
				Env: map[string]pulumi.StringOutput{
					"STORAGE_BUCKET":     r.BucketName,
					"STORAGE_BUCKET_URL": r.BucketURL,
				},
			}, nil
		},
	}
}

// NewBucket provisions a Google Cloud Storage Bucket satisfying core.StatefulResource.
func NewBucket(ctx *pulumi.Context, name string, args *BucketArgs, opts ...pulumi.ResourceOption) (*Bucket, error) {
	if args == nil {
		args = &BucketArgs{}
	}
	spec := *args
	branchCfg := resolveBucketBranchConfig(ctx, spec)
	spec.GCPProject, _ = resolveProductGCPProjectWithDefaultShared(ctx, spec.Environment, spec.GCPProject, spec.Project, spec.Account) //nolint:staticcheck // Temporary Account compatibility shim (DIFF-453).
	res := &Bucket{}
	meta, err := core.InitStateful(ctx, "openbase:gcp:Bucket", "gcp-bucket", res, &res.StatefulMeta, core.StatefulSpec{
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
	bucketName, err := core.BucketName(meta.Project, meta.Environment, name, spec.BucketNamespace)
	if err != nil {
		return nil, err
	}
	seedSource, seedHook, err := registerBucketSeedHook(ctx, name, bucketName, meta, spec, branchCfg, res)
	if err != nil {
		return nil, err
	}
	bkt, err := createGCSBucket(ctx, name, bucketName, meta, spec, seedHook, res)
	if err != nil {
		return nil, err
	}
	res.Bucket = bkt
	res.SeedHook = seedHook
	res.SeedSource = seedSource
	res.BucketName = bkt.Name
	res.BucketURL = bkt.Url
	res.PublishLink(ctx, buildBucketLink(name, meta, spec, res))
	return res, registerBucketOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

const sevenDaysSeconds = 604800

func resolveBucketBranchConfig(ctx *pulumi.Context, spec BucketArgs) core.ResolvedBranch {
	env, err := core.ResolveEnvironment(ctx, spec.Environment)
	if err != nil {
		return core.ResolvedBranch{}
	}
	resolved := core.ResolveBranchConfig(ctx, env, core.ResolveProject(ctx, spec.ProjectName), spec.Branch, core.BranchDefaults{
		StageFromProd:  false,
		PreviewFromDev: true,
	})
	if spec.Seed != nil && !resolved.Disabled {
		if spec.Branch == nil || spec.Branch.Seed == nil {
			resolved.SeedDisabled = spec.Seed.Disabled
			resolved.MaxObjects = spec.Seed.MaxObjects
			resolved.MaxBytes = spec.Seed.MaxBytes
		}
		if resolved.Source == nil && spec.Seed.Source != nil {
			resolved.Source = spec.Seed.Source
		}
	}
	return resolved
}

func registerBucketSeedHook(
	ctx *pulumi.Context,
	name, dstBucket string,
	meta core.ResourceMeta,
	spec BucketArgs,
	branchCfg core.ResolvedBranch,
	res *Bucket,
) (pulumi.StringOutput, *pulumi.ResourceHook, error) {
	if meta.BranchFrom == "" || branchCfg.Disabled || branchCfg.SeedDisabled {
		return pulumi.String("").ToStringOutput(), nil, nil
	}
	srcOut, err := resolveSeedSourceBucket(ctx, name, meta, spec, branchCfg)
	if err != nil {
		return pulumi.StringOutput{}, nil, err
	}
	if !core.HasLiveMonitor() {
		return srcOut, nil, nil
	}
	ready := make(chan string, 1)
	var once sync.Once
	srcOut.ApplyT(func(v string) string {
		once.Do(func() { ready <- strings.TrimSpace(v) })
		return v
	})
	limits := gcsSeedLimits{
		maxObjects: branchCfg.MaxObjects,
		maxBytes:   branchCfg.MaxBytes,
	}
	hookName := fmt.Sprintf("%s-%s-seed", meta.CanonicalName, name)
	hook, err := ctx.RegisterResourceHook(hookName, func(args *pulumi.ResourceHookArgs) error {
		return runBucketSeedHook(ctx, res, dstBucket, <-ready, args, limits)
	}, nil)
	return srcOut, hook, err
}

func runBucketSeedHook(
	ctx *pulumi.Context,
	res *Bucket,
	dstBucket, src string,
	args *pulumi.ResourceHookArgs,
	limits gcsSeedLimits,
) error {
	dst := dstBucket
	if v, ok := args.NewOutputs["name"]; ok && v.IsString() && strings.TrimSpace(v.StringValue()) != "" {
		dst = v.StringValue()
	}
	if src == "" || src == dst {
		return nil
	}
	result, err := seedGCSBucket(context.Background(), src, dst, limits)
	if err != nil {
		return err
	}
	logGCPJSON(ctx, res, "INFO", "openbase.gcp.seed", "gcp.bucket.seed.completed", map[string]any{
		"src_bucket":     src,
		"dst_bucket":     dst,
		"copied_objects": result.copiedObjects,
		"copied_bytes":   result.copiedBytes,
	})
	return nil
}

func logGCPJSON(ctx *pulumi.Context, res pulumi.Resource, level, logger, message string, fields map[string]any) {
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

func resolveSeedSourceBucket(ctx *pulumi.Context, name string, meta core.ResourceMeta, spec BucketArgs, branchCfg core.ResolvedBranch) (pulumi.StringOutput, error) {
	if branchCfg.Source != nil {
		return branchCfg.Source.ToStringOutput(), nil
	}
	if branchCfg.StackRef != "" {
		ref, err := pulumi.NewStackReference(ctx, name+"-branch-ref", &pulumi.StackReferenceArgs{
			Name: pulumi.String(branchCfg.StackRef),
		})
		if err != nil {
			return pulumi.StringOutput{}, err
		}
		return core.ResolveParentAttr(ref, meta.Kind, name, "bucketName", "bucketName"), nil
	}
	derived, err := core.BucketName(meta.Project, meta.BranchFrom, name, spec.BucketNamespace)
	if err != nil {
		return pulumi.StringOutput{}, err
	}
	return pulumi.String(derived).ToStringOutput(), nil
}

func createGCSBucket(
	ctx *pulumi.Context,
	name, bucketName string,
	meta core.ResourceMeta,
	spec BucketArgs,
	seedHook *pulumi.ResourceHook,
	parent pulumi.Resource,
) (*storage.Bucket, error) {
	forceDestroy := !meta.Protected
	if spec.ForceDestroy != nil {
		forceDestroy = *spec.ForceDestroy
	}
	retention := 0
	if meta.Backup {
		retention = sevenDaysSeconds
	}
	bktArgs := &storage.BucketArgs{
		Project:                  spec.GCPProject,
		Name:                     pulumi.String(bucketName),
		Location:                 pulumi.String(defaultStr(spec.Location, "US")),
		StorageClass:             pulumi.String(defaultStr(spec.StorageClass, "STANDARD")),
		UniformBucketLevelAccess: pulumi.Bool(true),
		PublicAccessPrevention:   pulumi.String("enforced"),
		ForceDestroy:             pulumi.Bool(forceDestroy),
		Versioning:               &storage.BucketVersioningArgs{Enabled: pulumi.Bool(meta.Backup)},
		SoftDeletePolicy:         &storage.BucketSoftDeletePolicyArgs{RetentionDurationSeconds: pulumi.Int(retention)},
		Cors:                     buildBucketCORS(spec.CORS),
		Labels:                   core.GCPLabels(meta, spec.ExtraLabels),
	}
	childOpts := core.ChildOptions(parent, meta)
	if seedHook != nil {
		childOpts = append(childOpts, pulumi.ResourceHooks(&pulumi.ResourceHookBinding{
			AfterCreate: []*pulumi.ResourceHook{seedHook},
		}))
	}
	return storage.NewBucket(ctx, name+"-bkt", bktArgs, childOpts...)
}

func buildBucketCORS(rules []BucketCORSRule) storage.BucketCorArray {
	if len(rules) == 0 {
		return nil
	}
	out := make(storage.BucketCorArray, 0, len(rules))
	for _, r := range rules {
		maxAge := r.MaxAgeSeconds
		if maxAge == 0 {
			maxAge = 3600
		}
		out = append(out, &storage.BucketCorArgs{
			Origins:         pulumi.ToStringArray(r.Origins),
			Methods:         pulumi.ToStringArray(r.Methods),
			ResponseHeaders: pulumi.ToStringArray(r.ResponseHeaders),
			MaxAgeSeconds:   pulumi.Int(maxAge),
		})
	}
	return out
}

func buildBucketLink(name string, meta core.ResourceMeta, spec BucketArgs, res *Bucket) core.LinkDescriptor {
	attrs := map[string]pulumi.StringOutput{
		"bucketName": res.BucketName,
		"bucketUrl":  res.BucketURL,
	}
	if spec.GCPProject != nil {
		attrs["gcpProject"] = res.Bucket.Project
	}
	return core.LinkDescriptor{
		Name:       meta.Name,
		Kind:       meta.Kind,
		Attributes: attrs,
		StackExports: map[string]pulumi.Input{
			"bucketName": res.BucketName,
		},
		GrantAccess: func(g core.LinkGrantContext) error {
			return grantBucketAccess(name, res, g)
		},
		Bindings: func(core.LinkGrantContext) (core.LinkBindings, error) {
			env := map[string]pulumi.StringOutput{
				"STORAGE_BUCKET":     res.BucketName,
				"STORAGE_BUCKET_URL": res.BucketURL,
			}
			if spec.GCPProject != nil {
				env["GCP_PROJECT_ID"] = res.Bucket.Project
			}
			return core.LinkBindings{Env: env}, nil
		},
	}
}

func grantBucketAccess(name string, res *Bucket, g core.LinkGrantContext) error {
	member, ok := g.Principals["gcp"]
	if !ok || !isOutputSet(member) {
		return nil
	}
	consumerSlug := core.BoundedName(g.ConsumerName, 24)
	return bindBucketMember(g.Ctx, name+"-"+consumerSlug+"-gcp", res, member)
}

func grantRemoteBucketAccess(g core.LinkGrantContext, remote *core.RemoteResource) error {
	return grantNamedBucketAccess(remote.Name(), remote.Attr("bucketName"), g)
}

func grantNamedBucketAccess(resName string, bktName pulumi.StringOutput, g core.LinkGrantContext) error {
	member, ok := g.Principals["gcp"]
	if !ok || !isOutputSet(member) || g.Ctx == nil || !isOutputSet(bktName) {
		return nil
	}
	slug := core.BoundedName(resName+"-"+g.ConsumerName, 36)
	_, err := storage.NewBucketIAMMember(g.Ctx, slug+"-remote-admin", &storage.BucketIAMMemberArgs{
		Bucket: bktName,
		Role:   pulumi.String("roles/storage.objectAdmin"),
		Member: member,
	})
	return err
}

func bindBucketMember(
	ctx *pulumi.Context,
	prefix string,
	res *Bucket,
	member pulumi.StringInput,
) error {
	_, err := storage.NewBucketIAMMember(ctx, prefix+"-admin", &storage.BucketIAMMemberArgs{
		Bucket: res.BucketName,
		Role:   pulumi.String("roles/storage.objectAdmin"),
		Member: member,
	}, pulumi.Parent(res))
	return err
}

func registerBucketOutputs(ctx *pulumi.Context, meta core.ResourceMeta, res *Bucket) error {
	return ctx.RegisterResourceOutputs(res, pulumi.Map{
		"canonicalName": pulumi.String(meta.CanonicalName),
		"bucketName":    res.BucketName,
		"bucketUrl":     res.BucketURL,
		"branchFrom":    pulumi.String(meta.BranchFrom.String()),
	})
}

func isOutputSet(out pulumi.StringOutput) bool {
	return !reflect.ValueOf(out).IsZero()
}

const (
	defaultSeedMaxObjects = 500
	defaultSeedMaxBytes   = int64(100 << 20)
	seedWorkerCount       = 8
)

type gcsSeedLimits struct {
	maxObjects int
	maxBytes   int64
}

func (l gcsSeedLimits) normalized() gcsSeedLimits {
	if l.maxObjects <= 0 {
		l.maxObjects = defaultSeedMaxObjects
	}
	if l.maxBytes <= 0 {
		l.maxBytes = defaultSeedMaxBytes
	}
	return l
}

type gcsSeedResult struct {
	copiedObjects int
	copiedBytes   int64
}

type gcsObjectMeta struct {
	name        string
	size        int64
	contentType string
}

type gcsSeedBackend interface {
	listObjects(ctx context.Context, bucket string) ([]gcsObjectMeta, error)
	copyObject(ctx context.Context, srcBucket, dstBucket string, obj gcsObjectMeta) error
}

type liveGCSSeedBackend struct {
	client *gcs.Client
}

func (b *liveGCSSeedBackend) listObjects(ctx context.Context, bucket string) ([]gcsObjectMeta, error) {
	it := b.client.Bucket(bucket).Objects(ctx, nil)
	var out []gcsObjectMeta
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("gcp: list objects in %s: %w", bucket, err)
		}
		out = append(out, gcsObjectMeta{name: attrs.Name, size: attrs.Size, contentType: attrs.ContentType})
	}
}

func (b *liveGCSSeedBackend) copyObject(ctx context.Context, srcBucket, dstBucket string, obj gcsObjectMeta) error {
	copier := b.client.Bucket(dstBucket).Object(obj.name).CopierFrom(b.client.Bucket(srcBucket).Object(obj.name))
	if obj.contentType != "" {
		copier.ContentType = obj.contentType
	}
	if _, err := copier.Run(ctx); err != nil {
		return fmt.Errorf("gcp: copy %s/%s -> %s/%s: %w", srcBucket, obj.name, dstBucket, obj.name, err)
	}
	return nil
}

func seedGCSBucket(ctx context.Context, srcBucket, dstBucket string, limits gcsSeedLimits) (gcsSeedResult, error) {
	client, err := gcs.NewClient(ctx)
	if err != nil {
		return gcsSeedResult{}, fmt.Errorf("gcp: init storage client for seeding: %w", err)
	}
	defer func() { _ = client.Close() }()
	return seedGCSBucketWithBackend(ctx, &liveGCSSeedBackend{client: client}, srcBucket, dstBucket, limits)
}

func seedGCSBucketWithBackend(
	ctx context.Context,
	backend gcsSeedBackend,
	srcBucket, dstBucket string,
	limits gcsSeedLimits,
) (gcsSeedResult, error) {
	src, dst := strings.TrimSpace(srcBucket), strings.TrimSpace(dstBucket)
	if src == "" || dst == "" || src == dst {
		return gcsSeedResult{}, nil
	}
	lim := limits.normalized()
	objs, err := backend.listObjects(ctx, src)
	if err != nil {
		return gcsSeedResult{}, err
	}
	var totalBytes int64
	for _, o := range objs {
		totalBytes += o.size
	}
	if len(objs) > lim.maxObjects {
		return gcsSeedResult{}, fmt.Errorf("gcp: seed source %s has %d objects, exceeding SeedMaxObjects (%d)", src, len(objs), lim.maxObjects)
	}
	if totalBytes > lim.maxBytes {
		return gcsSeedResult{}, fmt.Errorf("gcp: seed source %s has %d bytes, exceeding SeedMaxBytes (%d)", src, totalBytes, lim.maxBytes)
	}
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(seedWorkerCount)
	for _, obj := range objs {
		g.Go(func() error { return backend.copyObject(gCtx, src, dst, obj) })
	}
	if err := g.Wait(); err != nil {
		return gcsSeedResult{}, err
	}
	return gcsSeedResult{copiedObjects: len(objs), copiedBytes: totalBytes}, nil
}
