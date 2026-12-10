package handler

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/logging"
)

// requestLogLines serves one request through RequestLog and returns the
// response and the JSON log lines written meanwhile.
func requestLogLines(t *testing.T, app *testApp, next http.Handler, req *http.Request) (*httptest.ResponseRecorder, []map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	logger, err := logging.New(&buf, slog.LevelDebug, "json", logging.Service{Version: "dev"})
	if err != nil {
		t.Fatal(err)
	}
	app.handler.logger = logger
	rec := httptest.NewRecorder()
	app.handler.RequestLog(next).ServeHTTP(rec, req)

	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		lines = append(lines, m)
	}
	return rec, lines
}

func accessLine(t *testing.T, lines []map[string]any) map[string]any {
	t.Helper()
	for _, l := range lines {
		if l["msg"] == "http request" {
			return l
		}
	}
	t.Fatalf("no request log line in %v", lines)
	return nil
}

func TestRequestLogLine(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	req := httptest.NewRequest("GET", "/project/missing", nil)
	for _, c := range loginUser(t, app, "admin", "admin123") {
		req.AddCookie(c)
	}
	req.Header.Set("User-Agent", "curl/8")
	rec, lines := requestLogLines(t, app, app.mux, req)

	line := accessLine(t, lines)
	id := rec.Header().Get("X-Request-ID")
	if id == "" || line[logging.RequestIDKey] != id {
		t.Errorf("request id: header %q, log %v", id, line[logging.RequestIDKey])
	}
	want := map[string]any{
		"level":                     "INFO",
		"http.request.method":       "GET",
		"url.path":                  "/project/missing",
		"http.response.status_code": float64(rec.Code),
		"user.name":                 "admin",
		"user_agent.original":       "curl/8",
		"client.ip":                 "192.0.2.1",
	}
	for k, v := range want {
		if line[k] != v {
			t.Errorf("%s = %v, want %v", k, line[k], v)
		}
	}
	if b, _ := line["http.response.body.bytes"].(float64); int(b) != rec.Body.Len() {
		t.Errorf("bytes = %v, body was %d", line["http.response.body.bytes"], rec.Body.Len())
	}
	if d, _ := line["event.duration"].(float64); d <= 0 {
		t.Errorf("event.duration = %v", line["event.duration"])
	}
}

// A well-formed incoming X-Request-ID is kept; anything else is replaced.
func TestRequestLogIncomingID(t *testing.T) {
	app := setupTestApp(t)
	for incoming, keep := range map[string]bool{
		"lb-1234.abc_DEF":       true,
		"has space":             false,
		"line\nbreak":           false,
		strings.Repeat("a", 65): false,
	} {
		req := httptest.NewRequest("GET", "/healthz", nil)
		req.Header.Set("X-Request-ID", incoming)
		rec, _ := requestLogLines(t, app, app.mux, req)
		if got := rec.Header().Get("X-Request-ID"); (got == incoming) != keep || got == "" {
			t.Errorf("incoming %q: response id %q, keep=%v", incoming, got, keep)
		}
	}
}

// Static files and the health check log at debug; a 5xx at warn.
func TestRequestLogLevels(t *testing.T) {
	app := setupTestApp(t)
	for path, level := range map[string]string{"/static/css/style.css": "DEBUG", "/healthz": "DEBUG"} {
		_, lines := requestLogLines(t, app, app.mux, httptest.NewRequest("GET", path, nil))
		if got := accessLine(t, lines)["level"]; got != level {
			t.Errorf("%s logged at %v, want %s", path, got, level)
		}
	}
	failing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	_, lines := requestLogLines(t, app, failing, httptest.NewRequest("GET", "/x", nil))
	if got := accessLine(t, lines)["level"]; got != "WARN" {
		t.Errorf("500 logged at %v, want WARN", got)
	}
}

// A panic is logged with the request's ID and shows as a 500 in the request
// log.
func TestRequestLogRecoversPanicWithID(t *testing.T) {
	app := setupTestApp(t)
	// Built per request so it picks up the logger requestLogLines installs.
	panicky := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		RecoveryMiddleware(app.handler.logger, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("kaputt")
		})).ServeHTTP(w, r)
	})
	rec, lines := requestLogLines(t, app, panicky, httptest.NewRequest("GET", "/x", nil))
	id := rec.Header().Get("X-Request-ID")
	var panicLine map[string]any
	for _, l := range lines {
		if l["msg"] == "panic recovered" {
			panicLine = l
		}
	}
	if panicLine == nil || panicLine[logging.RequestIDKey] != id {
		t.Errorf("panic not logged with the request id %q: %v", id, lines)
	}
	if got := accessLine(t, lines)["http.response.status_code"]; got != float64(500) {
		t.Errorf("status = %v, want 500", got)
	}
}

// Streaming responses (the doc overlay) flush through the request log's
// writer; the old one swallowed Flush.
func TestRequestLogPassesFlush(t *testing.T) {
	app := setupTestApp(t)
	streaming := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("writer does not implement http.Flusher")
		}
		w.Write([]byte("part"))
		f.Flush()
	})
	rec, _ := requestLogLines(t, app, streaming, httptest.NewRequest("GET", "/x", nil))
	if !rec.Flushed {
		t.Error("Flush did not reach the client")
	}
}
