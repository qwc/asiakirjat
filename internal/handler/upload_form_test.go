package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClassifyUploadError(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for name, c := range map[string]struct {
		ctx    context.Context
		err    error
		status int
		is     error
	}{
		"too large":   {context.Background(), &http.MaxBytesError{Limit: 100 << 20}, 413, nil},
		"cut off":     {context.Background(), io.ErrUnexpectedEOF, 400, errUploadAborted},
		"client gone": {canceled, errors.New("read tcp: use of closed connection"), 400, errUploadAborted},
		"our disk":    {context.Background(), &fs.PathError{Op: "write", Path: "/tmp/multipart-1", Err: errors.New("no space left on device")}, 500, nil},
		"not a form":  {context.Background(), errors.New("multipart: NextPart: EOF"), 400, errUploadMalformed},
	} {
		derr := classifyUploadError(c.ctx, c.err)
		if derr.status != c.status {
			t.Errorf("%s: status %d, want %d", name, derr.status, c.status)
		}
		if c.is != nil && !errors.Is(derr.err, c.is) {
			t.Errorf("%s: cause %v is not %v", name, derr.err, c.is)
		}
	}
	if msg := classifyUploadError(context.Background(), &http.MaxBytesError{Limit: 100 << 20}).message; msg != "File too large (max 100 MB)" {
		t.Errorf("too-large message = %q", msg)
	}
}

func uploadBody(t *testing.T, tag string, archive []byte) (*bytes.Buffer, string) {
	t.Helper()
	body := new(bytes.Buffer)
	w := multipart.NewWriter(body)
	w.WriteField("version", tag)
	part, _ := w.CreateFormFile("archive", "docs.zip")
	part.Write(archive)
	w.Close()
	return body, w.FormDataContentType()
}

// #162: an upload whose connection ends early was answered "File too large"
// and left nothing in the log. It is now logged, at warn, as aborted.
func TestAbortedUploadIsLoggedAsAborted(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)

	// The connection ends partway through the file's bytes, as a cancelled
	// CI job or a dropped connection does.
	body, ctype := uploadBody(t, "v1", bytes.Repeat([]byte("0123456789"), 1000))
	cut := body.Bytes()[:body.Len()/2]
	req := httptest.NewRequest("POST", "/api/project/proj/upload", bytes.NewReader(cut))
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Authorization", "Bearer "+token)

	rec, lines := requestLogLines(t, app, app.mux, req)
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Fatal("an aborted upload is still reported as too large")
	}
	var started, aborted map[string]any
	for _, l := range lines {
		switch msg, _ := l["msg"].(string); {
		case msg == "upload started":
			started = l
		case strings.HasPrefix(msg, "Upload incomplete"):
			aborted = l
		}
	}
	if started == nil || started["project"] != "proj" {
		t.Errorf("no upload started line for proj: %v", lines)
	}
	if aborted == nil {
		t.Fatalf("aborted upload not logged: %v", lines)
	}
	if aborted["level"] != "WARN" || !strings.Contains(fmt.Sprint(aborted["error"]), "upload aborted") {
		t.Errorf("aborted upload logged as %v: %v", aborted["level"], aborted["error"])
	}
}

// A successful upload logs its start and a "version deployed" line with
// what was deployed.
func TestDeployedVersionIsLogged(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)

	archive := createTestZip(t, map[string]string{"index.html": "docs"}).Bytes()
	body, ctype := uploadBody(t, "v1", archive)
	req := httptest.NewRequest("POST", "/api/project/proj/upload", body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Authorization", "Bearer "+token)

	rec, lines := requestLogLines(t, app, app.mux, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload = %d %s", rec.Code, rec.Body.String())
	}
	var deployed map[string]any
	for _, l := range lines {
		if l["msg"] == "version deployed" {
			deployed = l
		}
	}
	if deployed == nil {
		t.Fatalf("no version deployed line: %v", lines)
	}
	want := map[string]any{"project": "proj", "version": "v1", "reupload": false,
		"file.name": "docs.zip", "file.size": float64(len(archive)), "level": "INFO"}
	for k, v := range want {
		if deployed[k] != v {
			t.Errorf("%s = %v, want %v", k, deployed[k], v)
		}
	}
	if deployed["http.request.id"] != rec.Header().Get("X-Request-ID") {
		t.Error("deployed line lacks the request id")
	}
}
