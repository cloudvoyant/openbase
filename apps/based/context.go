package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Public API -----------------------------------------------------------------

// BasedContext holds the CLI's org-scoped OpenBase SDK Client (carrying BackendURL, Org, Logger, and HTTPClient) and flags.
type BasedContext struct {
	// Client is the OpenBase SDK client injected into all CLI subcommands.
	Client *openbase.Client
	// Verbose enables structured debug logging via Client.Logger.
	Verbose bool
}

// NewDefaultBasedContext returns a production BasedContext backed by the OpenBase SDK Client.
func NewDefaultBasedContext() *BasedContext {
	return &BasedContext{
		Client: openbase.NewClient(openbase.ClientConfig{}),
	}
}

// Private helpers ------------------------------------------------------------

func (b *BasedContext) client() *openbase.Client {
	if b != nil && b.Client != nil {
		return b.Client
	}
	return openbase.NewClient(openbase.ClientConfig{})
}

func (b *BasedContext) configureLogger(stderr io.Writer) {
	if !b.Verbose || b.Client == nil {
		return
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	b.Client.Logger = slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
