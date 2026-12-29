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

	"github.com/pulumi/pulumi/sdk/v3/go/common/resource"
	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"
	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/components/core"
)

// Public API -----------------------------------------------------------------

func TestBlobStorePerEnvIsolationAndSeeding(t *testing.T) {
	t.Run("given vercel.BlobStore specs across stage and preview tiers", func(t *testing.T) {
		t.Run("when provisioning stage and preview BlobStores, then each env creates its own store and connection and preview resolves SeedSourceToken", func(t *testing.T) {
			// Arrange.
			mocks := &blobTestMocks{counts: map[string]int{}}
			baseURLCh := make(chan string, 1)
			seedTokCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				stageStore, err := NewBlobStore(ctx, "uploads-stage", &BlobStoreArgs{
					ProjectName:              "storefront",
					Environment:              "stage",
					VercelProjectID:          pulumi.String("prj_1"),
					StageCustomEnvironmentID: pulumi.String("env_stage_1"),
					BlobReadWriteToken:       pulumi.String("vercel_blob_rw_stage"),
				})
				if err != nil {
					return err
				}
				stageStore.BlobBaseURL.ApplyT(func(v string) string { baseURLCh <- v; return v })

				prevStore, err := NewBlobStore(ctx, "uploads-preview", &BlobStoreArgs{
					ProjectName:        "storefront",
					Environment:        "preview-pr-9",
					VercelProjectID:    pulumi.String("prj_1"),
					BlobReadWriteToken: pulumi.String("vercel_blob_rw_prev"),
					Branch:             &core.BranchConfig{From: "dev", Source: pulumi.String("vercel_blob_rw_dev")},
				})
				if err != nil {
					return err
				}
				prevStore.SeedSourceToken.ApplyT(func(v string) string { seedTokCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "stage", mocks))

			// Assert.
			require.NoError(t, err)
			require.Equal(t, 2, mocks.counts["vercel:index/blobStore:BlobStore"])
			require.Equal(t, 2, mocks.counts["vercel:index/blobProjectConnection:BlobProjectConnection"])
			require.Equal(t, 2, mocks.counts["vercel:index/projectEnvironmentVariable:ProjectEnvironmentVariable"])
			require.Equal(t, "https://abcxyz.public.blob.vercel-storage.com", <-baseURLCh)
			require.Equal(t, "vercel_blob_rw_dev", <-seedTokCh)
		})

		t.Run("when Branch.Disabled is true, then SeedSourceToken is empty", func(t *testing.T) {
			// Arrange.
			mocks := &blobTestMocks{counts: map[string]int{}}
			seedTokCh := make(chan string, 1)

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				prevStore, err := NewBlobStore(ctx, "uploads", &BlobStoreArgs{
					ProjectName:     "storefront",
					Environment:     "preview-pr-10",
					VercelProjectID: pulumi.String("prj_1"),
					Branch: &core.BranchConfig{
						Disabled: true,
						Source:   pulumi.String("vercel_blob_rw_dev"),
					},
				})
				if err != nil {
					return err
				}
				prevStore.SeedSourceToken.ApplyT(func(v string) string { seedTokCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-10", mocks))

			// Assert.
			require.NoError(t, err)
			require.Empty(t, <-seedTokCh)
		})

		t.Run("when Branch.Disabled is true and the BlobStore is linked into a consumer", func(t *testing.T) {
			// Arrange.
			mocks := &blobTestMocks{counts: map[string]int{}}
			baseCh := make(chan string, 1)
			tokCh := make(chan string, 1)
			var branchSrc string

			// Act.
			err := pulumi.RunErr(func(ctx *pulumi.Context) error {
				store, err := NewBlobStore(ctx, "uploads", &BlobStoreArgs{
					ProjectName:        "storefront",
					Environment:        "preview-pr-11",
					VercelProjectID:    pulumi.String("prj_1"),
					BlobReadWriteToken: pulumi.String("vercel_blob_rw_prev"),
					Branch:             &core.BranchConfig{Disabled: true},
				})
				if err != nil {
					return err
				}
				branchSrc = store.BranchSource()
				res, err := core.ResolveLinks(core.LinkGrantContext{
					Ctx:         ctx,
					Environment: core.Environment("preview-pr-11"),
				}, []core.Resource{store})
				if err != nil {
					return err
				}
				res.Bindings.Env["BLOB_BASE_URL"].ApplyT(func(v string) string { baseCh <- v; return v })
				res.Bindings.Secrets["BLOB_READ_WRITE_TOKEN"].ApplyT(func(v string) string { tokCh <- v; return v })
				return nil
			}, pulumi.WithMocks("storefront", "preview-pr-11", mocks))
			require.NoError(t, err)
			baseURL := <-baseCh
			rwTok := <-tokCh

			t.Run("then BranchSource is empty", func(t *testing.T) {
				// Assert.
				require.Empty(t, branchSrc)
			})

			t.Run("then Links emit BLOB_BASE_URL and secret BLOB_READ_WRITE_TOKEN bindings", func(t *testing.T) {
				// Assert.
				require.Equal(t, "https://abcxyz.public.blob.vercel-storage.com", baseURL)
				require.Equal(t, "vercel_blob_rw_prev", rwTok)
			})
		})
	})

	t.Run("given a Vercel Blob REST server", func(t *testing.T) {
		t.Run("when fetching a store token, then it returns the matching BLOB_READ_WRITE_TOKEN", func(t *testing.T) {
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
			require.NoError(t, err)
			require.Equal(t, "vercel_blob_rw_dev_secret", tok)
		})

		t.Run("when seeding across stores within limits, then pathnames and content-types are preserved", func(t *testing.T) {
			// Arrange.
			srv, stored := newSeedBlobTestServer()
			defer srv.Close()

			// Act.
			res, err := seedVercelBlobStore(context.Background(), srv.URL, "vercel_blob_rw_src", "vercel_blob_rw_dst", blobSeedLimits{
				maxObjects: 10,
				maxBytes:   1024,
			})

			// Assert.
			require.NoError(t, err)
			require.Equal(t, 1, res.copiedObjects)
			require.Equal(t, int64(7), res.copiedBytes)
			require.Equal(t, storedBlob{body: "pngdata", contentType: "image/png"}, (*stored)["images/hero.png"])
		})

		t.Run("when source exceeds limits, then seeding fails fast without writing to destination", func(t *testing.T) {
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
			require.Error(t, err)
			require.Zero(t, putCalls)
		})
	})
}

// Private helpers ------------------------------------------------------------

type blobTestMocks struct {
	mu     sync.Mutex
	counts map[string]int
}

func (m *blobTestMocks) NewResource(a pulumi.MockResourceArgs) (string, resource.PropertyMap, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counts[a.TypeToken]++
	id := a.Name + "_id"
	if a.TypeToken == "vercel:index/blobStore:BlobStore" {
		id = "store_AbcXyz"
	}
	return id, a.Inputs.Copy(), nil
}

func (*blobTestMocks) Call(a pulumi.MockCallArgs) (resource.PropertyMap, error) {
	return a.Args, nil
}

type storedBlob struct {
	body        string
	contentType string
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
