package vercel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestVercelBlobSeedHelpers(t *testing.T) {
	t.Run("given a Vercel Blob REST server", func(t *testing.T) {
		t.Run("when fetching a store token, then it returns the matching BLOB_READ_WRITE_TOKEN", runFetchBlobTokenSpec)
		t.Run("when seeding across stores within limits, then pathnames and content-types are preserved", runSeedBlobStoreSpec)
		t.Run("when source exceeds limits, then seeding fails fast without writing to destination", runSeedBlobLimitSpec)
		t.Run("when purging a store, then all listed blob URLs are deleted", runPurgeBlobStoreSpec)
	})
}

// Private helpers ------------------------------------------------------------

func runFetchBlobTokenSpec(t *testing.T) {
	// Arrange.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v10/projects/prj_1/env" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"envs": []map[string]any{
					{"id": "env_1", "key": "OB_DEV_BLOB_READ_WRITE_TOKEN", "value": "vercel_blob_rw_dev_secret"},
				},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// Act.
	tok, err := fetchVercelBlobToken(context.Background(), srv.URL, "api_tok", "team_1", "prj_1", "OB_DEV_BLOB_READ_WRITE_TOKEN")

	// Assert.
	if err != nil {
		t.Fatalf("fetchVercelBlobToken: %v", err)
	}
	if tok != "vercel_blob_rw_dev_secret" {
		t.Fatalf("expected vercel_blob_rw_dev_secret, got %q", tok)
	}
}

type storedBlob struct {
	body        string
	contentType string
}

func runSeedBlobStoreSpec(t *testing.T) {
	// Arrange.
	srv, stored := newSeedBlobTestServer()
	defer srv.Close()

	// Act.
	res, err := seedVercelBlobStore(context.Background(), srv.URL, "vercel_blob_rw_src", "vercel_blob_rw_dst", blobSeedLimits{
		maxObjects: 10,
		maxBytes:   1024,
	})

	// Assert.
	if err != nil {
		t.Fatalf("seedVercelBlobStore: %v", err)
	}
	if res.copiedObjects != 1 || res.copiedBytes != 7 {
		t.Fatalf("unexpected seed result: %+v", res)
	}
	got := (*stored)["images/hero.png"]
	if got.body != "pngdata" || got.contentType != "image/png" {
		t.Fatalf("unexpected copied blob: %+v", got)
	}
}

func newSeedBlobTestServer() (*httptest.Server, *map[string]storedBlob) {
	var mu sync.Mutex
	stored := map[string]storedBlob{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blobs":   []map[string]any{{"url": srv.URL + "/raw/images/hero.png", "pathname": "images/hero.png", "size": 7, "contentType": "image/png"}},
				"hasMore": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/raw/images/hero.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("pngdata"))
		case r.Method == http.MethodPut:
			raw, _ := io.ReadAll(r.Body)
			mu.Lock()
			stored[strings.TrimLeft(r.URL.Path, "/")] = storedBlob{body: string(raw), contentType: r.Header.Get("x-content-type")}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]string{"url": srv.URL + r.URL.Path})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	return srv, &stored
}

func runSeedBlobLimitSpec(t *testing.T) {
	// Arrange.
	putCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blobs": []map[string]any{
					{"url": "https://example/a", "pathname": "a.png", "size": 500},
					{"url": "https://example/b", "pathname": "b.png", "size": 600},
				},
				"hasMore": false,
			})
			return
		}
		putCalls++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// Act.
	_, err := seedVercelBlobStore(context.Background(), srv.URL, "src_tok", "dst_tok", blobSeedLimits{
		maxObjects: 1,
		maxBytes:   10000,
	})

	// Assert.
	if err == nil {
		t.Fatal("expected maxObjects error")
	}
	if putCalls != 0 {
		t.Fatalf("expected 0 puts on limit failure, got %d", putCalls)
	}
}

func runPurgeBlobStoreSpec(t *testing.T) {
	// Arrange.
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"blobs": []map[string]any{
					{"url": "https://store.public.blob.vercel-storage.com/a.png", "pathname": "a.png", "size": 10},
				},
				"hasMore": false,
			})
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/delete" {
			var body struct {
				URLs []string `json:"urls"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			deleted = body.URLs
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// Act.
	n, err := purgeVercelBlobStore(context.Background(), srv.URL, "rw_tok")

	// Assert.
	if err != nil {
		t.Fatalf("purgeVercelBlobStore: %v", err)
	}
	if n != 1 || len(deleted) != 1 || deleted[0] != "https://store.public.blob.vercel-storage.com/a.png" {
		t.Fatalf("unexpected purge result n=%d deleted=%v", n, deleted)
	}
}
