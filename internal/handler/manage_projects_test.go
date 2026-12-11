package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

func decodeManageProject(t *testing.T, body string) manageProject {
	t.Helper()
	var p manageProject
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	return p
}

// A project's life through the management API: create in an org, read,
// rename, replace, and the delete guard that keeps a configuration change
// from taking documentation with it.
func TestManageProjectLifecycle(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")

	code, body := manageDo(t, app, "POST", "/api/manage/orgs", token, `{"name":"Platform","slug":"platform"}`)
	if code != http.StatusCreated {
		t.Fatalf("create org: %d %s", code, body)
	}
	org := decodeManageOrg(t, body)

	code, body = manageDo(t, app, "POST", "/api/manage/projects", token, fmt.Sprintf(
		`{"slug":"handbook","name":"Handbook","org_id":%d,"exposure":"authenticated","retention_days":14,
		  "version_keep_pattern":"^v\\d+","version_immutable_pattern":"^v\\d+\\.\\d+\\.\\d+$","managed_by":"terraform"}`, org.ID))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	p := decodeManageProject(t, body)
	if p.Slug != "handbook" || p.OrgID != org.ID || p.Exposure != database.ExposureAuthenticated ||
		p.RetentionDays == nil || *p.RetentionDays != 14 || p.VersionKeepPattern == nil ||
		p.VersionImmutablePattern == nil || p.ManagedBy == nil || *p.ManagedBy != "terraform" {
		t.Fatalf("create returned %+v", p)
	}
	path := fmt.Sprintf("/api/manage/projects/%d", p.ID)

	// The tool that created it is not its owner: access is declared as
	// grants of its own, and an implicit one would show up as drift.
	if grants, _ := app.handler.accessGrants.ListByProject(ctx, p.ID); len(grants) != 0 {
		t.Errorf("expected no grants on a project created through the API, got %+v", grants)
	}
	if _, err := os.Stat(app.handler.storage.ProjectPath("handbook")); err != nil {
		t.Errorf("project directory was not created: %v", err)
	}

	if code, body = manageDo(t, app, "GET", "/api/manage/projects?slug=handbook", token, ""); code != http.StatusOK ||
		!strings.Contains(body, fmt.Sprintf(`"id":%d`, p.ID)) {
		t.Errorf("lookup by slug: %d %s", code, body)
	}
	if code, _ = manageDo(t, app, "POST", "/api/manage/projects", token, `{"slug":"handbook"}`); code != http.StatusConflict {
		t.Errorf("duplicate create: got %d, want 409", code)
	}

	for name, req := range map[string]string{
		"unknown field":  `{"slug":"x","visibility":"public"}`,
		"bad slug":       `{"slug":"Not A Slug"}`,
		"no slug":        `{"name":"x"}`,
		"bad exposure":   `{"slug":"x","exposure":"everyone"}`,
		"unknown org":    `{"slug":"x","org_id":424242}`,
		"bad keep":       `{"slug":"x","version_keep_pattern":"("}`,
		"negative days":  `{"slug":"x","retention_days":-3}`,
		"bad managed_by": `{"slug":"x","managed_by":"Terraform!"}`,
	} {
		if code, body = manageDo(t, app, "PUT", path, token, req); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400: %s", name, code, body)
		}
	}

	// A version on disk, so the rename has something to move and the delete
	// something to protect.
	if err := app.handler.storage.EnsureProjectDir("handbook"); err != nil {
		t.Fatal(err)
	}
	if err := app.handler.versions.Create(ctx, &database.Version{ProjectID: p.ID, Tag: "v1.0.0",
		StoragePath: app.handler.storage.ProjectPath("handbook") + "/v1.0.0", ContentType: "archive"}); err != nil {
		t.Fatal(err)
	}

	// PUT renames and replaces: the org and patterns left out fall back.
	if code, body = manageDo(t, app, "PUT", path, token, `{"slug":"manual","name":"Manual","managed_by":"terraform"}`); code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, body)
	}
	got := decodeManageProject(t, body)
	def, _ := app.handler.orgs.GetBySlug(ctx, database.DefaultOrgSlug)
	if got.Slug != "manual" || got.OrgID != def.ID || got.Exposure != database.ExposureGranted ||
		got.RetentionDays != nil || got.VersionKeepPattern != nil || got.VersionImmutablePattern != nil || got.VersionCount != 1 {
		t.Errorf("replace returned %+v", got)
	}
	if _, err := os.Stat(app.handler.storage.ProjectPath("manual")); err != nil {
		t.Errorf("rename did not move the directory: %v", err)
	}

	seedProject(t, app, "taken", "Taken", false)
	if code, _ = manageDo(t, app, "PUT", path, token, `{"slug":"taken"}`); code != http.StatusConflict {
		t.Errorf("rename onto a taken slug: got %d, want 409", code)
	}

	// Removing it from the configuration does not take its documentation
	// along unless the caller says so.
	if code, body = manageDo(t, app, "DELETE", path, token, ""); code != http.StatusConflict || !strings.Contains(body, "force=true") {
		t.Errorf("delete with versions: got %d %s, want 409 naming force", code, body)
	}
	if _, err := app.handler.projects.GetByID(ctx, p.ID); err != nil {
		t.Fatalf("the refused delete removed the project: %v", err)
	}

	if code, _ = manageDo(t, app, "DELETE", path+"/managed", token, ""); code != http.StatusNoContent {
		t.Errorf("release: got %d", code)
	}
	if stored, _ := app.handler.projects.GetByID(ctx, p.ID); stored.ManagedBy != nil || stored.Slug != "manual" {
		t.Errorf("after release: %+v", stored)
	}

	if code, _ = manageDo(t, app, "DELETE", path+"?force=true", token, ""); code != http.StatusNoContent {
		t.Errorf("forced delete: got %d", code)
	}
	if code, _ = manageDo(t, app, "GET", path, token, ""); code != http.StatusNotFound {
		t.Errorf("get after delete: got %d, want 404", code)
	}
	if _, err := os.Stat(app.handler.storage.ProjectPath("manual")); !os.IsNotExist(err) {
		t.Errorf("forced delete left the directory behind: %v", err)
	}
}

// An empty project needs no force: there is nothing to lose.
func TestManageDeleteEmptyProject(t *testing.T) {
	app := setupTestApp(t)
	token := manageToken(t, app, "admin", nil, "manage")
	p := seedProject(t, app, "empty", "Empty", false)
	if code, body := manageDo(t, app, "DELETE", fmt.Sprintf("/api/manage/projects/%d", p.ID), token, ""); code != http.StatusNoContent {
		t.Errorf("delete: got %d %s", code, body)
	}
}
