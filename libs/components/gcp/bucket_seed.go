package gcp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"cloud.google.com/go/storage"
	"google.golang.org/api/iterator"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Private helpers ------------------------------------------------------------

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
	out := l
	if out.maxObjects <= 0 {
		out.maxObjects = defaultSeedMaxObjects
	}
	if out.maxBytes <= 0 {
		out.maxBytes = defaultSeedMaxBytes
	}
	return out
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
	client *storage.Client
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
		out = append(out, gcsObjectMeta{
			name:        attrs.Name,
			size:        attrs.Size,
			contentType: attrs.ContentType,
		})
	}
}

func (b *liveGCSSeedBackend) copyObject(ctx context.Context, srcBucket, dstBucket string, obj gcsObjectMeta) error {
	src := b.client.Bucket(srcBucket).Object(obj.name)
	copier := b.client.Bucket(dstBucket).Object(obj.name).CopierFrom(src)
	if obj.contentType != "" {
		copier.ContentType = obj.contentType
	}
	if _, err := copier.Run(ctx); err != nil {
		return fmt.Errorf("gcp: copy %s/%s -> %s/%s: %w", srcBucket, obj.name, dstBucket, obj.name, err)
	}
	return nil
}

func seedGCSBucket(ctx context.Context, srcBucket, dstBucket string, limits gcsSeedLimits) (gcsSeedResult, error) {
	client, err := storage.NewClient(ctx)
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
	src := strings.TrimSpace(srcBucket)
	dst := strings.TrimSpace(dstBucket)
	if src == "" || dst == "" || src == dst {
		return gcsSeedResult{}, nil
	}
	lim := limits.normalized()
	core.LogEvent("DEBUG", "openbase.gcp.seed", "gcp.bucket.seed.started", map[string]any{
		"src_bucket":  src,
		"dst_bucket":  dst,
		"max_objects": lim.maxObjects,
		"max_bytes":   lim.maxBytes,
	})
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
	if len(objs) == 0 {
		core.LogEvent("INFO", "openbase.gcp.seed", "gcp.bucket.seed.completed", map[string]any{
			"src_bucket":     src,
			"dst_bucket":     dst,
			"copied_objects": 0,
			"copied_bytes":   0,
		})
		return gcsSeedResult{}, nil
	}
	if err := runGCSCopyPool(ctx, backend, src, dst, objs); err != nil {
		return gcsSeedResult{}, err
	}
	core.LogEvent("INFO", "openbase.gcp.seed", "gcp.bucket.seed.completed", map[string]any{
		"src_bucket":     src,
		"dst_bucket":     dst,
		"copied_objects": len(objs),
		"copied_bytes":   totalBytes,
	})
	return gcsSeedResult{copiedObjects: len(objs), copiedBytes: totalBytes}, nil
}

func runGCSCopyPool(
	ctx context.Context,
	backend gcsSeedBackend,
	srcBucket, dstBucket string,
	objs []gcsObjectMeta,
) error {
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan gcsObjectMeta, len(objs))
	for _, o := range objs {
		jobs <- o
	}
	close(jobs)

	workers := seedWorkerCount
	if len(objs) < workers {
		workers = len(objs)
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for obj := range jobs {
				if workCtx.Err() != nil {
					return
				}
				if err := backend.copyObject(workCtx, srcBucket, dstBucket, obj); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	return firstErr
}
