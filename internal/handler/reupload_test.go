package handler

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
)

// seedUploadToken creates a robot with editor rights on the project and
// returns a token for it, the way a CI pipeline uploads.
func seedUploadToken(t *testing.T, app *testApp, project *database.Project) string {
	t.Helper()
	ctx := context.Background()
	robot := &database.User{Username: "ci-bot", AuthSource: "robot", Role: "editor", IsRobot: true}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}
	grantRole(t, app, project.ID, robot.ID, "editor")
	raw, _ := auth.GenerateToken(32)
	if err := app.handler.tokens.Create(ctx, &database.APIToken{
		UserID: robot.ID, TokenHash: auth.HashToken(raw), Name: "ci", Scopes: "upload",
	}); err != nil {
		t.Fatal(err)
	}
	return raw
}

func uploadArchive(t *testing.T, app *testApp, token, slug, tag, filename string, archive []byte) (int, string) {
	t.Helper()
	body := new(bytes.Buffer)
	w := multipart.NewWriter(body)
	w.WriteField("version", tag)
	part, _ := w.CreateFormFile("archive", filename)
	part.Write(archive)
	w.Close()

	req, _ := http.NewRequest("POST", app.server.URL+"/api/project/"+slug+"/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func fetchDoc(t *testing.T, app *testApp, path string) (int, string) {
	t.Helper()
	resp, err := http.Get(app.server.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Issue #172: a re-upload must serve exactly the new archive.
func TestReuploadRemovesFilesTheNewArchiveLacks(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)

	first := createTestZip(t, map[string]string{"a.html": "first a", "b.html": "first b"})
	if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", first.Bytes()); code != http.StatusOK {
		t.Fatalf("first upload: %d %s", code, body)
	}
	second := createTestZip(t, map[string]string{"a.html": "second a"})
	if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", second.Bytes()); code != http.StatusOK {
		t.Fatalf("re-upload: %d %s", code, body)
	}

	if code, body := fetchDoc(t, app, "/project/proj/main/a.html"); code != http.StatusOK || !strings.HasPrefix(body, "second a") {
		t.Errorf("a.html = %d %.40q, want the re-uploaded content", code, body)
	}
	if code, _ := fetchDoc(t, app, "/project/proj/main/b.html"); code != http.StatusNotFound {
		t.Errorf("b.html = %d, want 404: the re-uploaded archive does not contain it", code)
	}
}

// Issue #173: a failed re-upload must leave the version as it was.
func TestFailedReuploadKeepsPreviousVersion(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)

	good := createTestZip(t, map[string]string{"index.html": "working docs"})
	if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", good.Bytes()); code != http.StatusOK {
		t.Fatalf("first upload: %d %s", code, body)
	}
	// Two top-level entries, so no common root is stripped and the parent
	// path fails extraction after the other file may already be written.
	evil := createTestZip(t, map[string]string{"index.html": "half-written", "../evil.html": "x"})
	if code, _ := uploadArchive(t, app, token, "proj", "main", "docs.zip", evil.Bytes()); code != http.StatusBadRequest {
		t.Fatalf("re-upload with a parent path = %d, want 400", code)
	}
	if code, _ := uploadArchive(t, app, token, "proj", "main", "docs.zip", []byte("not a zip")); code != http.StatusBadRequest {
		t.Fatalf("re-upload of garbage = %d, want 400", code)
	}

	if code, body := fetchDoc(t, app, "/project/proj/main/index.html"); code != http.StatusOK || !strings.HasPrefix(body, "working docs") {
		t.Errorf("index.html = %d %.40q, want the previous upload still served", code, body)
	}
}

// Issue #176: a re-upload through the API restarts the retention clock, as
// one through the web form always did.
func TestAPIReuploadRestartsRetentionClock(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)
	ctx := context.Background()

	zip := createTestZip(t, map[string]string{"index.html": "docs"})
	if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", zip.Bytes()); code != http.StatusOK {
		t.Fatalf("first upload: %d %s", code, body)
	}
	v, err := app.handler.versions.GetByProjectAndTag(ctx, project.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	v.CreatedAt = time.Now().AddDate(0, 0, -20)
	if err := app.handler.versions.Update(ctx, v); err != nil {
		t.Fatal(err)
	}

	if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", zip.Bytes()); code != http.StatusOK {
		t.Fatalf("re-upload: %d %s", code, body)
	}
	v, err = app.handler.versions.GetByProjectAndTag(ctx, project.ID, "main")
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(v.CreatedAt); age > time.Hour {
		t.Errorf("version is %v old after a re-upload; retention must count from the re-upload", age.Round(time.Hour))
	}
}
