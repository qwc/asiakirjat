package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"testing"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
)

// Issue #159: an upload can mark its version as latest. By default that is a
// temporary pin, which holds until a semver-higher version is uploaded;
// latest=permanent holds until someone moves or removes it.

type latestFixture struct {
	app     *testApp
	project *database.Project
	token   string
}

func newLatestFixture(t *testing.T) *latestFixture {
	t.Helper()
	app := setupTestApp(t)
	ctx := context.Background()
	project := seedProject(t, app, "docs", "Docs", true)
	robot := &database.User{Username: "docs-bot", AuthSource: "robot", Role: "viewer", IsRobot: true}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}
	if err := app.handler.accessGrants.Grant(ctx, &database.AccessGrant{
		UserID: &robot.ID, ProjectID: &project.ID, Role: database.GrantRoleEditor, Source: database.GrantSourceManual,
	}); err != nil {
		t.Fatal(err)
	}
	raw, _ := auth.GenerateToken(32)
	if err := app.handler.tokens.Create(ctx, &database.APIToken{
		UserID: robot.ID, ProjectID: &project.ID, TokenHash: auth.HashToken(raw), Name: "ci", Scopes: "upload",
	}); err != nil {
		t.Fatal(err)
	}
	return &latestFixture{app: app, project: project, token: raw}
}

// upload pushes a version through the API, with a latest field unless it is
// empty, and returns the status and the decoded response.
func (f *latestFixture) upload(t *testing.T, version, latest string) (int, map[string]string) {
	t.Helper()
	zipBuf := createTestZip(t, map[string]string{"index.html": "<html>" + version + "</html>"})
	body := new(bytes.Buffer)
	w := multipart.NewWriter(body)
	w.WriteField("version", version)
	if latest != "" {
		w.WriteField("latest", latest)
	}
	part, _ := w.CreateFormFile("archive", "docs.zip")
	part.Write(zipBuf.Bytes())
	w.Close()

	req, _ := http.NewRequest("POST", f.app.server.URL+"/api/project/docs/upload", body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+f.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	out := map[string]string{}
	json.Unmarshal(raw, &out)
	if resp.StatusCode != http.StatusOK && out["error"] == "" {
		out["error"] = string(raw)
	}
	return resp.StatusCode, out
}

// pin returns the project's pinned tag ("" for none) and whether it is permanent.
func (f *latestFixture) pin(t *testing.T) (string, bool) {
	t.Helper()
	p, err := f.app.handler.projects.GetByID(context.Background(), f.project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.PinnedVersion == nil {
		return "", p.PinPermanent
	}
	return *p.PinnedVersion, p.PinPermanent
}

func (f *latestFixture) mustUpload(t *testing.T, version, latest string) {
	t.Helper()
	if status, out := f.upload(t, version, latest); status != http.StatusOK {
		t.Fatalf("uploading %s (latest=%q): %d %v", version, latest, status, out)
	}
}

func TestUploadLatestPinsTemporarilyUntilAHigherVersion(t *testing.T) {
	f := newLatestFixture(t)

	status, out := f.upload(t, "v1.2.0", "true")
	if status != http.StatusOK || out["latest"] != "temporary" {
		t.Fatalf("expected 200 with latest=temporary, got %d %v", status, out)
	}
	if tag, permanent := f.pin(t); tag != "v1.2.0" || permanent {
		t.Fatalf("expected a temporary pin on v1.2.0, got %q permanent=%v", tag, permanent)
	}

	// Neither a branch build nor a backport unseats it.
	for _, v := range []string{"main", "v1.1.5", "v1.2.0-rc2"} {
		f.mustUpload(t, v, "")
		if tag, _ := f.pin(t); tag != "v1.2.0" {
			t.Fatalf("after uploading %s: expected the pin to stay on v1.2.0, got %q", v, tag)
		}
	}

	// A semver-higher version does.
	f.mustUpload(t, "v1.3.0", "")
	if tag, _ := f.pin(t); tag != "" {
		t.Errorf("expected v1.3.0 to release the temporary pin, still pinned to %q", tag)
	}
}

func TestUploadLatestPermanentHoldsAgainstHigherVersions(t *testing.T) {
	f := newLatestFixture(t)

	f.mustUpload(t, "v1.2.0", "permanent")
	f.mustUpload(t, "v2.0.0", "")
	if tag, permanent := f.pin(t); tag != "v1.2.0" || !permanent {
		t.Errorf("expected the permanent pin to stay on v1.2.0, got %q permanent=%v", tag, permanent)
	}

	// An explicit latest on a later upload moves it, and says how it holds.
	f.mustUpload(t, "v2.0.1", "true")
	if tag, permanent := f.pin(t); tag != "v2.0.1" || permanent {
		t.Errorf("expected a temporary pin on v2.0.1, got %q permanent=%v", tag, permanent)
	}
}

func TestUploadLatestRejectsUnknownValues(t *testing.T) {
	f := newLatestFixture(t)

	status, out := f.upload(t, "v1.0.0", "forever")
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400 for latest=forever, got %d %v", status, out)
	}
	if _, err := f.app.handler.versions.GetByProjectAndTag(context.Background(), f.project.ID, "v1.0.0"); err == nil {
		t.Error("expected nothing to be stored when the latest option is refused")
	}
}

// The pin is what the rest of the application calls latest: the permalink
// serves it, not the highest version.
func TestUploadLatestIsWhatTheLatestPermalinkServes(t *testing.T) {
	f := newLatestFixture(t)
	f.mustUpload(t, "v2.0.0", "")
	f.mustUpload(t, "v1.9.0", "permanent")

	resp, err := http.Get(f.app.server.URL + "/project/docs/latest/index.html")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if !bytes.HasPrefix(body, []byte("<html>v1.9.0</html>")) {
		t.Errorf("expected /latest/ to serve v1.9.0, got %q", body[:min(len(body), 40)])
	}
}
