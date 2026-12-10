// Package logging builds the application's slog logger from the server
// config: the level, and the format the lines are written in.
package logging

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
)

// Formats accepted by server.log_format.
const (
	FormatText = "text" // key=value lines, for reading in a terminal
	FormatJSON = "json" // one JSON object per line, slog's own field names
	FormatECS  = "ecs"  // JSON with Elastic Common Schema field names
)

// ecsVersion is the ECS version the ecs format's field names follow.
const ecsVersion = "8.11.0"

// ParseLevel turns server.log_level into a slog level. Empty means info.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("unknown log_level %q: use debug, info, warn or error", s)
}

// New returns a logger writing to w in the given format. Empty format means
// text. version is reported as service.version in the ecs format.
func New(w io.Writer, level slog.Level, format, version string) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatText:
		return slog.New(contextHandler{slog.NewTextHandler(w, opts)}), nil
	case FormatJSON:
		return slog.New(contextHandler{slog.NewJSONHandler(w, opts)}), nil
	case FormatECS:
		opts.ReplaceAttr = ecsAttr
		return slog.New(contextHandler{slog.NewJSONHandler(w, opts)}).With(
			"ecs.version", ecsVersion,
			"service.name", "asiakirjat",
			"service.version", version,
		), nil
	}
	return nil, fmt.Errorf("unknown log_format %q: use text, json or ecs", format)
}

// ecsAttr renames slog's built-in keys to their ECS fields, so Filebeat or
// Fluent Bit can ship the lines to Elasticsearch without a mapping step.
// Elasticsearch expands the dotted keys into objects.
func ecsAttr(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		if t, ok := a.Value.Any().(time.Time); ok {
			return slog.String("@timestamp", t.UTC().Format(time.RFC3339Nano))
		}
		a.Key = "@timestamp"
	case slog.LevelKey:
		return slog.String("log.level", strings.ToLower(a.Value.String()))
	case slog.MessageKey:
		a.Key = "message"
	case "error":
		a.Key = "error.message"
	}
	return a
}
