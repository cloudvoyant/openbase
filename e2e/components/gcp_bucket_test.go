package e2e_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestGCPBucket(t *testing.T) {
	gcpProject, backend := RequireLiveGCP(t)
	appProject := fmt.Sprintf("obbkt%d", time.Now().Unix()%100000)
	h := NewLiveHarness(
		t,
		"gcp-bucket",
		"openbase-gcp-bucket-fixture",
		backend,
		"OPENBASE_TEST_GCP_PROJECT="+gcpProject,
		"GOOGLE_PROJECT="+gcpProject,
		"OPENBASE_TEST_APP_PROJECT="+appProject,
	)
	h.InitStack(t, "dev")

	t.Run("given no infra exists", func(t *testing.T) {
		var bucketName string

		t.Run("when planning, then preview plans a private GCS bucket", func(t *testing.T) {
			// Arrange / Act.
			planOut := h.Pulumi(t, nil, "preview", "--stack", "dev")
			h.WriteArtifact(t, "fresh-plan.txt", planOut)

			// Assert.
			require.Contains(t, planOut, "gcp:storage:Bucket")
		})

		t.Run("when applying", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
			bucketName = h.Output(t, "dev", "bucketName")
			meta := describeGCSBucket(t, bucketName)
			seedGCSObject(t, bucketName, "probe.txt", "hello-gcs")

			// Assert.
			t.Run("then GCS enforces uniform bucket-level access, public access prevention, and OpenBase labels", func(t *testing.T) {
				require.True(t, meta.UniformBucketLevelAccess)
				require.Equal(t, "enforced", meta.PublicAccessPrevention)
				require.Equal(t, "dev", meta.Labels["openbase-environment"])
				require.Equal(t, "v1", meta.Labels["openbase-revision"])
			})
		})

		t.Run("when destroying, then the GCS bucket is deleted and returns not found", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "destroy", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")

			// Assert.
			assertBucketAbsent(t, bucketName)
		})
	})

	t.Run("given prior infra exists", func(t *testing.T) {
		// Arrange (converged state).
		h.Pulumi(t, nil, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
		bucketName := h.Output(t, "dev", "bucketName")

		t.Run("when planning, then preview plans an in-place label update without replacing the bucket", func(t *testing.T) {
			// Arrange / Act.
			planOut := h.Pulumi(t, []string{"OPENBASE_TEST_REVISION=v2"}, "preview", "--stack", "dev")
			h.WriteArtifact(t, "update-plan.txt", planOut)

			// Assert.
			require.Contains(t, planOut, "gcp:storage:Bucket")
			require.NotContains(t, planOut, "replace")
		})

		t.Run("when applying, then the existing GCS bucket updates its revision label in place", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, []string{"OPENBASE_TEST_REVISION=v2"}, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
			meta := describeGCSBucket(t, bucketName)

			// Assert.
			require.Equal(t, bucketName, h.Output(t, "dev", "bucketName"))
			require.Equal(t, "v2", meta.Labels["openbase-revision"])
		})

		t.Run("when destroying, then the updated GCS bucket is removed cleanly", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "destroy", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")

			// Assert.
			assertBucketAbsent(t, bucketName)
		})
	})

	t.Run("given a seeded dev gcp.Bucket", func(t *testing.T) {
		// Arrange.
		h.Pulumi(t, nil, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
		devBucket := h.Output(t, "dev", "bucketName")
		seedGCSObject(t, devBucket, "seed.txt", "seeded-from-dev")
		h.InitStack(t, "preview-pr-1")

		t.Run("when creating preview-pr-1 with BranchFrom=dev, then it eagerly copies dev objects, isolates preview writes, and preserves preview edits across updates", func(t *testing.T) {
			// Act.
			h.Pulumi(t, nil, "up", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
			previewBucket := h.Output(t, "preview-pr-1", "bucketName")
			inherited, okInherited := readGCSObject(t, previewBucket, "seed.txt")
			seedGCSObject(t, previewBucket, "preview-only.txt", "only-in-preview")
			seedGCSObject(t, previewBucket, "seed.txt", "preview-override")
			h.Pulumi(t, []string{"OPENBASE_TEST_REVISION=v2"}, "up", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
			afterUpdate, okAfter := readGCSObject(t, previewBucket, "seed.txt")
			devSeedAfter, okDevSeed := readGCSObject(t, devBucket, "seed.txt")
			_, okDevDelta := readGCSObject(t, devBucket, "preview-only.txt")

			// Assert.
			require.NotEqual(t, devBucket, previewBucket)
			require.True(t, okInherited)
			require.Equal(t, "seeded-from-dev", inherited)
			require.True(t, okAfter)
			require.Equal(t, "preview-override", afterUpdate)
			require.True(t, okDevSeed)
			require.Equal(t, "seeded-from-dev", devSeedAfter)
			require.False(t, okDevDelta)
			h.AssertLogEvent(t, "commands", "openbase.gcp.seed", "gcp.bucket.seed.completed")
			h.LogEvent("INFO", "openbase.e2e.gcp", "e2e.gcp.bucket.seed.verified", map[string]any{
				"dev_bucket":     devBucket,
				"preview_bucket": previewBucket,
			})
			h.AssertLogEvent(t, "events", "openbase.e2e.gcp", "e2e.gcp.bucket.seed.verified")

			// Cleanup preview and verify dev stays intact.
			h.Pulumi(t, nil, "destroy", "--stack", "preview-pr-1", "--yes", "--non-interactive", "--skip-preview")
			assertBucketAbsent(t, previewBucket)
			devStill, okStill := readGCSObject(t, devBucket, "seed.txt")
			require.True(t, okStill)
			require.Equal(t, "seeded-from-dev", devStill)
		})

		h.Pulumi(t, nil, "destroy", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
	})
}
