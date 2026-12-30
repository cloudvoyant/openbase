package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Tests ----------------------------------------------------------------------

func TestServiceCommands(t *testing.T) {
	t.Run("given a real local Pulumi backend and a live HTTP gateway enforcing bypass and Bearer JWT", func(t *testing.T) {
		var observedHost string
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observedHost = r.Host
			if r.Header.Get(openbase.DefaultBypassHeader) == "bypass-secret-123" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"bypass","path":%q}`, r.URL.Path)
				return
			}
			if r.Header.Get("Authorization") == "Bearer jwt-token-xyz" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"status":"ok","auth":"jwt","path":%q}`, r.URL.Path)
				return
			}
			w.Header().Set("Location", "https://staff-oidc.cloudvoyant.io/oauth2/auth")
			w.WriteHeader(http.StatusFound)
		}))
		defer gateway.Close()

		gatewayAddr := strings.TrimPrefix(gateway.URL, "http://")
		bctx := setupRealBackendContext(t, map[[2]string]string{
			{"platform", "platform"}: `name: platform
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    resources:
      k8s:
        kind: k8s-cluster
        attributes:
          clusterId: org-k8s
          kubeconfig: "apiVersion: v1\nkind: Config\n"
          protectionBypassHeader: x-openbase-protection-bypass
          protectionBypassSecret: bypass-secret-123
`,
			{"difflab-pr", "preview-pr-42"}: `name: difflab-io
runtime: yaml
outputs:
  openbaseManifest:
    org: organization
    project: difflab-io
    resources:
      web:
        kind: k8s-service
        attributes:
          url: https://difflab-io-pr-42.based.cloudvoyant.io
          externalUrl: https://difflab-io-pr-42.based.cloudvoyant.io
          internalUrl: http://web.difflab-io-preview-pr-42.svc.cluster.local
          visibility: public
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
      grpc-api:
        kind: k8s-service
        attributes:
          url: https://grpc-pr-42.based.cloudvoyant.io
          externalUrl: https://grpc-pr-42.based.cloudvoyant.io
          internalUrl: http://grpc-api.difflab-io-preview-pr-42.svc.cluster.local
          visibility: authenticated
          namespace: difflab-io-preview-pr-42
          clusterId: org-k8s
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
`,
		})

		t.Run("when running based svc ls, then 4-tier Gateway auth labels are printed", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"svc", "ls", "--project", "difflab-io", "--env", "preview-pr-42"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			text := out.String()
			require.Contains(t, text, "GATEWAY AUTH")
			require.Contains(t, text, "preview-protected")
			require.Contains(t, text, "gateway-auth")
			require.Contains(t, text, "internal-protected")
			require.Contains(t, text, "cluster-only")
		})

		t.Run("when running based service curl with --unauth, default bypass, and --jwt", func(t *testing.T) {
			// Act 1: --unauth
			unauthCmd := NewRootCommand(bctx)
			var unauthOut bytes.Buffer
			unauthCmd.SetOut(&unauthOut)
			unauthCmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--unauth", "--gateway-addr", gatewayAddr})
			unauthErr := unauthCmd.Execute()

			// Act 2: default bypass from platform openbaseManifest
			bypassCmd := NewRootCommand(bctx)
			var bypassOut bytes.Buffer
			bypassCmd.SetOut(&bypassOut)
			bypassCmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--gateway-addr", gatewayAddr})
			bypassErr := bypassCmd.Execute()

			// Act 3: explicit --jwt
			jwtCmd := NewRootCommand(bctx)
			var jwtOut bytes.Buffer
			jwtCmd.SetOut(&jwtOut)
			jwtCmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--jwt", "jwt-token-xyz", "--gateway-addr", gatewayAddr})
			jwtErr := jwtCmd.Execute()

			// Act 4: private service rejection
			privCmd := NewRootCommand(bctx)
			privCmd.SetArgs([]string{"service", "curl", "worker", "/healthz", "--project", "difflab-io", "--env", "preview-pr-42"})
			privErr := privCmd.Execute()

			// Assert
			require.NoError(t, unauthErr)
			require.Equal(t, "ops-pr-42.based.cloudvoyant.io", observedHost)
			require.Contains(t, unauthOut.String(), "302 Found")
			require.Contains(t, unauthOut.String(), "location: https://staff-oidc.cloudvoyant.io/oauth2/auth")

			require.NoError(t, bypassErr)
			require.Contains(t, bypassOut.String(), "200 OK")
			require.Contains(t, bypassOut.String(), `"auth":"bypass"`)

			require.NoError(t, jwtErr)
			require.Contains(t, jwtOut.String(), `"auth":"jwt"`)

			require.ErrorIs(t, privErr, openbase.ErrPrivateServiceNoExternalURL)
			require.Contains(t, privErr.Error(), "based service proxy worker")
		})

		t.Run("when running based service proxy on an internal service, then local reverse proxy injects bypass header", func(t *testing.T) {
			// Arrange
			cmd := NewRootCommand(bctx)
			pr, pw := io.Pipe()
			cmd.SetOut(pw)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd.SetArgs([]string{"service", "proxy", "ops", "--project", "difflab-io", "--env", "preview-pr-42", "--port", "0", "--gateway-addr", gatewayAddr})

			done := make(chan error, 1)
			go func() {
				done <- cmd.ExecuteContext(ctx)
				_ = pw.Close()
			}()

			// Act
			buf := make([]byte, 512)
			n, readErr := pr.Read(buf)
			require.NoError(t, readErr)
			banner := string(buf[:n])
			require.Contains(t, banner, "Proxying ops (internal) -> http://127.0.0.1:")

			startIdx := strings.Index(banner, "http://127.0.0.1:")
			endIdx := strings.Index(banner[startIdx:], " ")
			localBase := banner[startIdx : startIdx+endIdx]

			resp, httpErr := (&http.Client{Timeout: 5 * time.Second}).Get(localBase + "/from-proxy")
			require.NoError(t, httpErr)
			bodyBytes, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			cancel()
			require.NoError(t, <-done)

			// Assert
			require.Equal(t, http.StatusOK, resp.StatusCode)
			var payload map[string]string
			require.NoError(t, json.Unmarshal(bodyBytes, &payload))
			require.Equal(t, "bypass", payload["auth"])
			require.Equal(t, "/from-proxy", payload["path"])
		})
	})
}
