package e2e_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Public API -----------------------------------------------------------------

func TestGCPVM(t *testing.T) {
	gcpProject, backend := RequireLiveGCP(t)
	appProject := fmt.Sprintf("obvm%d", time.Now().Unix()%100000)
	h := NewLiveHarness(
		t,
		"gcp-vm",
		"openbase-gcp-vm-fixture",
		backend,
		"OPENBASE_TEST_GCP_PROJECT="+gcpProject,
		"GOOGLE_PROJECT="+gcpProject,
		"OPENBASE_TEST_APP_PROJECT="+appProject,
	)
	h.InitStack(t, "dev")

	t.Run("given no infra exists", func(t *testing.T) {
		var templateName string
		var instanceName string
		var zone string

		t.Run("when planning, then preview plans the VM template, concrete instance, SAs, IAM, and SSH firewall", func(t *testing.T) {
			// Arrange / Act.
			planOut := h.Pulumi(t, nil, "preview", "--stack", "dev")
			h.WriteArtifact(t, "fresh-plan.txt", planOut)

			// Assert.
			require.Contains(t, planOut, "gcp:compute:InstanceTemplate")
			require.Contains(t, planOut, "gcp:compute:Instance")
			require.Contains(t, planOut, "gcp:compute:Firewall")
			require.Contains(t, planOut, "gcp:serviceaccount:Account")
			require.Contains(t, planOut, "gcp:projects:IAMMember")
		})

		t.Run("when applying", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "up", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")
			selfLink := h.Output(t, "dev", "instanceTemplateSelfLink")
			vmSA := h.Output(t, "dev", "serviceAccountEmail")
			runnerSA := h.Output(t, "dev", "runnerServiceAccountEmail")
			instanceName = h.Output(t, "dev", "instanceName")
			instanceHost := h.Output(t, "dev", "instanceHost")
			zone = h.Output(t, "dev", "zone")
			templateName = gceResourceNameFromSelfLink(selfLink)
			tmpl := describeGCEInstanceTemplate(t, gcpProject, templateName)
			inst := describeGCEInstance(t, gcpProject, zone, instanceName)

			// Assert.
			t.Run("then GCE template uses cost-effective defaults, default mise.toml, generic idle ActiveCheckCommand, and ExtraStartupScript", func(t *testing.T) {
				require.Equal(t, "e2-standard-2", tmpl.Properties.MachineType)
				require.NotEmpty(t, tmpl.Properties.Disks)
				require.Equal(t, "pd-standard", tmpl.Properties.Disks[0].InitializeParams.DiskType)
				require.Equal(t, "30", tmpl.Properties.Disks[0].InitializeParams.DiskSizeGb)
				require.Equal(t, "v1", tmpl.Properties.Labels["openbase-revision"])
				require.Equal(t, "30", tmpl.metadataValue("openbase-idle-shutdown-minutes"))
				require.Equal(t, "test -f /var/run/job-active", tmpl.metadataValue("openbase-idle-active-check"))
				require.Contains(t, tmpl.metadataValue("openbase-mise-toml"), "[tools]")
				require.Contains(t, tmpl.metadataValue("startup-script"), "openbase-idle-active-check")
				require.Contains(t, tmpl.metadataValue("startup-script"), "echo openbase-e2e-ready")
			})

			t.Run("then the concrete GCE instance boots to RUNNING and exports its reachable host IP", func(t *testing.T) {
				require.NotEmpty(t, instanceName)
				require.NotEmpty(t, instanceHost)
				require.Equal(t, "RUNNING", inst.Status)
				require.True(t, strings.HasSuffix(inst.MachineType, "/e2-standard-2"), "machineType=%s", inst.MachineType)
			})

			t.Run("then runtime and dynamic runner service accounts are provisioned", func(t *testing.T) {
				require.NotEmpty(t, vmSA)
				require.NotEmpty(t, runnerSA)
				require.NotEqual(t, vmSA, runnerSA)
				h.LogEvent("INFO", "openbase.e2e.gcp", "e2e.gcp.vm.verified", map[string]any{
					"template":      templateName,
					"instance_name": instanceName,
					"instance_host": instanceHost,
					"status":        inst.Status,
					"vm_sa":         vmSA,
					"runner_sa":     runnerSA,
				})
				h.AssertLogEvent(t, "events", "openbase.e2e.gcp", "e2e.gcp.vm.verified")
			})
		})

		t.Run("when destroying, then the instance and instance template are deleted cleanly", func(t *testing.T) {
			// Arrange / Act.
			h.Pulumi(t, nil, "destroy", "--stack", "dev", "--yes", "--non-interactive", "--skip-preview")

			// Assert.
			assertGCEInstanceAbsent(t, gcpProject, zone, instanceName)
			assertGCEInstanceTemplateAbsent(t, gcpProject, templateName)
		})
	})
}

