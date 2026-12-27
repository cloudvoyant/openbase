package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestBasedSweep(t *testing.T) {
	t.Run("given protected production and neokit GCP projects", func(t *testing.T) {
		for _, proj := range []string{"devops-466002", "neokit-dev", "my-prod-project"} {
			t.Run("when targeting "+proj+", then sweep refuses with ErrProtectedGCPProject", func(t *testing.T) {
				// Arrange.
				runner := &fakeSweepRunner{}
				var buf bytes.Buffer

				// Act.
				err := executeSweep(context.Background(), runner, SweepOptions{
					GCPProject: proj,
					DryRun:     true,
					Now:        time.Unix(1800000000, 0).UTC(),
				}, &buf)

				// Assert.
				require.ErrorIs(t, err, ErrProtectedGCPProject)
				require.Empty(t, runner.calls)
			})
		}
	})

	t.Run("given expired and active E2E resources in cloudvoyant-openbase", func(t *testing.T) {
		now := time.Unix(1800000000, 0).UTC()

		t.Run("when running --dry-run, then only expired openbase-e2e=true resources are reported with zero delete calls", func(t *testing.T) {
			// Arrange.
			runner := newFakeExpiredRunner()
			outputsDir := seedExpiredManifest(t, 1799999000)
			var buf bytes.Buffer

			// Act.
			err := executeSweep(context.Background(), runner, SweepOptions{
				GCPProject: "cloudvoyant-openbase",
				DryRun:     true,
				JSONOutput: true,
				OutputsDir: outputsDir,
				Now:        now,
			}, &buf)

			// Assert.
			require.NoError(t, err)
			var report SweepReport
			require.NoError(t, json.Unmarshal(buf.Bytes(), &report))
			require.True(t, report.DryRun)
			require.Equal(t, []string{
				"gke-cluster:obgke-expired",
				"forwarding-rule:fwd-obgke-expired",
				"persistent-disk:disk-expired",
				"firewall-rule:gke-obgke-expired-all",
				"subnetwork:obgke-expired-subnet",
				"vpc-network:obgke-expired-vpc",
				"dns-zone:obgke-expired-acme",
				"gcs-bucket:obgke-expired-bkt",
				"e2e-manifest:" + filepath.Join(outputsDir, "TestGCPGKE", "run-manifest.json"),
			}, summarizeSweepItems(report.Items))
			for _, c := range runner.calls {
				require.NotContains(t, c, "delete")
				require.NotContains(t, c, " rm ")
			}
		})

		t.Run("when running apply, then expired resources are deleted in dependency order and active resources are untouched", func(t *testing.T) {
			// Arrange.
			runner := newFakeExpiredRunner()
			outputsDir := seedExpiredManifest(t, 1799999000)
			var buf bytes.Buffer

			// Act.
			err := executeSweep(context.Background(), runner, SweepOptions{
				GCPProject: "cloudvoyant-openbase",
				DryRun:     false,
				OutputsDir: outputsDir,
				Now:        now,
			}, &buf)

			// Assert.
			require.NoError(t, err)
			deletes := runner.deleteCalls()
			require.Equal(t, []string{
				"gcloud container clusters delete obgke-expired --location=us-east1-b --project=cloudvoyant-openbase --quiet",
				"gcloud compute forwarding-rules delete fwd-obgke-expired --project=cloudvoyant-openbase --quiet --region=us-east1",
				"gcloud compute disks delete disk-expired --zone=us-east1-b --project=cloudvoyant-openbase --quiet",
				"gcloud compute firewall-rules delete gke-obgke-expired-all --project=cloudvoyant-openbase --quiet",
				"gcloud compute networks subnets delete obgke-expired-subnet --region=us-east1 --project=cloudvoyant-openbase --quiet",
				"gcloud compute networks delete obgke-expired-vpc --project=cloudvoyant-openbase --quiet",
				"gcloud dns managed-zones delete obgke-expired-acme --project=cloudvoyant-openbase --quiet",
				"gcloud storage rm --all-versions -r gs://obgke-expired-bkt",
			}, deletes)
			raw, rerr := os.ReadFile(filepath.Join(outputsDir, "TestGCPGKE", "run-manifest.json"))
			require.NoError(t, rerr)
			require.Contains(t, string(raw), `"cleanedUp": true`)
		})
	})
}

