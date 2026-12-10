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

// Service identifies what is logging. Several instances of Asiakirjat for
// different purposes can then be told apart in one log store.
type Service struct {
	Version string
	// Instance names this instance, from server.instance_name. In the ecs
	// format it is service.name (ECS: one name per service, shared by its
	// replicas), "asiakirjat" when empty; in text and json it is the
	// instance field, left out when empty.
	Instance string
	// Node tells replicas of one instance apart: the hostname, which is the
	// pod name on Kubernetes. ecs only, as service.node.name.
	Node string
}

// New returns a logger writing to w in the given format. Empty format means
// text.
func New(w io.Writer, level slog.Level, format string, svc Service) (*slog.Logger, error) {
	opts := &slog.HandlerOptions{Level: level}
	var logger *slog.Logger
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", FormatText:
		logger = slog.New(contextHandler{slog.NewTextHandler(w, opts)})
	case FormatJSON:
		logger = slog.New(contextHandler{slog.NewJSONHandler(w, opts)})
	case FormatECS:
		opts.ReplaceAttr = ecsAttr
		name := svc.Instance
		if name == "" {
			name = "asiakirjat"
		}
		attrs := []any{
			"ecs.version", ecsVersion,
			"service.name", name,
			"service.version", svc.Version,
		}
		if svc.Node != "" {
			attrs = append(attrs, "service.node.name", svc.Node)
		}
		return slog.New(contextHandler{slog.NewJSONHandler(w, opts)}).With(attrs...), nil
	default:
		return nil, fmt.Errorf("unknown log_format %q: use text, json or ecs", format)
	}
	if svc.Instance != "" {
		logger = logger.With("instance", svc.Instance)
	}
	return logger, nil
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
