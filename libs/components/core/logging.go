package core

import (
	"encoding/json"
	"maps"
	"os"
	"strings"
	"time"
)

// Public API -----------------------------------------------------------------

// LogEvent emits a single-line JSONL structured log record to stderr when OPENBASE_LOG_FORMAT=json is set.
func LogEvent(level, logger, message string, fields map[string]any) {
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("OPENBASE_LOG_FORMAT")), "json") {
		return
	}
	rec := map[string]any{
		"@timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"level":      strings.ToUpper(strings.TrimSpace(level)),
		"logger":     logger,
		"message":    message,
	}
	maps.Copy(rec, fields)
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_, _ = os.Stderr.Write(append(raw, '\n'))
}
