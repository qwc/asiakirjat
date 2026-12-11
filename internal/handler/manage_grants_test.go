package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

func decodeManageGrant(t *testing.T, body string) manageGrant {
	t.Helper()
	var g manageGrant
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	return g
}

// manageGrantFixture creates a group and two projects to grant on.
func manageGrantFixture(t *testing.T, app *testApp, token string) (group manageGroup, p1, p2 manageProject) {
	t.Helper()
	code, body := manageDo(t, app, "POST", "/api/manage/groups", token, `{"name":"Readers"}`)
	if code != http.StatusCreated {
		t.Fatalf("create group: %d %s", code, body)
	}
	group = decodeManageGroup(t, body)
	for i, slug := range []string{"handbook", "runbook"} {
		code, body = manageDo(t, app, "POST", "/api/manage/projects", token, fmt.Sprintf(`{"slug":%q}`, slug))
		if code != http.StatusCreated {
			t.Fatalf("create project: %d %s", code, body)
		}
		if i == 0 {
			p1 = decodeManageProject(t, body)
		} else {
			p2 = decodeManageProject(t, body)
		}
	}
	return group, p1, p2
}

func TestManageGrantLifecycle(t *testing.T) {
	app := setupTestApp(t)
	token := manageToken(t, app, "admin", nil, "manage")
	group, p1, p2 := manageGrantFixture(t, app, token)
	hash := "x"
	if err := app.handler.users.Create(t.Context(), &database.User{
		Username: "dana", Email: "dana@example.com", Password: &hash, AuthSource: "builtin", Role: "viewer",
	}); err != nil {
		t.Fatal(err)
	}

	code, body := manageDo(t, app, "POST", "/api/manage/grants", token,
		fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"viewer"}`, group.ID, p1.ID))
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	g := decodeManageGrant(t, body)
	if g.GroupID == nil || *g.GroupID != group.ID || g.ProjectID == nil || g.Role != "viewer" || g.Source != database.GrantSourceAPI {
		t.Fatalf("create returned %+v", g)
	}
	path := fmt.Sprintf("/api/manage/grants/%d", g.ID)

	if code, _ = manageDo(t, app, "POST", "/api/manage/grants", token,
		fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"editor"}`, group.ID, p1.ID)); code != http.StatusConflict {
		t.Errorf("duplicate create: got %d, want 409", code)
	}

	code, body = manageDo(t, app, "POST", "/api/manage/grants", token, fmt.Sprintf(`{"user":"dana","project_id":%d,"role":"admin"}`, p2.ID))
	if code != http.StatusCreated || !strings.Contains(body, `"user":"dana"`) {
		t.Fatalf("user grant: %d %s", code, body)
	}

	code, body = manageDo(t, app, "GET", fmt.Sprintf("/api/manage/grants?project_id=%d", p1.ID), token, "")
	if code != http.StatusOK || !strings.Contains(body, fmt.Sprintf(`"id":%d`, g.ID)) || strings.Contains(body, "dana") {
		t.Errorf("lookup by project: %d %s", code, body)
	}
	if code, body = manageDo(t, app, "GET", "/api/manage/grants?user=dana", token, ""); code != http.StatusOK ||
		strings.Contains(body, fmt.Sprintf(`"id":%d,`, g.ID)) || !strings.Contains(body, "dana") {
		t.Errorf("lookup by user: %d %s", code, body)
	}

	for name, req := range map[string]string{
		"unknown field":   fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"viewer","source":"x"}`, group.ID, p1.ID),
		"two subjects":    fmt.Sprintf(`{"group_id":%d,"user":"dana","project_id":%d,"role":"viewer"}`, group.ID, p1.ID),
		"no scope":        fmt.Sprintf(`{"group_id":%d,"role":"viewer"}`, group.ID),
		"bad role":        fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"owner"}`, group.ID, p1.ID),
		"unknown group":   fmt.Sprintf(`{"group_id":424242,"project_id":%d,"role":"viewer"}`, p1.ID),
		"unknown user":    fmt.Sprintf(`{"user":"nobody","project_id":%d,"role":"viewer"}`, p1.ID),
		"unknown project": fmt.Sprintf(`{"group_id":%d,"project_id":424242,"role":"viewer"}`, group.ID),
		"moved scope":     fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"viewer"}`, group.ID, p2.ID),
	} {
		if code, body = manageDo(t, app, "PUT", path, token, req); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400: %s", name, code, body)
		}
	}

	code, body = manageDo(t, app, "PUT", path, token, fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"editor"}`, group.ID, p1.ID))
	if code != http.StatusOK || decodeManageGrant(t, body).Role != "editor" {
		t.Fatalf("change role: %d %s", code, body)
	}

	if code, _ = manageDo(t, app, "DELETE", path, token, ""); code != http.StatusNoContent {
		t.Fatalf("delete: got %d", code)
	}
	if code, _ = manageDo(t, app, "GET", path, token, ""); code != http.StatusNotFound {
		t.Errorf("deleted grant: got %d, want 404", code)
	}
}