// Private helpers ------------------------------------------------------------

type fakeSweepRunner struct {
	responses map[string]string
	calls     []string
}

func (f *fakeSweepRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	key := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, key)
	if resp, ok := f.responses[key]; ok {
		return resp, nil
	}
	return "[]", nil
}

func (f *fakeSweepRunner) deleteCalls() []string {
	var out []string
	for _, c := range f.calls {
		if strings.Contains(c, " delete ") || strings.Contains(c, " rm ") {
			out = append(out, c)
		}
	}
	return out
}

func newFakeExpiredRunner() *fakeSweepRunner {
	return &fakeSweepRunner{
		responses: map[string]string{
			"gcloud container clusters list --project=cloudvoyant-openbase --format=json": `[
				{"name":"obgke-expired","location":"us-east1-b","network":"projects/p/global/networks/obgke-expired-vpc","resourceLabels":{"openbase-e2e":"true","openbase-e2e-run":"obgke-expired","openbase-expires-at":"1799999000"}},
				{"name":"obgke-active","location":"us-east1-b","network":"projects/p/global/networks/obgke-active-vpc","resourceLabels":{"openbase-e2e":"true","openbase-e2e-run":"obgke-active","openbase-expires-at":"1800005000"}}
			]`,
			"gcloud compute forwarding-rules list --project=cloudvoyant-openbase --format=json": `[
				{"name":"fwd-obgke-expired","region":"https://.../regions/us-east1","description":"k8s lb for obgke-expired"}
			]`,
			"gcloud compute addresses list --project=cloudvoyant-openbase --format=json": `[]`,
			"gcloud compute disks list --project=cloudvoyant-openbase --format=json": `[
				{"name":"disk-expired","zone":"https://.../zones/us-east1-b","labels":{"openbase-e2e":"true","openbase-expires-at":"1799999000"}},
				{"name":"disk-attached","zone":"https://.../zones/us-east1-b","users":["https://.../instances/vm1"],"labels":{"openbase-e2e":"true","openbase-expires-at":"1799999000"}}
			]`,
			"gcloud compute firewall-rules list --project=cloudvoyant-openbase --format=json": `[
				{"name":"gke-obgke-expired-all","network":"https://.../networks/obgke-expired-vpc"}
			]`,
			"gcloud compute networks subnets list --project=cloudvoyant-openbase --format=json": `[
				{"name":"obgke-expired-subnet","region":"https://.../regions/us-east1","network":"https://.../networks/obgke-expired-vpc"}
			]`,
			"gcloud dns managed-zones list --project=cloudvoyant-openbase --format=json": `[
				{"name":"obgke-expired-acme","labels":{"openbase-e2e":"true","openbase-expires-at":"1799999000"}}
			]`,
			"gcloud storage buckets list --project=cloudvoyant-openbase --format=json": `[
				{"name":"obgke-expired-bkt","labels":{"openbase-e2e":"true","openbase-expires-at":"1799999000"}},
				{"name":"manual-bkt","labels":{}}
			]`,
		},
	}
}

func seedExpiredManifest(t *testing.T, expiresAt int64) string {
	t.Helper()
	dir := t.TempDir()
	runDir := filepath.Join(dir, "TestGCPGKE")
	require.NoError(t, os.MkdirAll(runDir, 0o755))
	data, err := json.MarshalIndent(map[string]any{
		"testName":  "TestGCPGKE",
		"e2eRunId":  "obgke-expired",
		"expiresAt": expiresAt,
		"cleanedUp": false,
	}, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(runDir, "run-manifest.json"), data, 0o644))
	return dir
}

func summarizeSweepItems(items []SweepItem) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Kind+":"+it.Name)
	}
	return out
}
