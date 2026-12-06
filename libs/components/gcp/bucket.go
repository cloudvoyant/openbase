package gcp

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/pulumi/pulumi-gcp/sdk/v9/go/gcp/storage"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

var _ core.StatefulResource = (*Bucket)(nil)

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
	ProjectName     string
	Repo            string
	Environment     string
	Kind            string
	BranchFrom      string
	Backup          *bool
	Links           []core.Resource
	Account         AccountInput
	GCPProject      pulumi.StringPtrInput
	BucketNamespace string
	Location        string
	StorageClass    string
	BranchStackRef  string
	// Seed optionally configures eager BranchFrom object seeding (disabled flag, source override, and object/byte caps).
	Seed         *core.SeedConfig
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

// NewBucket provisions a Google Cloud Storage Bucket satisfying core.StatefulResource.
func NewBucket(ctx *pulumi.Context, name string, args *BucketArgs, opts ...pulumi.ResourceOption) (*Bucket, error) {
	if args == nil {
		args = &BucketArgs{}
	}
	spec := *args
	if env, err := core.ResolveEnvironment(ctx, spec.Environment); err == nil {
		spec.BranchFrom = core.DefaultBranchFrom(env, spec.BranchFrom, false)
	}
	if spec.Account != nil && spec.GCPProject == nil {
		acc := spec.Account.gcpAccountValues()
		if isOutputSet(acc.gcpProject) {
			spec.GCPProject = nonEmptyStrPtrOutput(acc.gcpProject)
		}
	}
	res := &Bucket{}
	meta, err := core.InitStateful(ctx, "openbase:gcp:Bucket", "gcp-bucket", res, &res.StatefulMeta, core.StatefulSpec{
		Name:        name,
		Project:     spec.ProjectName,
		Repo:        spec.Repo,
		Environment: spec.Environment,
		Kind:        spec.Kind,
		BranchFrom:  spec.BranchFrom,
		Backup:      spec.Backup,
		Links:       spec.Links,
	}, opts...)
	if err != nil {
		return nil, err
	}
	spec.BranchStackRef = core.DefaultBranchStackRef(ctx, meta.Project, meta.BranchFrom.String(), spec.BranchStackRef)
	bucketName, err := core.BucketName(meta.Project, meta.Environment, name, spec.BucketNamespace)
	if err != nil {
		return nil, err
	}
	seedSource, seedHook, err := registerBucketSeedHook(ctx, name, bucketName, meta, spec, res)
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
	res.PublishLink(ctx, buildBucketLink(name, meta, res))
	return res, registerBucketOutputs(ctx, meta, res)
}

// Private helpers ------------------------------------------------------------

const sevenDaysSeconds = 604800

func seedConfigValue(cfg *core.SeedConfig) core.SeedConfig {
	if cfg == nil {
		return core.SeedConfig{}
	}
	return *cfg
}

func registerBucketSeedHook(
	ctx *pulumi.Context,
	name, dstBucket string,
	meta core.ResourceMeta,
	spec BucketArgs,
	res *Bucket,
) (pulumi.StringOutput, *pulumi.ResourceHook, error) {
	seed := seedConfigValue(spec.Seed)
	if meta.BranchFrom == "" || seed.Disabled {
		return pulumi.String("").ToStringOutput(), nil, nil
	}
	srcOut, err := resolveSeedSourceBucket(ctx, name, meta, spec, seed)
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
		maxObjects: seed.MaxObjects,
		maxBytes:   seed.MaxBytes,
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

func resolveSeedSourceBucket(ctx *pulumi.Context, name string, meta core.ResourceMeta, spec BucketArgs, seed core.SeedConfig) (pulumi.StringOutput, error) {
	if seed.Source != nil {
		return seed.Source.ToStringOutput(), nil
	}
	if spec.BranchStackRef != "" {
		ref, err := pulumi.NewStackReference(ctx, name+"-branch-ref", &pulumi.StackReferenceArgs{
			Name: pulumi.String(spec.BranchStackRef),
		})
		if err != nil {
			return pulumi.StringOutput{}, err
		}
		return ref.GetStringOutput(pulumi.String("bucketName")), nil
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

func buildBucketLink(name string, meta core.ResourceMeta, res *Bucket) core.LinkDescriptor {
	return core.LinkDescriptor{
		Name: meta.Name,
		Kind: meta.Kind,
		Attributes: map[string]pulumi.StringOutput{
			"bucketName": res.BucketName,
			"bucketUrl":  res.BucketURL,
		},
		StackExports: map[string]pulumi.Input{
			"bucketName": res.BucketName,
		},
		GrantAccess: func(g core.LinkGrantContext) error {
			return grantBucketAccess(name, res, g)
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
	member, ok := g.Principals["gcp"]
	if !ok || !isOutputSet(member) || g.Ctx == nil {
		return nil
	}
	bktName := remote.Attr("bucketName")
	if !isOutputSet(bktName) {
		return nil
	}
	slug := core.BoundedName(remote.Name()+"-"+g.ConsumerName, 36)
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
