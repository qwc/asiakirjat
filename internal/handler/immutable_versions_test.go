package handler

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

func setImmutablePattern(t *testing.T, app *testApp, project *database.Project, pattern string) {
	t.Helper()
	project.VersionImmutablePattern = &pattern
	if err := app.handler.projects.Update(context.Background(), project); err != nil {
		t.Fatal(err)
	}
}

// Issue #158: a version matching the immutable pattern is uploaded once; a
// re-upload is refused and the first upload keeps serving.
func TestImmutableVersionCannotBeOverwritten(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	setImmutablePattern(t, app, project, `^v\d+\.\d+\.\d+$`)
	token := seedUploadToken(t, app, project)

	first := createTestZip(t, map[string]string{"index.html": "first"})
	if code, body := uploadArchive(t, app, token, "proj", "v1.0.0", "docs.zip", first.Bytes()); code != http.StatusOK {
		t.Fatalf("first upload: %d %s", code, body)
	}

	second := createTestZip(t, map[string]string{"index.html": "second"})
	code, body := uploadArchive(t, app, token, "proj", "v1.0.0", "docs.zip", second.Bytes())
	if code != http.StatusConflict {
		t.Fatalf("re-upload of immutable version = %d %s, want 409", code, body)
	}
	if !strings.Contains(body, "immutable") {
		t.Errorf("error does not say why: %s", body)
	}
	if _, doc := fetchDoc(t, app, "/project/proj/v1.0.0/index.html"); !strings.HasPrefix(doc, "first") {
		t.Errorf("immutable version was changed: %q", doc)
	}

	// A tag outside the pattern can still be re-uploaded.
	for _, content := range []string{"one", "two"} {
		zip := createTestZip(t, map[string]string{"index.html": content})
		if code, body := uploadArchive(t, app, token, "proj", "main", "docs.zip", zip.Bytes()); code != http.StatusOK {
			t.Fatalf("upload of main (%s): %d %s", content, code, body)
		}
	}
}

// The instance default applies to projects without their own pattern, and a
// project pattern replaces it.
func TestImmutablePatternFallsBackToConfig(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	app.handler.config.Projects.ImmutablePattern = `^release-`
	project := seedProject(t, app, "proj", "Project", true)

	if immutable, err := app.handler.isImmutable(project, "release-1"); err != nil || !immutable {
		t.Errorf("instance default not applied: %v %v", immutable, err)
	}
	setImmutablePattern(t, app, project, `^v`)
	if immutable, _ := app.handler.isImmutable(project, "release-1"); immutable {
		t.Error("project pattern should replace the instance default")
	}
	if immutable, _ := app.handler.isImmutable(project, "v2"); !immutable {
		t.Error("project pattern not applied")
	}
}

// A pattern that does not compile refuses the re-upload instead of letting
// it through.
func TestBrokenImmutablePatternRefusesReupload(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "proj", "Project", true)
	token := seedUploadToken(t, app, project)
	zip := createTestZip(t, map[string]string{"index.html": "docs"})
	if code, body := uploadArchive(t, app, token, "proj", "v1", "docs.zip", zip.Bytes()); code != http.StatusOK {
		t.Fatalf("first upload: %d %s", code, body)
	}

	setImmutablePattern(t, app, project, `(`)
	if code, _ := uploadArchive(t, app, token, "proj", "v1", "docs.zip", zip.Bytes()); code == http.StatusOK {
		t.Error("re-upload went through with a broken immutable pattern")
	}
}

// The admin form saves the pattern and rejects one that does not compile.
func TestAdminFormSetsImmutablePattern(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	seedProject(t, app, "proj", "Project", true)
	cookies := loginUser(t, app, "admin", "admin123")

	post := func(pattern string) int {
		form := url.Values{"slug": {"proj"}, "name": {"Project"}, "visibility": {"public"}, "version_immutable_pattern": {pattern}}
		return adminPost(t, app, cookies, "/admin/projects/proj/edit", form).StatusCode
	}

	if code := post(`(`); code != http.StatusBadRequest {
		t.Errorf("invalid pattern = %d, want 400", code)
	}
	if code := post(`^v\d+$`); code != http.StatusSeeOther {
		t.Fatalf("valid pattern = %d, want 303", code)
	}
	p, err := app.handler.projects.GetBySlug(context.Background(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	if p.VersionImmutablePattern == nil || *p.VersionImmutablePattern != `^v\d+$` {
		t.Errorf("pattern not saved: %v", p.VersionImmutablePattern)
	}
	if body := pageAsAdmin(t, app, "/admin/projects/proj/edit"); !strings.Contains(body, `value="^v\d&#43;$"`) && !strings.Contains(body, `value="^v\d+$"`) {
		t.Error("edit form does not show the saved pattern")
	}
}
