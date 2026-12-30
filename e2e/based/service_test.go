package based_e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
	"github.com/cloudvoyant/openbase/libs/testutils"
)

// Public API -----------------------------------------------------------------

func TestBasedService(t *testing.T) {
	t.Run("given multi-provider services and a Gateway enforcing protectionBypassSecret and Bearer JWT", func(t *testing.T) {
		// Arrange.
		h := newBasedHarness(t, "service")
		h.deployYAMLStack(t, "platform", "platform", `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: ""
    resources:
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          protectionBypassHeader: x-openbase-protection-bypass
          protectionBypassSecret: e2e-bypass-secret
          kubeconfig: "apiVersion: v1\nkind: Config\n"
`)
		h.deployYAMLStack(t, "difflab-pr", "preview-pr-42", `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      api:
        kind: gcp-cloud-run
        attributes:
          url: https://api-pr-42.gcp.based.cloudvoyant.io
          visibility: authenticated
      frontend:
        kind: vercel-webapp
        attributes:
          url: https://difflab-pr-42.vercel.app
          visibility: public
      ops:
        kind: k8s-service
        attributes:
          url: https://ops-pr-42.based.cloudvoyant.io
          externalUrl: https://ops-pr-42.based.cloudvoyant.io
          internalUrl: http://ops.difflab-io-preview-pr-42.svc.cluster.local
          visibility: internal
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
      worker:
        kind: k8s-service
        attributes:
          url: http://worker.difflab-io-preview-pr-42.svc.cluster.local
          internalUrl: http://worker.difflab-io-preview-pr-42.svc.cluster.local
          visibility: private
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
`)

		var observedHost string
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observedHost = r.Host
			if r.Header.Get(openbase.DefaultBypassHeader) == "e2e-bypass-secret" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"bypass","path":%q}`, r.URL.Path)
				return
			}
			if r.Header.Get("Authorization") == "Bearer e2e-jwt-token" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"jwt","path":%q}`, r.URL.Path)
				return
			}
			w.Header().Set("Location", "https://staff-oidc.cloudvoyant.io/oauth2/auth")
			w.WriteHeader(http.StatusFound)
		}))
		defer gateway.Close()
		gatewayAddr := strings.TrimPrefix(gateway.URL, "http://")

		t.Run("when running ob svc ls, service curl, and service proxy", func(t *testing.T) {
			// Act.
			svcJSON, _, listCode := h.runOB(t, "svc", "ls", "--project", "difflab-io", "--env", "preview-pr-42", "--json")
			h.writeArtifact(t, "services.json", svcJSON)
			unauthOut, _, unauthCode := h.runBased(t, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--unauth", "--gateway-addr", gatewayAddr)
			bypassOut, _, bypassCode := h.runBased(t, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--gateway-addr", gatewayAddr)
			jwtOut, _, jwtCode := h.runBased(t, "service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--jwt", "e2e-jwt-token", "--gateway-addr", gatewayAddr)
			_, privErr, privCode := h.runBased(t, "service", "curl", "worker", "/healthz", "--project", "difflab-io", "--env", "preview-pr-42")

			// Assert.
			t.Run("then multi-provider services across gcp, vercel, and k8s list with 4-tier Gateway auth", func(t *testing.T) {
				require.Equal(t, 0, listCode)
				var svcs []openbase.Service
				require.NoError(t, json.Unmarshal([]byte(svcJSON), &svcs))
				require.Len(t, svcs, 4)
				require.Equal(t, "gcp", svcs[0].Provider)
				require.Equal(t, "gateway-auth", svcs[0].GatewayAuth)
				require.Equal(t, "vercel", svcs[1].Provider)
				require.Equal(t, "preview-protected", svcs[1].GatewayAuth)
				require.Equal(t, "k8s", svcs[2].Provider)
				require.Equal(t, "internal-protected", svcs[2].GatewayAuth)
				require.Equal(t, "k8s", svcs[3].Provider)
				require.Equal(t, "cluster-only", svcs[3].GatewayAuth)
			})

			t.Run("then curl verifies --unauth blocking, auto-bypass, --jwt, and private service rejection", func(t *testing.T) {
				require.Equal(t, 0, unauthCode)
				require.Equal(t, "ops-pr-42.based.cloudvoyant.io", observedHost)
				require.Contains(t, unauthOut, "302 Found")
				require.Contains(t, unauthOut, "location: https://staff-oidc.cloudvoyant.io/oauth2/auth")

				require.Equal(t, 0, bypassCode)
				require.Contains(t, bypassOut, "200 OK")
				require.Contains(t, bypassOut, `"auth":"bypass"`)

				require.Equal(t, 0, jwtCode)
				require.Contains(t, jwtOut, "200 OK")
				require.Contains(t, jwtOut, `"auth":"jwt"`)

				require.NotEqual(t, 0, privCode)
				require.Contains(t, privErr, "based service proxy worker")
			})

			t.Run("then based service proxy forwards localhost requests with injected bypass auth", func(t *testing.T) {
				// Act & Assert.
				body := probeViaBasedProxy(t, h, []string{"service", "proxy", "ops", "--project", "difflab-io", "--env", "preview-pr-42", "--port", "0", "--gateway-addr", gatewayAddr}, "/e2e-proxy")
				require.Contains(t, body, `"auth":"bypass"`)
				require.Contains(t, body, `"/e2e-proxy"`)
				h.assertLogArtifacts(t)
			})
		})

		if h.live {
			t.Run("given a live GCP Cloud Run service deployed in cloudvoyant-openbase", func(t *testing.T) {
				// Arrange.
				projectNum := testutils.ResolveGCPProjectNumber(t, h.repoRoot, h.gcpProject)
				appProject := fmt.Sprintf("obcli%d", time.Now().Unix()%100000)
				h.deployGoStack(t, "gcp-cloud-run", appProject, "dev", liveCloudRunProgram,
					"OPENBASE_TEST_GCP_PROJECT="+h.gcpProject,
					"GOOGLE_PROJECT="+h.gcpProject,
					"OPENBASE_TEST_GCP_PROJECT_NUMBER="+projectNum,
					"OPENBASE_TEST_APP_PROJECT="+appProject,
				)

				t.Run("when running based svc ls, service curl, and service proxy against live Cloud Run", func(t *testing.T) {
					// Act.
					svcJSON, _, lsCode := h.runOB(t, "svc", "ls", "--project", appProject, "--env", "dev", "--json")
					h.writeArtifact(t, "live-cloudrun-services.json", svcJSON)
					curlOut, _, curlCode := h.runBased(t, "service", "curl", "web", "/", "--project", appProject, "--env", "dev")
					proxyBody := probeViaBasedProxy(t, h, []string{"service", "proxy", "web", "--project", appProject, "--env", "dev", "--port", "0"}, "/")

					// Assert.
					require.Equal(t, 0, lsCode)
					var svcs []openbase.Service
					require.NoError(t, json.Unmarshal([]byte(svcJSON), &svcs))
					require.Len(t, svcs, 1)
					require.Equal(t, "gcp", svcs[0].Provider)
					require.Contains(t, svcs[0].URL, ".run.app")

					require.Equal(t, 0, curlCode)
					require.Contains(t, curlOut, "200 OK")
					require.Contains(t, proxyBody, "Congratulations")
					h.assertLogArtifacts(t)
				})
			})
		}
	})
}