// As with group members, the API owns only its own grants: a UI grant on the
// same edge is adopted, a config.yaml one is never touched.
func TestManageGrantOwnership(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")
	group, p1, p2 := manageGrantFixture(t, app, token)

	manual := &database.AccessGrant{GroupID: &group.ID, ProjectID: &p1.ID, Role: database.GrantRoleViewer, Source: database.GrantSourceManual}
	config := &database.AccessGrant{GroupID: &group.ID, ProjectID: &p2.ID, Role: database.GrantRoleViewer, Source: database.GrantSourceConfig}
	for _, g := range []*database.AccessGrant{manual, config} {
		if err := app.handler.accessGrants.Grant(ctx, g); err != nil {
			t.Fatal(err)
		}
	}

	code, body := manageDo(t, app, "POST", "/api/manage/grants", token,
		fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"editor"}`, group.ID, p1.ID))
	if code != http.StatusCreated {
		t.Fatalf("adopting a UI grant: %d %s", code, body)
	}
	if g := decodeManageGrant(t, body); g.ID != manual.ID || g.Source != database.GrantSourceAPI || g.Role != "editor" {
		t.Errorf("adopted grant = %+v, want id %d as api editor", g, manual.ID)
	}

	if code, _ = manageDo(t, app, "POST", "/api/manage/grants", token,
		fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"admin"}`, group.ID, p2.ID)); code != http.StatusConflict {
		t.Errorf("declaring a config grant: got %d, want 409", code)
	}
	configPath := fmt.Sprintf("/api/manage/grants/%d", config.ID)
	if code, _ = manageDo(t, app, "PUT", configPath, token,
		fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"admin"}`, group.ID, p2.ID)); code != http.StatusConflict {
		t.Errorf("replacing a config grant: got %d, want 409", code)
	}
	if code, _ = manageDo(t, app, "DELETE", configPath, token, ""); code != http.StatusConflict {
		t.Errorf("deleting a config grant: got %d, want 409", code)
	}
	if g, err := app.handler.accessGrants.GetByID(ctx, config.ID); err != nil || g.Role != database.GrantRoleViewer || g.Source != database.GrantSourceConfig {
		t.Errorf("config grant after refused requests = %+v, %v", g, err)
	}

	if code, _ = manageDo(t, app, "DELETE", fmt.Sprintf("/api/manage/grants/%d/managed", manual.ID), token, ""); code != http.StatusNoContent {
		t.Fatalf("release: got %d", code)
	}
	if g, _ := app.handler.accessGrants.GetByID(ctx, manual.ID); g.Source != database.GrantSourceManual || g.Role != "editor" {
		t.Errorf("released grant = %+v, want a manual editor grant", g)
	}
}