// Private helpers ------------------------------------------------------------

type gceInstanceTemplateMetadata struct {
	Properties struct {
		MachineType string            `json:"machineType"`
		Labels      map[string]string `json:"labels"`
		Disks       []struct {
			InitializeParams struct {
				DiskType   string `json:"diskType"`
				DiskSizeGb string `json:"diskSizeGb"`
			} `json:"initializeParams"`
		} `json:"disks"`
		Metadata struct {
			Items []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"items"`
		} `json:"metadata"`
	} `json:"properties"`
}

type gceInstanceMetadata struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	MachineType string `json:"machineType"`
}

func (m gceInstanceTemplateMetadata) metadataValue(key string) string {
	for _, item := range m.Properties.Metadata.Items {
		if item.Key == key {
			return item.Value
		}
	}
	return ""
}

func gceResourceNameFromSelfLink(selfLink string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(selfLink), "/")
	idx := strings.LastIndex(trimmed, "/")
	if idx < 0 {
		return trimmed
	}
	return trimmed[idx+1:]
}

func describeGCEInstanceTemplate(t *testing.T, gcpProject, name string) gceInstanceTemplateMetadata {
	t.Helper()
	raw := runCommand(t, repositoryRoot(t), "gcloud", "compute", "instance-templates", "describe", name, "--project", gcpProject, "--format=json")
	var meta gceInstanceTemplateMetadata
	require.NoError(t, json.Unmarshal([]byte(raw), &meta))
	return meta
}

func describeGCEInstance(t *testing.T, gcpProject, zone, name string) gceInstanceMetadata {
	t.Helper()
	raw := runCommand(t, repositoryRoot(t), "gcloud", "compute", "instances", "describe", name, "--project", gcpProject, "--zone", zone, "--format=json")
	var meta gceInstanceMetadata
	require.NoError(t, json.Unmarshal([]byte(raw), &meta))
	return meta
}

func assertGCEInstanceAbsent(t *testing.T, gcpProject, zone, name string) {
	t.Helper()
	if name == "" {
		return
	}
	out := commandFailureEnv(t, repositoryRoot(t), nil, "gcloud", "compute", "instances", "describe", name, "--project", gcpProject, "--zone", zone)
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "not found") && !strings.Contains(lower, "was not found") && !strings.Contains(lower, "404") {
		t.Fatalf("expected not-found error for GCE instance %s, got: %s", name, out)
	}
}

func assertGCEInstanceTemplateAbsent(t *testing.T, gcpProject, name string) {
	t.Helper()
	if name == "" {
		return
	}
	out := commandFailureEnv(t, repositoryRoot(t), nil, "gcloud", "compute", "instance-templates", "describe", name, "--project", gcpProject)
	lower := strings.ToLower(out)
	if !strings.Contains(lower, "not found") && !strings.Contains(lower, "was not found") && !strings.Contains(lower, "404") {
		t.Fatalf("expected not-found error for GCE instance template %s, got: %s", name, out)
	}
}
