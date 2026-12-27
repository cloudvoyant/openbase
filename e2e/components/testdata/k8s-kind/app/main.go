package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	mode := envOr("APP_MODE", "provider")
	if mode == "sandbox" {
		log.Println("sandbox mode active; sleeping")
		select {}
	}
	port := envOr("PORT", "8080")
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "mode": mode})
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready", "mode": mode})
	})
	switch mode {
	case "auth-stub":
		registerAuthStubRoutes(mux)
	case "consumer":
		registerConsumerRoutes(mux)
	default:
		registerProviderRoutes(mux)
	}
	log.Printf("listening on :%s (mode=%s)", port, mode)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatal(err)
	}
}

func registerProviderRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"upstream": envOr("APP_SERVICE", "provider-api"),
			"env":      envOr("APP_ENV", "dev"),
			"rev":      envOr("APP_REV", "dev-v1"),
		})
	})
}

func registerConsumerRoutes(mux *http.ServeMux) {
	client := &http.Client{Timeout: 3 * time.Second}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"service":      envOr("APP_SERVICE", "web"),
			"env":          envOr("APP_ENV", "dev"),
			"upstreamUrl":  os.Getenv("PROVIDER_API_URL"),
			"sandboxNs":    os.Getenv("SANDBOX_NAMESPACE"),
			"sandboxTmpl":  os.Getenv("SANDBOX_TEMPLATE_NAME"),
		})
	})
	mux.HandleFunc("/call-upstream", func(w http.ResponseWriter, _ *http.Request) {
		target := strings.TrimRight(os.Getenv("PROVIDER_API_URL"), "/")
		if target == "" {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "PROVIDER_API_URL not set"})
			return
		}
		resp, err := client.Get(target + "/")
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error(), "target": target})
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	})
}

func registerAuthStubRoutes(mux *http.ServeMux) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	issuer := strings.TrimRight(envOr("OIDC_ISSUER", "http://auth-stub.openbase-gateway.svc.cluster.local"), "/")
	kid := "openbase-e2e-key-1"

	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                                issuer,
			"authorization_endpoint":                issuer + "/authorize",
			"token_endpoint":                        issuer + "/token",
			"jwks_uri":                              issuer + "/.well-known/jwks.json",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		nBytes := priv.PublicKey.N.Bytes()
		eBytes := big.NewInt(int64(priv.PublicKey.E)).Bytes()
		writeJSON(w, http.StatusOK, map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": kid,
					"n":   base64.RawURLEncoding.EncodeToString(nBytes),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
			},
		})
	})
	mux.HandleFunc("/mint-jwt", func(w http.ResponseWriter, _ *http.Request) {
		tok, err := signRS256JWT(priv, kid, issuer, envOr("JWT_AUDIENCE", "openbase-e2e"))
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"token": tok})
	})
}

func signRS256JWT(priv *rsa.PrivateKey, kid, issuer, aud string) (string, error) {
	hdrJSON, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	now := time.Now().Unix()
	payJSON, _ := json.Marshal(map[string]any{
		"iss": issuer,
		"sub": "openbase-ci-bot",
		"aud": aud,
		"iat": now,
		"exp": now + 3600,
	})
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s.%s", signingInput, base64.RawURLEncoding.EncodeToString(sig)), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
