package e2e_test

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestVercelBlobStore(t *testing.T) {
	backend := RequireLiveVercel(t)
	teamID, teamSlug := detectVercelTeam(t)
	appProject := fmt.Sprintf("obvb%d", time.Now().Unix()%100000)
	h := NewLiveHarness(
		t,
		"vercel-blob-store",
		"openbase-vercel-blob-store-fixture",
		backend,
		"VERCEL_API_TOKEN="+os.Getenv("VERCEL_TOKEN"),
		"OPENBASE_TEST_APP_PROJECT="+appProject,
		"OPENBASE_TEST_VERCEL_TEAM_ID="+teamID,
		"OPENBASE_TEST_VERCEL_TEAM_SLUG="+teamSlug,
	)
	h.InitStack(t, "shared")
	h.Pulumi(t, nil, "up", "--stack", "shared", "--yes", "--non-interactive", "--skip-preview")
	h.InitStack(t, "dev")

	t.Run("given no infra exists", func(t *testing.T) {
		t.Run("when planning, then preview plans a dedicated Vercel BlobStore", func(t *testing.T) {
			// Arrange / Act.
			planOut := h.Pulumi(t, nil, "preview", "--stack", "dev")
			h.WriteArtifact(t, "fresh-plan.txt", planOut)

			// Assert.
			require.Contains(t, planOut, "openbase:vercel:BlobStore")
			require.Contains(t, planOut, "vercel:index:BlobStore")
		})

		t.Run("when applying dev and branching preview-pr-1 from dev", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
			devStoreID := h.Output(t, "dev", "blobStoreId")
			devBaseURL := h.Output(t, "dev", "blobBaseUrl")
			devToken := h.Output(t, "dev", "blobReadWriteToken")
			h.RegisterSecret(devToken)
			t.Cleanup(func() { purgeVercelStoreBlobs(devToken) })

			putVercelBlobRaw(t, devToken, "seed.txt", []byte("vercel-seeded-from-dev"), "text/plain")

			h.InitStack(t, "preview-pr-1")
			h.Pulumi(t, nil, "up", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
			prevStoreID := h.Output(t, "preview-pr-1", "blobStoreId")
			prevBaseURL := h.Output(t, "preview-pr-1", "blobBaseUrl")
			prevToken := h.Output(t, "preview-pr-1", "blobReadWriteToken")
			h.RegisterSecret(prevToken)
			t.Cleanup(func() { purgeVercelStoreBlobs(prevToken) })

			inherited, inheritedStatus := getVercelBlobRaw(t, prevBaseURL, prevToken, "seed.txt")
			putVercelBlobRaw(t, prevToken, "preview-only.txt", []byte("only-in-preview"), "text/plain")
			putVercelBlobRaw(t, prevToken, "seed.txt", []byte("preview-override"), "text/plain")

			// Re-run pulumi up on preview-pr-1 to confirm AfterCreate hook does not clobber preview edits.
			h.Pulumi(t, nil, "up", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
			afterUpdate, afterStatus := waitForVercelBlobContent(t, prevBaseURL, prevToken, "seed.txt", "preview-override", 75*time.Second)
			devSeedAfter, devSeedStatus := getVercelBlobRaw(t, devBaseURL, devToken, "seed.txt")
			_, devDeltaStatus := getVercelBlobRaw(t, devBaseURL, devToken, "preview-only.txt")

			// Assert.
			t.Run("then preview gets a distinct store, inherits dev blobs without BLOB_PREFIX, and isolates writes", func(t *testing.T) {
				require.NotEmpty(t, devStoreID)
				require.NotEmpty(t, prevStoreID)
				require.NotEqual(t, devStoreID, prevStoreID)
				require.Contains(t, devBaseURL, ".public.blob.vercel-storage.com")
				require.Contains(t, prevBaseURL, ".public.blob.vercel-storage.com")
				require.Equal(t, http.StatusOK, inheritedStatus)
				require.Equal(t, "vercel-seeded-from-dev", string(inherited))
				require.Equal(t, http.StatusOK, afterStatus)
				require.Equal(t, "preview-override", string(afterUpdate))
				require.Equal(t, http.StatusOK, devSeedStatus)
				require.Equal(t, "vercel-seeded-from-dev", string(devSeedAfter))
				require.Equal(t, http.StatusNotFound, devDeltaStatus)
				h.AssertLogEvent(t, "commands", "openbase.vercel.blob", "vercel.blob.token.resolved")
				h.AssertLogEvent(t, "commands", "openbase.vercel.blob", "vercel.blob.seed.completed")
				h.LogEvent("INFO", "openbase.e2e.vercel", "e2e.vercel.blob.seed.verified", map[string]any{
					"dev_store_id":     devStoreID,
					"preview_store_id": prevStoreID,
				})
				h.AssertLogEvent(t, "events", "openbase.e2e.vercel", "e2e.vercel.blob.seed.verified")
			})

			t.Run("when destroying preview-pr-1, then only the preview store is removed while dev stays intact", func(t *testing.T) {
				// Arrange / Act.
				purgeVercelStoreBlobs(prevToken)
				h.Pulumi(t, nil, "destroy", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
				stillDev, stillStatus := getVercelBlobRaw(t, devBaseURL, devToken, "seed.txt")

				// Assert.
				require.Equal(t, http.StatusOK, stillStatus)
				require.Equal(t, "vercel-seeded-from-dev", string(stillDev))
			})
		})

		t.Run("when destroying dev, then the dev BlobStore tears down cleanly", func(t *testing.T) {
			// Arrange / Act / Assert.
			devToken := h.Output(t, "dev", "blobReadWriteToken")
			purgeVercelStoreBlobs(devToken)
			h.Pulumi(t, nil, "destroy", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
		})
	})
}
