package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
)

// Issue #156: the read API took session cookies only, so a token holder got
// the signed-out view. A token with the read scope now reads what its robot is
// granted, narrowed to its project when it has one.

type readFixture struct {
	app                *testApp
	robot              *database.User
	alpha, beta, gamma *database.Project
}

// Three private projects; the robot is granted viewer on alpha and beta, not
// on gamma.
func newReadFixture(t *testing.T) *readFixture {
	t.Helper()
	app := setupTestApp(t)
	ctx := context.Background()
	f := &readFixture{app: app}
	f.alpha = seedProject(t, app, "alpha", "Alpha", false)
	f.beta = seedProject(t, app, "beta", "Beta", false)
	f.gamma = seedProject(t, app, "gamma", "Gamma", false)
	f.robot = &database.User{Username: "dash-bot", AuthSource: "robot", Role: "viewer", IsRobot: true}
	if err := app.handler.users.Create(ctx, f.robot); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*database.Project{f.alpha, f.beta} {
		if err := app.handler.accessGrants.Grant(ctx, &database.AccessGrant{
			UserID: &f.robot.ID, ProjectID: &p.ID, Role: database.GrantRoleViewer, Source: database.GrantSourceManual,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *readFixture) token(t *testing.T, project *database.Project, scopes string) string {
	t.Helper()
	raw, _ := auth.GenerateToken(32)
	tok := &database.APIToken{UserID: f.robot.ID, TokenHash: auth.HashToken(raw), Name: "t", Scopes: scopes}
	if project != nil {
		tok.ProjectID = &project.ID
	}
	if err := f.app.handler.tokens.Create(context.Background(), tok); err != nil {
		t.Fatal(err)
	}
	return raw
}

func bearerGet(t *testing.T, app *testApp, path, raw string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", app.server.URL+path, nil)
	if raw != "" {
		req.Header.Set("Authorization", "Bearer "+raw)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func projectSlugs(t *testing.T, body string) []string {
	t.Helper()
	var list []struct{ Slug string }
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	var out []string
	for _, p := range list {
		out = append(out, p.Slug)
	}
	return out
}

func TestReadTokenListsWhatItsRobotIsGranted(t *testing.T) {
	f := newReadFixture(t)

	status, body := bearerGet(t, f.app, "/api/projects", f.token(t, nil, "read"))
	if status != http.StatusOK {
		t.Fatalf("global read token: got %d: %s", status, body)
	}
	if got := strings.Join(projectSlugs(t, body), ","); got != "alpha,beta" {
		t.Errorf("global read token: expected alpha,beta, got %q", got)
	}

	status, body = bearerGet(t, f.app, "/api/projects", f.token(t, f.alpha, "read"))
	if status != http.StatusOK {
		t.Fatalf("scoped read token: got %d: %s", status, body)
	}
	if got := strings.Join(projectSlugs(t, body), ","); got != "alpha" {
		t.Errorf("token scoped to alpha: expected alpha only, got %q", got)
	}
}

func TestReadTokenVersionsStayInsideItsScope(t *testing.T) {
	f := newReadFixture(t)
	scoped := f.token(t, f.alpha, "read")

	if status, body := bearerGet(t, f.app, "/api/project/alpha/versions", scoped); status != http.StatusOK {
		t.Errorf("own project: expected 200, got %d: %s", status, body)
	}
	// Granted to the robot, but outside the token's project.
	if status, _ := bearerGet(t, f.app, "/api/project/beta/versions", scoped); status != http.StatusNotFound {
		t.Errorf("other project: expected 404, got %d", status)
	}
	// Not granted at all.
	global := f.token(t, nil, "read")
	if status, _ := bearerGet(t, f.app, "/api/project/gamma/versions", global); status != http.StatusNotFound {
		t.Errorf("ungranted project: expected 404, got %d", status)
	}
}

func TestReadAPITokenFailuresAreLoud(t *testing.T) {
	f := newReadFixture(t)

	if status, body := bearerGet(t, f.app, "/api/projects", f.token(t, nil, "upload")); status != http.StatusForbidden {
		t.Errorf("token without read: expected 403, got %d: %s", status, body)
	}
	if status, _ := bearerGet(t, f.app, "/api/projects", "not-a-token"); status != http.StatusUnauthorized {
		t.Errorf("unknown token: expected 401, got %d", status)
	}
	// Anonymous reads are unchanged: an empty list, not an error.
	status, body := bearerGet(t, f.app, "/api/projects", "")
	if status != http.StatusOK || len(projectSlugs(t, body)) != 0 {
		t.Errorf("anonymous: expected 200 and no private projects, got %d: %s", status, body)
	}
}

// Until read-only tokens existed every token could upload, so upload never
// looked at the scope. Now it must.
func TestReadOnlyTokenCannotUpload(t *testing.T) {
	f := newReadFixture(t)
	if err := f.app.handler.accessGrants.Grant(context.Background(), &database.AccessGrant{
		UserID: &f.robot.ID, ProjectID: &f.gamma.ID, Role: database.GrantRoleEditor, Source: database.GrantSourceManual,
	}); err != nil {
		t.Fatal(err)
	}

	resp := apiUpload(t, f.app, "/api/project/gamma/upload", f.token(t, f.gamma, "read"), "", "v1.0.0")
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("read-only token: expected 403 on upload, got %d", resp.StatusCode)
	}

	resp = apiUpload(t, f.app, "/api/project/gamma/upload", f.token(t, f.gamma, "read,upload"), "", "v1.0.0")
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("read,upload token: expected 200 on upload, got %d", resp.StatusCode)
	}
}

func TestReadTokenSearchesItsProjectOnly(t *testing.T) {
	f := newReadFixture(t)
	ctx := context.Background()
	for _, p := range []*database.Project{f.alpha, f.beta} {
		f.app.handler.storage.EnsureVersionDir(p.Slug, "v1.0.0")
		path := f.app.handler.storage.VersionPath(p.Slug, "v1.0.0")
		os.WriteFile(filepath.Join(path, "index.html"),
			[]byte("<html><head><title>Guide</title></head><body><p>installation steps</p></body></html>"), 0644)
		v := &database.Version{ProjectID: p.ID, Tag: "v1.0.0", StoragePath: path}
		if err := f.app.handler.versions.Create(ctx, v); err != nil {
			t.Fatal(err)
		}
		if err := f.app.handler.searchIndex.IndexVersion(p.ID, v.ID, p.Slug, p.Name, "v1.0.0", path); err != nil {
			t.Fatal(err)
		}
	}

	resultSlugs := func(body string) string {
		var res struct {
			Results []struct {
				ProjectSlug string `json:"project_slug"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil {
			t.Fatalf("decoding %q: %v", body, err)
		}
		seen := map[string]bool{}
		var out []string
		for _, r := range res.Results {
			if !seen[r.ProjectSlug] {
				seen[r.ProjectSlug] = true
				out = append(out, r.ProjectSlug)
			}
		}
		return strings.Join(out, ",")
	}

	global := f.token(t, nil, "read")
	_, body := bearerGet(t, f.app, "/api/search?q=installation", global)
	if got := resultSlugs(body); !strings.Contains(got, "alpha") || !strings.Contains(got, "beta") {
		t.Errorf("global read token: expected hits in alpha and beta, got %q", got)
	}

	scoped := f.token(t, f.alpha, "read")
	_, body = bearerGet(t, f.app, "/api/search?q=installation", scoped)
	if got := resultSlugs(body); got != "alpha" {
		t.Errorf("token scoped to alpha: expected alpha only, got %q", got)
	}
	_, body = bearerGet(t, f.app, "/api/search?q=installation&project=beta", scoped)
	if got := resultSlugs(body); got != "" {
		t.Errorf("token scoped to alpha asking for beta: expected nothing, got %q", got)
	}
}

func TestProjectTokenFormSetsScopes(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	project := seedProject(t, app, "docs", "Docs", false)

	resp := adminPost(t, app, cookies, "/project/docs/tokens", url.Values{"name": {"dashboard"}, "scope_read": {"1"}})
	resp.Body.Close()
	resp = adminPost(t, app, cookies, "/project/docs/tokens", url.Values{"name": {"nothing"}})
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "at least one scope") {
		t.Error("expected a token without scopes to be refused with a message")
	}

	tokens, err := app.handler.tokens.ListByProject(ctx, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || tokens[0].Scopes != "read" {
		t.Fatalf("expected one read-only token, got %+v", tokens)
	}
}
