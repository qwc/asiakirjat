package handler

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func postLogin(t *testing.T, app *testApp, next string) *http.Response {
	t.Helper()
	form := url.Values{"username": {"admin"}, "password": {"admin123"}}
	if next != "" {
		form.Set("next", next)
	}
	resp, err := noRedirectClient().PostForm(app.server.URL+"/login", form)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// Issue #170: following a direct link to a private project's docs asks for a
// login, and logging in must land on that link, not the front page.
func TestLoginReturnsToTheLinkThatAskedForIt(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "secret", "Secret", false)
	seedVersionWithIndex(t, app, project, "v1.0.0", "SECRET")

	resp, err := noRedirectClient().Get(app.server.URL + "/project/secret/latest/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loginURL := resp.Header.Get("Location")

	page, err := http.Get(app.server.URL + loginURL)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if !strings.Contains(string(body), `name="next" value="/project/secret/latest/"`) {
		t.Fatalf("login form does not carry the requested page (login URL %q)", loginURL)
	}

	resp = postLogin(t, app, "/project/secret/latest/")
	if got := resp.Header.Get("Location"); got != "/project/secret/latest/" {
		t.Errorf("after login, redirected to %q; want the link that asked for the login", got)
	}
}

// next comes from the query string: anything that would leave the site goes
// to the front page instead.
func TestLoginRefusesToReturnOffSite(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)

	for _, next := range []string{
		"//evil.example/",
		"https://evil.example/",
		`/\evil.example/`,
		"evil.example",
		"javascript:alert(1)",
		"/ok\r\nSet-Cookie: x=y",
	} {
		resp := postLogin(t, app, next)
		if got := resp.Header.Get("Location"); got != "/" {
			t.Errorf("next=%q redirected to %q, want /", next, got)
		}
	}

	resp := postLogin(t, app, "")
	if got := resp.Header.Get("Location"); got != "/" {
		t.Errorf("no next redirected to %q, want /", got)
	}
}

// Behind a base path, only paths under it are this site's.
func TestReturnPathStaysUnderBasePath(t *testing.T) {
	app := setupTestApp(t)
	app.handler.config.Server.BasePath = "/docs"

	cases := map[string]string{
		"/docs/project/a/": "/docs/project/a/",
		"/docs":            "/docs",
		"/docs?x=1":        "/docs?x=1",
		"/docsevil/":       "/docs/",
		"/project/a/":      "/docs/",
		"//evil.example/":  "/docs/",
		"/docs/../../etc":  "/docs/../../etc",
	}
	for next, want := range cases {
		if got := app.handler.returnPath(next); got != want {
			t.Errorf("returnPath(%q) = %q, want %q", next, got, want)
		}
	}
}

// Someone already logged in who follows a login link is sent on to its
// target.
func TestLoginPageWhenLoggedInGoesToNext(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")

	req, _ := http.NewRequest("GET", app.server.URL+"/login?next=%2Fproject%2Fa%2F", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirectClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := resp.Header.Get("Location"); got != "/project/a/" {
		t.Errorf("redirected to %q, want /project/a/", got)
	}
}

// The SSO button passes the target on, so an OAuth login returns there too.
func TestLoginPageSSOLinkCarriesNext(t *testing.T) {
	app := setupTestApp(t)
	app.handler.config.Auth.OAuth2.Enabled = true

	resp, err := http.Get(app.server.URL + "/login?next=%2Fproject%2Fa%2F")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(strings.ToLower(string(body)), `href="/auth/oauth2?next=%2fproject%2fa%2f"`) {
		t.Errorf("SSO link does not carry next")
	}
}
