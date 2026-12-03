package testutils

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Public API -----------------------------------------------------------------

// FormatPrettyLogChunk converts raw CLI transcripts and JSONL log lines into color-emoji pretty logs matching Difflab's style.
func FormatPrettyLogChunk(chunk string) string {
	trailingNewline := strings.HasSuffix(chunk, "\n")
	trimmed := strings.TrimSuffix(chunk, "\n")
	rawLines := strings.Split(trimmed, "\n")
	formatted := make([]string, len(rawLines))
	for i, line := range rawLines {
		formatted[i] = formatPrettyLogLine(line)
	}
	out := strings.Join(formatted, "\n")
	if trailingNewline {
		return out + "\n"
	}
	return out
}

// Private helpers ------------------------------------------------------------

func formatPrettyLogLine(line string) string {
	trimmed := strings.TrimSpace(line)
	if jsonPart, ok := extractJSONObject(trimmed); ok {
		var parsed map[string]any
		if json.Unmarshal([]byte(jsonPart), &parsed) == nil && parsed != nil {
			return formatJSONLogRecord(parsed)
		}
	}
	if strings.HasPrefix(trimmed, "exit_code: ") {
		badge := "🔴"
		if trimmed == "exit_code: 0" {
			badge = "🟢"
		}
		return badge + " " + trimmed
	}
	return line
}

func extractJSONObject(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		return trimmed, true
	}
	// Pulumi prefixes stderr lines with resource metadata before the JSON payload.
	if idx := strings.Index(trimmed, "{\"@timestamp\":"); idx >= 0 && strings.HasSuffix(trimmed, "}") {
		return trimmed[idx:], true
	}
	return "", false
}

func formatJSONLogRecord(record map[string]any) string {
	ts, _ := record["@timestamp"].(string)
	level, _ := record["level"].(string)
	level = strings.ToUpper(strings.TrimSpace(level))
	logger, _ := record["logger"].(string)
	msg, hasMsg := record["message"].(string)
	if !hasMsg {
		msg, _ = record["event"].(string)
	}

	header := buildPrettyHeader(ts, level, logger, msg)
	extras := formatExtraFields(record, hasMsg)
	if len(extras) == 0 {
		if header != "" {
			return header
		}
		raw, _ := json.Marshal(record)
		return string(raw)
	}
	if header == "" {
		return strings.Join(extras, "\n")
	}
	return header + "\n" + strings.Join(extras, "\n")
}

func buildPrettyHeader(ts, level, logger, msg string) string {
	shortTime := ""
	if ts != "" {
		if _, after, ok := strings.Cut(ts, "T"); ok {
			shortTime = strings.TrimSuffix(after, "Z")
		} else {
			shortTime = ts
		}
	}
	var parts []string
	switch {
	case level != "" && shortTime != "":
		parts = append(parts, fmt.Sprintf("%s %s|%s:", levelBadge(level), level, shortTime))
	case level != "":
		parts = append(parts, fmt.Sprintf("%s %s:", levelBadge(level), level))
	case shortTime != "":
		parts = append(parts, shortTime+":")
	}
	if logger != "" {
		parts = append(parts, "["+logger+"]")
	}
	if msg != "" {
		parts = append(parts, msg)
	}
	return strings.Join(parts, " ")
}

func formatExtraFields(record map[string]any, hasMsg bool) []string {
	keys := make([]string, 0, len(record))
	for k := range record {
		if k == "@timestamp" || k == "level" || k == "logger" || k == "message" || (!hasMsg && k == "event") {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	lines := make([]string, 0, len(keys))
	for _, k := range keys {
		lines = append(lines, fmt.Sprintf("  %s=%s", k, formatPrettyValue(record[k])))
	}
	return lines
}

func levelBadge(level string) string {
	switch level {
	case "TRACE":
		return "⚪"
	case "DEBUG":
		return "🔵"
	case "INFO":
		return "🟢"
	case "WARN", "WARNING":
		return "🟡"
	case "ERROR":
		return "🔴"
	case "FATAL":
		return "💥"
	default:
		return "▫️"
	}
}

func formatPrettyValue(v any) string {
	if v == nil {
		return "null"
	}
	if s, ok := v.(string); ok {
		return s
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(raw)
}
