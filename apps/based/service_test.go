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
)

// Tests ----------------------------------------------------------------------

func TestServiceCommands(t *testing.T) {
	t.Run("given an upstream HTTP gateway enforcing x-openbase-protection-bypass and Bearer JWT", func(t *testing.T) {
		var observedHost string
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observedHost = r.Host
			if r.Header.Get("x-openbase-protection-bypass") == "bypass-secret-123" {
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

		outputsByStack := map[string]string{
			"organization/platform/platform": `{
				"openbaseManifest": {
					"org": "organization",
					"resources": {
						"k8s": {
							"kind": "k8s-cluster",
							"attributes": {
								"clusterId": "org-k8s",
								"kubeconfig": "apiVersion: v1\nkind: Config\n",
								"protectionBypassHeader": "x-openbase-protection-bypass",
								"protectionBypassSecret": "bypass-secret-123"
							}
						}
					}
				}
			}`,
			"organization/difflab-io/preview-pr-42": `{
				"openbaseManifest": {
					"org": "organization",
					"project": "difflab-io",
					"resources": {
						"web": {
							"kind": "k8s-service",
							"attributes": {
								"url": "https://difflab-io-pr-42.gcp.cloudvoyant.io",
								"externalUrl": "https://difflab-io-pr-42.gcp.cloudvoyant.io",
								"internalUrl": "http://web.difflab-io-preview-pr-42.svc.cluster.local",
								"visibility": "public",
								"namespace": "difflab-io-preview-pr-42",
								"clusterId": "org-k8s"
							}
						},
						"grpc-api": {
							"kind": "k8s-service",
							"attributes": {
								"url": "https://grpc-pr-42.gcp.cloudvoyant.io",
								"externalUrl": "https://grpc-pr-42.gcp.cloudvoyant.io",
								"internalUrl": "http://grpc-api.difflab-io-preview-pr-42.svc.cluster.local",
								"visibility": "authenticated",
								"namespace": "difflab-io-preview-pr-42",
								"clusterId": "org-k8s"
							}
						},
						"ops": {
							"kind": "k8s-service",
							"attributes": {
								"url": "https://ops-pr-42.gcp.cloudvoyant.io",
								"externalUrl": "https://ops-pr-42.gcp.cloudvoyant.io",
								"internalUrl": "http://ops.difflab-io-preview-pr-42.svc.cluster.local",
								"visibility": "internal",
								"namespace": "difflab-io-preview-pr-42",
								"clusterId": "org-k8s"
							}
						},
						"worker": {
							"kind": "k8s-service",
							"attributes": {
								"url": "http://worker.difflab-io-preview-pr-42.svc.cluster.local",
								"internalUrl": "http://worker.difflab-io-preview-pr-42.svc.cluster.local",
								"visibility": "private",
								"namespace": "difflab-io-preview-pr-42",
								"clusterId": "org-k8s"
							}
						}
					}
				}
			}`,
		}

		makeOpts := func(extraRunner func(context.Context, ExecSpec) (string, error), streamFn func(context.Context, ExecSpec) error) (*CLIOptions, *fakeRunner) {
			r := &fakeRunner{
				handler: func(ctx context.Context, spec ExecSpec) (string, error) {
					if spec.Name == "pulumi" && len(spec.Args) >= 4 && spec.Args[1] == "output" {
						return outputsByStack[spec.Args[3]], nil
					}
					if extraRunner != nil {
						return extraRunner(ctx, spec)
					}
					return "", nil
				},
				stream: streamFn,
			}
			return &CLIOptions{
				Runner:     r,
				Org:        "organization",
				EnvLookup:  envMap(nil),
				HTTPClient: defaultHTTPClient,
			}, r
		}

		t.Run("when running based service ls, then public preview, authenticated, internal, and private services show accurate Gateway auth status", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"svc", "ls", "--project", "difflab-io", "--env", "preview-pr-42"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			text := out.String()
			require.Contains(t, text, "SERVICE")
			require.Contains(t, text, "GATEWAY AUTH")
			require.Contains(t, text, "preview-protected")
			require.Contains(t, text, "gateway-auth")
			require.Contains(t, text, "internal-protected")
			require.Contains(t, text, "cluster-only")
		})

		t.Run("when running based service curl --unauth on internal service, then 302 redirect location is shown without following", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--unauth", "--gateway-addr", gatewayAddr})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Equal(t, "ops-pr-42.gcp.cloudvoyant.io", observedHost)
			require.Contains(t, out.String(), "302 Found")
			require.Contains(t, out.String(), "location: https://staff-oidc.cloudvoyant.io/oauth2/auth")
		})

		t.Run("when running based service curl without --unauth, then protectionBypassSecret from platform manifest returns 200", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--gateway-addr", gatewayAddr})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), "200 OK")
			require.Contains(t, out.String(), `"auth":"bypass"`)
		})

		t.Run("when running based service curl with --jwt, then Authorization Bearer header returns 200", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"service", "curl", "ops", "/api/healthz", "--project", "difflab-io", "--env", "preview-pr-42", "--jwt", "jwt-token-xyz", "--gateway-addr", gatewayAddr})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Contains(t, out.String(), `"auth":"jwt"`)
		})

		t.Run("when running based service curl on a private service, then it fails directing the caller to proxy", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
			cmd.SetArgs([]string{"service", "curl", "worker", "/healthz", "--project", "difflab-io", "--env", "preview-pr-42"})

			// Act
			err := cmd.Execute()

			// Assert
			require.ErrorIs(t, err, ErrPrivateServiceNoExternalURL)
			require.Contains(t, err.Error(), "based service proxy worker")
		})

		t.Run("when running based service proxy on an internal service, then local reverse proxy injects bypass header", func(t *testing.T) {
			// Arrange
			opts, _ := makeOpts(nil, nil)
			cmd := NewRootCommand(opts)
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

			// Act — read the bound localhost address from startup banner and call it without auth headers.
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

		t.Run("when running based service proxy on a private service, then kubectl port-forward targets the direct service", func(t *testing.T) {
			// Arrange
			var streamSpec ExecSpec
			opts, _ := makeOpts(
				func(_ context.Context, spec ExecSpec) (string, error) {
					if spec.Name == "kubectl" && slicesContains(spec.Args, "worker-direct") {
						return "service/worker-direct", nil
					}
					return "", nil
				},
				func(_ context.Context, spec ExecSpec) error {
					streamSpec = spec
					return nil
				},
			)
			cmd := NewRootCommand(opts)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs([]string{"service", "proxy", "worker", "--project", "difflab-io", "--env", "preview-pr-42", "--port", "9090"})

			// Act
			err := cmd.Execute()

			// Assert
			require.NoError(t, err)
			require.Equal(t, "kubectl", streamSpec.Name)
			require.Contains(t, streamSpec.Args, "port-forward")
			require.Contains(t, streamSpec.Args, "svc/worker-direct")
			require.Contains(t, streamSpec.Args, "9090:80")
			require.Contains(t, out.String(), "Forwarding private service worker")
		})
	})
}

func slicesContains(items []string, needle string) bool {
	for _, s := range items {
		if s == needle {
			return true
		}
	}
	return false
}
