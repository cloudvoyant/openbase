package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"cloud.google.com/go/storage"
)

func main() {
	port := envOr("PORT", "8080")
	mode := envOr("APP_MODE", "provider")
	service := envOr("APP_SERVICE", "app")
	env := envOr("APP_ENV", "dev")
	rev := envOr("APP_REV", "v1")
	upstreamURL := strings.TrimSpace(os.Getenv("PROVIDER_API_URL"))
	bucketName := strings.TrimSpace(os.Getenv("STORAGE_BUCKET"))

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "mode": mode, "service": service, "env": env})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready", "service": service, "env": env})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"service":     service,
			"env":         env,
			"rev":         rev,
			"upstream":    service,
			"upstreamUrl": upstreamURL,
			"bucket":      bucketName,
		})
	})
	mux.HandleFunc("/call-upstream", func(w http.ResponseWriter, r *http.Request) {
		if upstreamURL == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "PROVIDER_API_URL is empty"})
			return
		}
		client := &http.Client{Timeout: 4 * time.Second}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(upstreamURL, "/")+"/", nil)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "target": upstreamURL})
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "target": upstreamURL})
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/gcs-probe", func(w http.ResponseWriter, r *http.Request) {
		if bucketName == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "STORAGE_BUCKET is empty"})
			return
		}
		if os.Getenv("GOOGLE_APPLICATION_CREDENTIALS") != "" {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "static GOOGLE_APPLICATION_CREDENTIALS must not be set"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		client, err := storage.NewClient(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		defer func() { _ = client.Close() }()
		key := "wi-probe-" + env + ".txt"
		payload := "keyless-workload-identity-" + service + "-" + env
		wc := client.Bucket(bucketName).Object(key).NewWriter(ctx)
		if _, err := wc.Write([]byte(payload)); err != nil {
			_ = wc.Close()
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if err := wc.Close(); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		rc, err := client.Bucket(bucketName).Object(key).NewReader(ctx)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		defer func() { _ = rc.Close() }()
		got, _ := io.ReadAll(rc)
		writeJSON(w, http.StatusOK, map[string]any{
			"bucket":     bucketName,
			"key":        key,
			"value":      string(got),
			"staticKeys": 0,
		})
	})

	log.Printf("listening on :%s (mode=%s service=%s env=%s)", port, mode, service, env)
	srv := &http.Server{Addr: ":" + port, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func envOr(k, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
