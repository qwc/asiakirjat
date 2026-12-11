package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
)

// Issue #198: the management API authenticates a robot that is an instance
// administrator, through a token with the manage scope for the whole instance.

// manageToken issues a token directly, bypassing the form, so the middleware
// can be tested against combinations the form refuses to create.
func manageToken(t *testing.T, app *testApp, role string, project *database.Project, scopes string) string {
	t.Helper()
	ctx := context.Background()
	robot := &database.User{Username: fmt.Sprintf("tf-%s-%d", role, len(scopes)), AuthSource: "robot", Role: role, IsRobot: true}
	if project != nil {
		robot.Username += "-p"
	}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}
	raw, _ := auth.GenerateToken(32)
	tok := &database.APIToken{UserID: robot.ID, TokenHash: auth.HashToken(raw), Name: "tf", Scopes: scopes}
	if project != nil {
		tok.ProjectID = &project.ID
	}
	if err := app.handler.tokens.Create(ctx, tok); err != nil {
		t.Fatal(err)
	}
	return raw
}

// manageDo sends one management API request and returns status and body.
func manageDo(t *testing.T, app *testApp, method, path, token, body string) (int, string) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, app.server.URL+path, rdr)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(out)
}

func TestManageAPIAuthorization(t *testing.T) {
	app := setupTestApp(t)
	project := seedProject(t, app, "docs", "Docs", false)

	good := manageToken(t, app, "admin", nil, "manage")
	cases := []struct {
		name  string
		token string
		want  int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"unknown token", "not-a-token", http.StatusUnauthorized},
		{"admin robot without manage", manageToken(t, app, "admin", nil, "read,upload,create"), http.StatusForbidden},
		{"manage token of a non-admin robot", manageToken(t, app, "viewer", nil, "manage"), http.StatusForbidden},
		{"manage token limited to a project", manageToken(t, app, "admin", project, "manage"), http.StatusForbidden},
		{"admin robot with manage", good, http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, body := manageDo(t, app, "GET", "/api/manage/orgs", tc.token, ""); got != tc.want {
				t.Errorf("got %d, want %d: %s", got, tc.want, body)
			}
		})
	}

	// A signed-in admin's session is not a credential here.
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	req, _ := http.NewRequest("GET", app.server.URL+"/api/manage/orgs", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("session cookie: got %d, want 401", resp.StatusCode)
	}

	// manage is for the management API only: it does not stand in for read.
	if code, _ := bearerGet(t, app, "/api/projects", good); code != http.StatusForbidden {
		t.Errorf("manage-only token on the read API: got %d, want 403", code)
	}
}

// The robots page creates instance-administrator robots and offers manage to
// them alone, and only on tokens for the whole instance.
func TestRobotFormIssuesManageTokens(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	project := seedProject(t, app, "docs", "Docs", false)

	for _, name := range []string{"terraform", "ci"} {
		form := url.Values{"username": {name}}
		if name == "terraform" {
			form.Set("instance_admin", "1")
		}
		adminPost(t, app, cookies, "/admin/robots", form).Body.Close()
	}
	tf, err := app.handler.users.GetByUsername(ctx, "terraform")
	if err != nil || tf.Role != "admin" || !tf.IsRobot {
		t.Fatalf("expected an instance-administrator robot, got %+v (%v)", tf, err)
	}
	ci, err := app.handler.users.GetByUsername(ctx, "ci")
	if err != nil || ci.Role != "viewer" {
		t.Fatalf("expected an ordinary robot to stay a viewer, got %+v (%v)", ci, err)
	}

	issue := func(robot *database.User, form url.Values) []database.APIToken {
		t.Helper()
		adminPost(t, app, cookies, fmt.Sprintf("/admin/robots/%d/tokens", robot.ID), form).Body.Close()
		tokens, err := app.handler.tokens.ListByUser(ctx, robot.ID)
		if err != nil {
			t.Fatal(err)
		}
		return tokens
	}

	if got := issue(ci, url.Values{"name": {"sneaky"}, "scope_manage": {"1"}}); len(got) != 0 {
		t.Errorf("an ordinary robot got a manage token: %+v", got)
	}
	if got := issue(tf, url.Values{"name": {"narrow"}, "scope_manage": {"1"}, "project_id": {fmt.Sprint(project.ID)}}); len(got) != 0 {
		t.Errorf("a project-limited manage token was issued: %+v", got)
	}
	got := issue(tf, url.Values{"name": {"apply"}, "scope_manage": {"1"}})
	if len(got) != 1 || got[0].Scopes != "manage" {
		t.Fatalf("expected one manage token, got %+v", got)
	}

	_, page := adminGet(t, app, cookies, "/admin/robots")
	if !strings.Contains(page, `name="scope_manage"`) || !strings.Contains(page, "instance admin") {
		t.Error("the robots page does not offer manage for the instance-administrator robot")
	}
}