// Private helpers ------------------------------------------------------------

const liveCloudRunProgram = `package main

import (
	"os"

	"github.com/pulumi/pulumi/sdk/v3/go/pulumi"

	"github.com/cloudvoyant/openbase/libs/components/gcp"
)

func main() {
	pulumi.Run(func(ctx *pulumi.Context) error {
		_, err := gcp.NewCloudRunService(ctx, "web", &gcp.CloudRunServiceArgs{
			ProjectName:      os.Getenv("OPENBASE_TEST_APP_PROJECT"),
			GCPProject:       pulumi.String(os.Getenv("OPENBASE_TEST_GCP_PROJECT")),
			GCPProjectNumber: pulumi.String(os.Getenv("OPENBASE_TEST_GCP_PROJECT_NUMBER")),
			Image:            pulumi.String("us-docker.pkg.dev/cloudrun/container/hello"),
			Revision:         "v1",
		})
		return err
	})
}
`

func probeViaBasedProxy(t *testing.T, h *basedHarness, proxyArgs []string, reqPath string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sharedBasedBin, proxyArgs...)
	cmd.Dir = h.workDir
	cmd.Env = append(os.Environ(), h.baseEnv...)
	stdoutPipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	require.NoError(t, cmd.Start())

	reader := bufio.NewReader(stdoutPipe)
	banner, readErr := reader.ReadString('\n')
	require.NoError(t, readErr, "stderr: %s", stderrBuf.String())
	require.Contains(t, banner, "http://127.0.0.1:")

	startIdx := strings.Index(banner, "http://127.0.0.1:")
	endIdx := strings.Index(banner[startIdx:], " ")
	localBase := banner[startIdx : startIdx+endIdx]

	resp, httpErr := (&http.Client{Timeout: 15 * time.Second}).Get(localBase + reqPath)
	require.NoError(t, httpErr)
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	_ = cmd.Process.Signal(syscall.SIGINT)
	require.NoError(t, cmd.Wait())
	return string(body)
}
