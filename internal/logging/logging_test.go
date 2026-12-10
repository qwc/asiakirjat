package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestECSFieldNames(t *testing.T) {
	var buf bytes.Buffer
	logger, err := New(&buf, slog.LevelInfo, "ecs", Service{Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	logger.Warn("upload refused", "project", "docs", "error", errors.New("boom"))

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not one JSON object: %q: %v", buf.String(), err)
	}
	want := map[string]any{
		"message":         "upload refused",
		"log.level":       "warn",
		"error.message":   "boom",
		"project":         "docs",
		"ecs.version":     ecsVersion,
		"service.name":    "asiakirjat",
		"service.version": "1.2.3",
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s = %v, want %v", k, line[k], v)
		}
	}
	for _, k := range []string{"msg", "level", "time", "error"} {
		if _, ok := line[k]; ok {
			t.Errorf("slog key %q not renamed", k)
		}
	}
	ts, _ := line["@timestamp"].(string)
	if parsed, err := time.Parse(time.RFC3339Nano, ts); err != nil || parsed.Location() != time.UTC {
		t.Errorf("@timestamp %q is not RFC 3339 UTC", ts)
	}
}

// Only top-level keys are renamed: an attribute group's own "error" stays.
func TestECSLeavesGroupedKeys(t *testing.T) {
	var buf bytes.Buffer
	logger, _ := New(&buf, slog.LevelInfo, "ecs", Service{Version: "dev"})
	logger.Info("x", slog.Group("http", "error", "kept"))
	if !strings.Contains(buf.String(), `"http":{"error":"kept"}`) {
		t.Errorf("grouped key renamed: %s", buf.String())
	}
}

func TestFormats(t *testing.T) {
	for format, prefix := range map[string]string{"": "time=", "text": "time=", "JSON": `{"time":`} {
		var buf bytes.Buffer
		logger, err := New(&buf, slog.LevelInfo, format, Service{Version: "dev"})
		if err != nil {
			t.Fatalf("%q: %v", format, err)
		}
		logger.Info("hello")
		if !strings.HasPrefix(buf.String(), prefix) {
			t.Errorf("format %q wrote %q", format, buf.String())
		}
	}
	if _, err := New(&bytes.Buffer{}, slog.LevelInfo, "xml", Service{Version: "dev"}); err == nil {
		t.Error("unknown format accepted")
	}
}

func TestParseLevel(t *testing.T) {
	for in, want := range map[string]slog.Level{"": slog.LevelInfo, "DEBUG": slog.LevelDebug, "warning": slog.LevelWarn, "error": slog.LevelError} {
		if got, err := ParseLevel(in); err != nil || got != want {
			t.Errorf("ParseLevel(%q) = %v, %v", in, got, err)
		}
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Error("unknown level accepted")
	}
}

// Lines logged with a request's context carry its ID; others do not.
func TestContextCarriesRequestID(t *testing.T) {
	var buf bytes.Buffer
	logger, _ := New(&buf, slog.LevelInfo, "json", Service{Version: "dev"})
	ctx := WithRequest(context.Background(), &Request{ID: "abc123"})
	logger.With("project", "docs").InfoContext(ctx, "inside")
	logger.Info("outside")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if !strings.Contains(lines[0], `"http.request.id":"abc123"`) {
		t.Errorf("request id missing: %s", lines[0])
	}
	if strings.Contains(lines[1], "http.request.id") {
		t.Errorf("request id outside a request: %s", lines[1])
	}
}

func TestSetUserOutsideRequestIsHarmless(t *testing.T) {
	SetUser(context.Background(), "nobody")
	req := &Request{}
	SetUser(WithRequest(context.Background(), req), "alice")
	if req.User != "alice" {
		t.Errorf("user = %q", req.User)
	}
}

// Several instances shipping to one log store can be told apart: the ecs
// format names the instance as service.name and the replica as
// service.node.name; text and json add an instance field only when set.
func TestInstanceName(t *testing.T) {
	svc := Service{Version: "1.0", Instance: "team-docs", Node: "asiakirjat-7d9f-abc"}
	line := func(format string, svc Service) string {
		var buf bytes.Buffer
		logger, err := New(&buf, slog.LevelInfo, format, svc)
		if err != nil {
			t.Fatal(err)
		}
		logger.Info("hello")
		return buf.String()
	}

	var ecs map[string]any
	if err := json.Unmarshal([]byte(line("ecs", svc)), &ecs); err != nil {
		t.Fatal(err)
	}
	if ecs["service.name"] != "team-docs" || ecs["service.node.name"] != "asiakirjat-7d9f-abc" {
		t.Errorf("ecs: service.name=%v service.node.name=%v", ecs["service.name"], ecs["service.node.name"])
	}
	if _, ok := ecs["instance"]; ok {
		t.Error("ecs also carries instance; service.name is the field there")
	}

	if got := line("json", svc); !strings.Contains(got, `"instance":"team-docs"`) {
		t.Errorf("json without instance: %s", got)
	}
	if got := line("text", svc); !strings.Contains(got, "instance=team-docs") {
		t.Errorf("text without instance: %s", got)
	}

	// Unset: ecs falls back to asiakirjat, the others add nothing.
	var unnamed map[string]any
	json.Unmarshal([]byte(line("ecs", Service{Version: "1.0"})), &unnamed)
	if unnamed["service.name"] != "asiakirjat" {
		t.Errorf("default service.name = %v", unnamed["service.name"])
	}
	if got := line("json", Service{Version: "1.0"}); strings.Contains(got, "instance") {
		t.Errorf("json carries an instance that was not set: %s", got)
	}
}
