package gcp

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestSeedGCSBucket(t *testing.T) {
	t.Run("given a GCS bucket seeder", func(t *testing.T) {
		t.Run("when source objects fit within limits, then all objects are copied with content-type preserved", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {
						{name: "images/hero.png", size: 128, contentType: "image/png"},
						{name: "seed.txt", size: 16, contentType: "text/plain"},
					},
				},
			}

			// Act.
			res, err := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{
				maxObjects: 10,
				maxBytes:   1024,
			})

			// Assert.
			if err != nil {
				t.Fatalf("seedGCSBucketWithBackend: %v", err)
			}
			if res.copiedObjects != 2 || res.copiedBytes != 144 {
				t.Fatalf("unexpected seed result: %+v", res)
			}
			if len(backend.copied) != 2 {
				t.Fatalf("expected 2 copied objects, got %d", len(backend.copied))
			}
			if ct := backend.copied["preview-bkt/images/hero.png"]; ct != "image/png" {
				t.Fatalf("expected image/png content-type, got %q", ct)
			}
		})

		t.Run("when source exceeds maxObjects or maxBytes, then seeding fails before copying", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {
						{name: "a.png", size: 600, contentType: "image/png"},
						{name: "b.png", size: 600, contentType: "image/png"},
					},
				},
			}

			// Act.
			_, objErr := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{
				maxObjects: 1,
				maxBytes:   10000,
			})
			_, byteErr := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{
				maxObjects: 10,
				maxBytes:   1000,
			})

			// Assert.
			if objErr == nil {
				t.Fatal("expected maxObjects limit error")
			}
			if byteErr == nil {
				t.Fatal("expected maxBytes limit error")
			}
			if len(backend.copied) != 0 {
				t.Fatalf("expected zero copies on limit error, got %d", len(backend.copied))
			}
		})

		t.Run("when a copy fails, then the error is returned", func(t *testing.T) {
			// Arrange.
			backend := &fakeGCSSeedBackend{
				objects: map[string][]gcsObjectMeta{
					"dev-bkt": {{name: "bad.png", size: 32, contentType: "image/png"}},
				},
				copyErr: errors.New("boom"),
			}

			// Act.
			_, err := seedGCSBucketWithBackend(context.Background(), backend, "dev-bkt", "preview-bkt", gcsSeedLimits{})

			// Assert.
			if err == nil {
				t.Fatal("expected copy error")
			}
		})
	})
}

// Private helpers ------------------------------------------------------------

type fakeGCSSeedBackend struct {
	mu      sync.Mutex
	objects map[string][]gcsObjectMeta
	copied  map[string]string
	copyErr error
}

func (f *fakeGCSSeedBackend) listObjects(_ context.Context, bucket string) ([]gcsObjectMeta, error) {
	return append([]gcsObjectMeta(nil), f.objects[bucket]...), nil
}

func (f *fakeGCSSeedBackend) copyObject(_ context.Context, _, dstBucket string, obj gcsObjectMeta) error {
	if f.copyErr != nil {
		return f.copyErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.copied == nil {
		f.copied = make(map[string]string)
	}
	f.copied[dstBucket+"/"+obj.name] = obj.contentType
	return nil
}
