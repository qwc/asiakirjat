package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A handler's own log line carries the request ID, so it can be found next
// to the request log line; and a refused upload (a 4xx, the client's
// mistake) logs at warn, not error.
func TestHandlerLogCarriesRequestIDAndClientErrorsWarn(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)

	body := new(bytes.Buffer)
	w := multipart.NewWriter(body)
	w.WriteField("version", "v1")
	part, _ := w.CreateFormFile("archive", "docs.zip")
	part.Write([]byte("this is not a zip"))
	w.Close()
	req := httptest.NewRequest("POST", "/api/project/proj/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)

	rec, lines := requestLogLines(t, app, app.mux, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("upload of a broken archive = %d, want 400", rec.Code)
	}
	id := rec.Header().Get("X-Request-ID")

	var failure map[string]any
	for _, l := range lines {
		if msg, _ := l["msg"].(string); strings.HasPrefix(msg, "Failed to extract archive") {
			failure = l
		}
	}
	if failure == nil {
		t.Fatalf("no log line for the failed upload: %v", lines)
	}
	if failure["http.request.id"] != id {
		t.Errorf("failure logged without the request id %q: %v", id, failure)
	}
	if failure["level"] != "WARN" {
		t.Errorf("client error logged at %v, want WARN", failure["level"])
	}
	if failure["project"] != "proj" {
		t.Errorf("failure not logged with its project: %v", failure)
	}
	if got := accessLine(t, lines)["user.name"]; got == nil || got == "" {
		t.Error("request log does not name the token's user")
	}
}
