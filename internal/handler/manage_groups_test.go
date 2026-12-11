package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

func decodeManageGroup(t *testing.T, body string) manageGroup {
	t.Helper()
	var g manageGroup
	if err := json.Unmarshal([]byte(body), &g); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	return g
}

func memberSources(t *testing.T, app *testApp, groupID int64) map[string]string {
	t.Helper()
	members, err := app.handler.accessGroups.ListMembers(t.Context(), groupID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, m := range members {
		out[m.SubjectIdentifier] = m.Source
	}
	return out
}

func TestManageGroupLifecycle(t *testing.T) {
	app := setupTestApp(t)
	token := manageToken(t, app, "admin", nil, "manage")

	code, body := manageDo(t, app, "POST", "/api/manage/groups", token,
		`{"name":"Writers","description":"docs team","managed_by":"terraform",
		  "members":[{"type":"user","identifier":"alice"},{"type":"ldap_group","identifier":"cn=writers,dc=example"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	g := decodeManageGroup(t, body)
	if g.Name != "Writers" || len(g.Members) != 2 || g.ManagedBy == nil || *g.ManagedBy != "terraform" {
		t.Fatalf("create returned %+v", g)
	}
	path := fmt.Sprintf("/api/manage/groups/%d", g.ID)

	if code, body = manageDo(t, app, "GET", "/api/manage/groups?name=Writers", token, ""); code != http.StatusOK ||
		!strings.Contains(body, fmt.Sprintf(`"id":%d`, g.ID)) {
		t.Errorf("lookup by name: %d %s", code, body)
	}
	if code, _ = manageDo(t, app, "POST", "/api/manage/groups", token, `{"name":"Writers"}`); code != http.StatusConflict {
		t.Errorf("duplicate create: got %d, want 409", code)
	}

	for name, req := range map[string]string{
		"unknown field":    `{"name":"x","role":"admin"}`,
		"no name":          `{"description":"x"}`,
		"bad member type":  `{"name":"x","members":[{"type":"team","identifier":"a"}]}`,
		"empty identifier": `{"name":"x","members":[{"type":"user","identifier":" "}]}`,
		"listed twice":     `{"name":"x","members":[{"type":"user","identifier":"a"},{"type":"user","identifier":"a"}]}`,
		"bad managed_by":   `{"name":"x","managed_by":"Terraform!"}`,
	} {
		if code, body = manageDo(t, app, "PUT", path, token, req); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400: %s", name, code, body)
		}
	}

	// A replace with no members clears the API's members.
	code, body = manageDo(t, app, "PUT", path, token, `{"name":"Authors"}`)
	if code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, body)
	}
	if g = decodeManageGroup(t, body); g.Name != "Authors" || len(g.Members) != 0 || g.Description != "" {
		t.Errorf("replace returned %+v", g)
	}
}

// The API owns only its own member rows. A member the UI added is adopted
// when declared, config.yaml's are never touched, and a request naming one
// of config's is refused whole.
func TestManageGroupMemberOwnership(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")

	code, body := manageDo(t, app, "POST", "/api/manage/groups", token, `{"name":"Writers"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	g := decodeManageGroup(t, body)
	path := fmt.Sprintf("/api/manage/groups/%d", g.ID)
	for who, source := range map[string]string{"alice": database.GrantSourceManual, "carol": database.GrantSourceConfig} {
		if err := app.handler.accessGroups.AddMember(ctx, &database.AccessGroupMember{
			GroupID: g.ID, SubjectType: database.SubjectTypeUser, SubjectIdentifier: who, Source: source,
		}); err != nil {
			t.Fatal(err)
		}
	}

	code, body = manageDo(t, app, "PUT", path, token,
		`{"name":"Writers","members":[{"type":"user","identifier":"alice"},{"type":"user","identifier":"bob"}]}`)
	if code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, body)
	}
	if g = decodeManageGroup(t, body); len(g.Members) != 2 || len(g.OtherMembers) != 1 || g.OtherMembers[0].Identifier != "carol" {
		t.Errorf("replace returned %+v", g)
	}
	got := memberSources(t, app, g.ID)
	if got["alice"] != database.GrantSourceAPI || got["bob"] != database.GrantSourceAPI || got["carol"] != database.GrantSourceConfig {
		t.Errorf("sources after adopting = %v", got)
	}

	code, body = manageDo(t, app, "PUT", path, token,
		`{"name":"Renamed","members":[{"type":"user","identifier":"carol"}]}`)
	if code != http.StatusConflict {
		t.Fatalf("declaring a config member: got %d, want 409: %s", code, body)
	}
	if after, _ := app.handler.accessGroups.GetByID(ctx, g.ID); after.Name != "Writers" {
		t.Errorf("a refused replace still renamed the group to %q", after.Name)
	}
	if got = memberSources(t, app, g.ID); len(got) != 3 {
		t.Errorf("a refused replace changed the members: %v", got)
	}

	// Dropping a member removes only the API's row; config's stays.
	if code, body = manageDo(t, app, "PUT", path, token, `{"name":"Writers","members":[{"type":"user","identifier":"bob"}]}`); code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, body)
	}
	if got = memberSources(t, app, g.ID); len(got) != 2 || got["bob"] == "" || got["carol"] != database.GrantSourceConfig {
		t.Errorf("members after dropping alice = %v", got)
	}

	// Released, the API's rows become the UI's.
	if code, _ = manageDo(t, app, "DELETE", path+"/managed", token, ""); code != http.StatusNoContent {
		t.Fatalf("release: got %d", code)
	}
	if got = memberSources(t, app, g.ID); got["bob"] != database.GrantSourceManual || got["carol"] != database.GrantSourceConfig {
		t.Errorf("members after release = %v", got)
	}
	if after, _ := app.handler.accessGroups.GetByID(ctx, g.ID); after.ManagedBy != nil {
		t.Errorf("managed_by after release = %q", *after.ManagedBy)
	}
}

func TestManageDeleteGroupWithGrants(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")

	code, body := manageDo(t, app, "POST", "/api/manage/groups", token, `{"name":"Readers"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	g := decodeManageGroup(t, body)
	code, body = manageDo(t, app, "POST", "/api/manage/projects", token, `{"slug":"handbook"}`)
	if code != http.StatusCreated {
		t.Fatalf("create project: %d %s", code, body)
	}
	p := decodeManageProject(t, body)
	if err := app.handler.accessGrants.Grant(ctx, &database.AccessGrant{
		GroupID: &g.ID, ProjectID: &p.ID, Role: database.GrantRoleViewer, Source: database.GrantSourceManual,
	}); err != nil {
		t.Fatal(err)
	}

	path := fmt.Sprintf("/api/manage/groups/%d", g.ID)
	if code, _ = manageDo(t, app, "DELETE", path, token, ""); code != http.StatusConflict {
		t.Fatalf("delete with grants: got %d, want 409", code)
	}
	if _, err := app.handler.accessGroups.GetByID(ctx, g.ID); err != nil {
		t.Fatalf("refused delete removed the group: %v", err)
	}
	if code, _ = manageDo(t, app, "DELETE", path+"?force=true", token, ""); code != http.StatusNoContent {
		t.Fatalf("forced delete: got %d", code)
	}
	if grants, _ := app.handler.accessGrants.ListByProject(ctx, p.ID); len(grants) != 0 {
		t.Errorf("grants survived the group: %+v", grants)
	}
}
