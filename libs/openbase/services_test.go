package openbase

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Tests ----------------------------------------------------------------------

func TestServices(t *testing.T) {
	t.Run("given an upstream HTTP gateway enforcing bypass secret and Bearer JWT", func(t *testing.T) {
		var observedHost string
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observedHost = r.Host
			if r.Header.Get(DefaultBypassHeader) == "secret-bypass" {
				_, _ = fmt.Fprintf(w, `{"auth":"bypass","path":%q}`, r.URL.Path)
				return
			}
			if r.Header.Get("Authorization") == "Bearer jwt-tok" {
				_, _ = fmt.Fprintf(w, `{"auth":"jwt","path":%q}`, r.URL.Path)
				return
			}
			w.Header().Set("Location", "https://accounts.google.com/oauth2")
			w.WriteHeader(http.StatusFound)
		}))
		defer gateway.Close()

		gwAddr := strings.TrimPrefix(gateway.URL, "http://")
		outputs := &StackOutputs{
			StackRef: "organization/difflab-io/preview-pr-42",
			Raw:      map[string]any{"protectionBypassSecret": "secret-bypass"},
			Manifest: Manifest{
				Resources: map[string]ManifestResource{
					"grpc-api": {Kind: "k8s-service", Attributes: map[string]string{"url": "https://grpc-pr-42.based.cloudvoyant.io", "visibility": "authenticated", "namespace": "difflab-io-preview-pr-42"}},
					"ops":      {Kind: "k8s-service", Attributes: map[string]string{"url": "https://ops-pr-42.based.cloudvoyant.io", "visibility": "internal", "namespace": "difflab-io-preview-pr-42"}},
					"web":      {Kind: "k8s-service", Attributes: map[string]string{"url": "https://web-pr-42.based.cloudvoyant.io", "visibility": "public", "namespace": "difflab-io-preview-pr-42"}},
					"worker":   {Kind: "k8s-service", Attributes: map[string]string{"url": "http://worker.difflab-io-preview-pr-42.svc.cluster.local", "visibility": "private", "namespace": "difflab-io-preview-pr-42"}},
				},
			},
		}
		client := NewClient(ClientConfig{
			HTTPClient: gateway.Client(),
			EnvLookup:  func(string) string { return "" },
		})

		t.Run("when extracting services across k8s, Cloud Run, and Vercel on preview-pr-42, then all providers and 4-tier Gateway auth labels are returned", func(t *testing.T) {
			// Arrange
			multiProvider := Manifest{
				Resources: map[string]ManifestResource{
					"api":      {Kind: "gcp-cloud-run", Attributes: map[string]string{"url": "https://api-pr-42.gcp.based.cloudvoyant.io", "visibility": "authenticated"}},
					"frontend": {Kind: "vercel-webapp", Attributes: map[string]string{"url": "https://web-pr-42.vercel.app", "visibility": "public"}},
					"ops":      {Kind: "k8s-service", Attributes: map[string]string{"url": "https://ops-pr-42.based.cloudvoyant.io", "visibility": "internal", "namespace": "difflab-io-preview-pr-42"}},
					"worker":   {Kind: "k8s-service", Attributes: map[string]string{"url": "http://worker.difflab-io-preview-pr-42.svc.cluster.local", "visibility": "private", "namespace": "difflab-io-preview-pr-42"}},
				},
			}

			// Act
			svcs := ExtractServices(multiProvider, "preview-pr-42")

			// Assert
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

		t.Run("when calling DoServiceRequest with unauth, bypass, jwt, and private services", func(t *testing.T) {
			// Arrange
			ops, err := FindService(outputs, "preview-pr-42", "ops")
			require.NoError(t, err)
			worker, err := FindService(outputs, "preview-pr-42", "worker")
			require.NoError(t, err)

			// Act
			unauthResp, unauthErr := client.DoServiceRequest(context.Background(), outputs, ops, ServiceRequestOptions{Path: "/healthz", Unauth: true, GatewayAddr: gwAddr})
			bypassResp, bypassErr := client.DoServiceRequest(context.Background(), outputs, ops, ServiceRequestOptions{Path: "/healthz", GatewayAddr: gwAddr})
			jwtResp, jwtErr := client.DoServiceRequest(context.Background(), outputs, ops, ServiceRequestOptions{Path: "/healthz", JWT: "jwt-tok", GatewayAddr: gwAddr})
			privResp, privErr := client.DoServiceRequest(context.Background(), outputs, worker, ServiceRequestOptions{Path: "/healthz"})
			if privResp != nil {
				_ = privResp.Body.Close()
			}

			// Assert
			require.NoError(t, unauthErr)
			defer func() { _ = unauthResp.Body.Close() }()
			require.Equal(t, http.StatusFound, unauthResp.StatusCode)
			require.Equal(t, "ops-pr-42.based.cloudvoyant.io", observedHost)

			require.NoError(t, bypassErr)
			defer func() { _ = bypassResp.Body.Close() }()
			bypassBody, _ := io.ReadAll(bypassResp.Body)
			require.Equal(t, http.StatusOK, bypassResp.StatusCode)
			require.Contains(t, string(bypassBody), `"auth":"bypass"`)

			require.NoError(t, jwtErr)
			defer func() { _ = jwtResp.Body.Close() }()
			jwtBody, _ := io.ReadAll(jwtResp.Body)
			require.Equal(t, http.StatusOK, jwtResp.StatusCode)
			require.Contains(t, string(jwtBody), `"auth":"jwt"`)

			require.ErrorIs(t, privErr, ErrPrivateServiceNoExternalURL)
		})
	})
}
