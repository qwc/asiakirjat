package handler

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

// Objects the management API manages are read-only in the web UI, and so are
// its grants and members; what the UI adds alongside them stays editable.
func TestWebUIKeepsManagedObjectsReadOnly(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	seedViewer(t, app, "reader")
	robot := &database.User{Username: "ci-bot", AuthSource: "robot", Role: "viewer", IsRobot: true}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}

	create := func(path, body string) string {
		t.Helper()
		code, resp := manageDo(t, app, "POST", path, token, body)
		if code != http.StatusCreated {
			t.Fatalf("POST %s: %d %s", path, code, resp)
		}
		return resp
	}
	org := decodeManageOrg(t, create("/api/manage/orgs", `{"name":"Platform","slug":"platform","managed_by":"terraform"}`))
	project := decodeManageProject(t, create("/api/manage/projects", `{"slug":"handbook","managed_by":"terraform"}`))
	group := decodeManageGroup(t, create("/api/manage/groups", `{"name":"Writers","managed_by":"terraform","members":[{"type":"user","identifier":"alice"}]}`))
	projectGrant := decodeManageGrant(t, create("/api/manage/grants", fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"viewer"}`, group.ID, project.ID)))
	orgGrant := decodeManageGrant(t, create("/api/manage/grants", fmt.Sprintf(`{"group_id":%d,"org_id":%d,"role":"viewer"}`, group.ID, org.ID)))
	robotGrant := decodeManageGrant(t, create("/api/manage/grants", fmt.Sprintf(`{"user":"ci-bot","project_id":%d,"role":"editor"}`, project.ID)))
	members, _ := app.handler.accessGroups.ListMembers(ctx, group.ID)

	post := func(path string, fields ...string) string {
		t.Helper()
		form := url.Values{}
		for i := 0; i+1 < len(fields); i += 2 {
			form.Set(fields[i], fields[i+1])
		}
		return adminPost(t, app, cookies, path, form).Header.Get("Location")
	}
	refused := func(what, loc string) {
		t.Helper()
		if !strings.Contains(loc, "Contact+your+administrator") {
			t.Errorf("%s: expected a refusal naming the administrator, got %q", what, loc)
		}
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }

	refused("edit project", post("/admin/projects/handbook/edit", "slug", "renamed", "name", "Renamed", "exposure", "public"))
	refused("delete project", post("/admin/projects/handbook/delete"))
	if p, err := app.handler.projects.GetByID(ctx, project.ID); err != nil || p.Slug != "handbook" || p.Exposure != database.ExposureGranted {
		t.Errorf("managed project changed through the UI: %+v, %v", p, err)
	}

	refused("edit org", post("/admin/orgs/"+id(org.ID)+"/edit", "name", "Renamed"))
	refused("delete org", post("/admin/orgs/"+id(org.ID)+"/delete"))
	if o, err := app.handler.orgs.GetByID(ctx, org.ID); err != nil || o.Name != "Platform" {
		t.Errorf("managed org changed through the UI: %+v, %v", o, err)
	}

	refused("edit group", post("/admin/access-groups/"+id(group.ID)+"/edit", "name", "Renamed"))
	refused("delete group", post("/admin/access-groups/"+id(group.ID)+"/delete"))
	refused("remove API member", post("/admin/access-groups/members/"+id(members[0].ID)+"/delete"))
	if g, err := app.handler.accessGroups.GetByID(ctx, group.ID); err != nil || g.Name != "Writers" {
		t.Errorf("managed group changed through the UI: %+v, %v", g, err)
	}
	if m, _ := app.handler.accessGroups.ListMembers(ctx, group.ID); len(m) != 1 {
		t.Errorf("API member removed through the UI: %+v", m)
	}

	refused("revoke API project grant", post("/admin/projects/handbook/grants/revoke", "grant_id", id(projectGrant.ID)))
	refused("revoke API org grant", post("/admin/orgs/access/"+id(orgGrant.ID)+"/revoke"))
	refused("revoke API robot grant", post("/admin/robots/grants/"+id(robotGrant.ID)+"/revoke"))
	refused("overwrite API grant", post("/admin/projects/handbook/grants", "subject_kind", "group", "subject", "Writers", "role", "admin"))
	refused("overwrite API robot grant", post("/admin/robots/"+id(robot.ID)+"/grants", "scope", "project:"+id(project.ID), "role", "viewer"))
	for _, g := range []manageGrant{projectGrant, orgGrant, robotGrant} {
		if got, err := app.handler.accessGrants.GetByID(ctx, g.ID); err != nil || got.Role != g.Role || got.Source != database.GrantSourceAPI {
			t.Errorf("API grant %d changed through the UI: %+v, %v", g.ID, got, err)
		}
	}

	// Alongside, the UI works as before.
	if loc := post("/admin/projects/handbook/grants", "subject_kind", "user", "subject", "reader", "role", "viewer"); !strings.Contains(loc, "msg=granted") {
		t.Errorf("a manual grant on a managed project was refused: %q", loc)
	}
	if loc := post("/admin/access-groups/"+id(group.ID)+"/members", "subject_type", "user", "subject_identifier", "bob"); !strings.Contains(loc, "member_added") {
		t.Errorf("adding a member to a managed group was refused: %q", loc)
	}
	all, _ := app.handler.accessGroups.ListMembers(ctx, group.ID)
	for _, m := range all {
		if m.SubjectIdentifier == "bob" {
			if loc := post("/admin/access-groups/members/" + id(m.ID) + "/delete"); !strings.Contains(loc, "member_removed") {
				t.Errorf("removing a manual member of a managed group was refused: %q", loc)
			}
		}
	}
}

// The pages say what is managed and offer no control the server would refuse.
func TestWebUIShowsManagedObjects(t *testing.T) {
	app := setupTestApp(t)
	ctx := t.Context()
	token := manageToken(t, app, "admin", nil, "manage")
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	robot := &database.User{Username: "ci-bot", AuthSource: "robot", Role: "viewer", IsRobot: true}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}
	create := func(path, body string) string {
		t.Helper()
		code, resp := manageDo(t, app, "POST", path, token, body)
		if code != http.StatusCreated {
			t.Fatalf("POST %s: %d %s", path, code, resp)
		}
		return resp
	}
	org := decodeManageOrg(t, create("/api/manage/orgs", `{"name":"Platform","slug":"platform","managed_by":"terraform"}`))
	project := decodeManageProject(t, create("/api/manage/projects", `{"slug":"handbook","managed_by":"terraform"}`))
	group := decodeManageGroup(t, create("/api/manage/groups", `{"name":"Writers","managed_by":"terraform","members":[{"type":"user","identifier":"alice"}]}`))
	create("/api/manage/grants", fmt.Sprintf(`{"group_id":%d,"project_id":%d,"role":"viewer"}`, group.ID, project.ID))
	create("/api/manage/grants", fmt.Sprintf(`{"group_id":%d,"org_id":%d,"role":"viewer"}`, group.ID, org.ID))
	robotGrant := decodeManageGrant(t, create("/api/manage/grants", fmt.Sprintf(`{"user":"ci-bot","project_id":%d,"role":"editor"}`, project.ID)))
	members, _ := app.handler.accessGroups.ListMembers(ctx, group.ID)
	id := func(n int64) string { return strconv.FormatInt(n, 10) }

	for _, page := range []struct {
		path    string
		want    []string
		without []string
	}{
		{"/admin/projects", []string{"managed by terraform"}, []string{"/admin/projects/handbook/delete"}},
		{"/admin/projects/handbook/edit", []string{"Managed by <strong>terraform</strong>", "disabled"}, []string{"Save Changes", "/grants/revoke"}},
		{"/admin/orgs", []string{"managed by terraform"}, []string{"/admin/orgs/" + id(org.ID) + "/delete", "/admin/orgs/access/"}},
		{"/admin/access-groups", []string{"managed by terraform"}, []string{
			"/admin/access-groups/" + id(group.ID) + "/delete", "/admin/access-groups/members/" + id(members[0].ID) + "/delete"}},
		{"/admin/robots", []string{">managed<"}, []string{"/admin/robots/grants/" + id(robotGrant.ID) + "/revoke"}},
	} {
		status, body := adminGet(t, app, cookies, page.path)
		if status != http.StatusOK {
			t.Errorf("%s: status %d", page.path, status)
			continue
		}
		for _, s := range page.want {
			if !strings.Contains(body, s) {
				t.Errorf("%s: expected %q", page.path, s)
			}
		}
		for _, s := range page.without {
			if strings.Contains(body, s) {
				t.Errorf("%s: offers %q for a managed object", page.path, s)
			}
		}
	}
}
