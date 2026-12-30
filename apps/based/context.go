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

// BasedContext holds the CLI's shared OpenBase SDK Client (carrying Backend, Logger, and HTTPClient) and flags.
type BasedContext struct {
	// Client is the OpenBase SDK client injected into all CLI subcommands.
	Client *openbase.Client
	// Verbose enables structured debug logging via Client.Logger.
	Verbose bool
}

// NewDefaultBasedContext returns a production BasedContext backed by the OpenBase SDK Client.
func NewDefaultBasedContext() *BasedContext {
	return &BasedContext{
		Client: openbase.NewClient(openbase.BackendConfig{}, ""),
	}
}

// Private helpers ------------------------------------------------------------

func (b *BasedContext) backend() *openbase.Backend {
	if b != nil && b.Client != nil {
		return b.Client.DefaultBackend()
	}
	return openbase.NewClient(openbase.BackendConfig{}, "").DefaultBackend()
}

func (b *BasedContext) configureLogger(stderr io.Writer) {
	if !b.Verbose || b.Client == nil {
		return
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b.Client.Logger = logger
	b.backend().Logger = logger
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
