package handler

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

// Issue #160: an organization carries retention defaults for its projects.
// A project's own setting wins, then the org's, then the config's.

func seedOrgWithRetention(t *testing.T, app *testApp, slug string, days *int, pattern *string) *database.Org {
	t.Helper()
	ctx := context.Background()
	org := &database.Org{Slug: slug, Name: slug}
	if err := app.handler.orgs.Create(ctx, org); err != nil {
		t.Fatal(err)
	}
	org.RetentionDays, org.VersionKeepPattern = days, pattern
	if err := app.handler.orgs.Update(ctx, org); err != nil {
		t.Fatal(err)
	}
	return org
}

func TestOrgRetentionDefaultsApplyToItsProjects(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	app.handler.config.Retention.NonSemverDays = 0 // the instance keeps everything

	days, pattern := 30, `^v\d+\.\d+\.\d+$`
	org := seedOrgWithRetention(t, app, "team", &days, &pattern)
	project := seedProjectInOrg(t, app, "inherits", "Inherits", org.ID)

	seedAgedVersion(t, app, project, "v1.0.0", 400)     // kept by the org's pattern
	seedAgedVersion(t, app, project, "v1.1.0-rc1", 400) // not kept, past the org's 30 days
	seedAgedVersion(t, app, project, "feature-x", 1)    // not kept, but young

	app.handler.enforceRetentionPolicy(ctx, project)

	got := remainingTags(t, app, project.ID)
	sort.Strings(got)
	if strings.Join(got, ",") != "feature-x,v1.0.0" {
		t.Errorf("expected the org's 30 days and pattern to expire v1.1.0-rc1 only, got %v", got)
	}
}

func TestProjectRetentionWinsOverItsOrg(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	app.handler.config.Retention.NonSemverDays = 7
	app.handler.config.Retention.KeepPattern = `^release-`

	days, pattern := 30, `^v\d+$`
	org := seedOrgWithRetention(t, app, "team", &days, &pattern)
	project := seedProjectInOrg(t, app, "own", "Own", org.ID)

	if got := app.handler.effectiveRetentionDays(ctx, project); got != 30 {
		t.Errorf("inheriting: expected the org's 30 days, got %d", got)
	}
	if got, source := app.handler.effectiveKeepPattern(ctx, project); got != `^v\d+$` || source != "org" {
		t.Errorf("inheriting: expected the org's pattern, got %q from %s", got, source)
	}

	unlimited, own := 0, `^stable$`
	project.RetentionDays, project.VersionKeepPattern = &unlimited, &own
	if got := app.handler.effectiveRetentionDays(ctx, project); got != 0 {
		t.Errorf("project override: expected 0 (unlimited), got %d", got)
	}
	if got, source := app.handler.effectiveKeepPattern(ctx, project); got != own || source != "project" {
		t.Errorf("project override: expected the project's pattern, got %q from %s", got, source)
	}

	// An org without defaults passes the instance's on.
	bare := seedOrgWithRetention(t, app, "bare", nil, nil)
	other := seedProjectInOrg(t, app, "other", "Other", bare.ID)
	if got := app.handler.effectiveRetentionDays(ctx, other); got != 7 {
		t.Errorf("org without defaults: expected the config's 7 days, got %d", got)
	}
	if got, source := app.handler.effectiveKeepPattern(ctx, other); got != `^release-` || source != "config" {
		t.Errorf("org without defaults: expected the config's pattern, got %q from %s", got, source)
	}
}

func TestAdminSetsOrgRetentionDefaults(t *testing.T) {
	app := setupTestApp(t)
	ctx := context.Background()
	seedAdmin(t, app)
	cookies := loginUser(t, app, "admin", "admin123")
	org := seedOrgWithRetention(t, app, "team", nil, nil)
	seedProjectInOrg(t, app, "member", "Member", org.ID)
	edit := "/admin/orgs/" + strconv.FormatInt(org.ID, 10) + "/edit"

	resp := adminPost(t, app, cookies, edit, url.Values{
		"name": {"team"}, "retention_days": {"14"}, "version_keep_pattern": {`^v\d+`},
	})
	resp.Body.Close()
	got, _ := app.handler.orgs.GetByID(ctx, org.ID)
	if got.RetentionDays == nil || *got.RetentionDays != 14 || got.VersionKeepPattern == nil || *got.VersionKeepPattern != `^v\d+` {
		t.Fatalf("expected 14 days and ^v\\d+ to be saved, got %+v", got)
	}

	get := func(path string) string {
		req, _ := http.NewRequest("GET", app.server.URL+path, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		page, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer page.Body.Close()
		body, _ := io.ReadAll(page.Body)
		return string(body)
	}

	// The org's form shows what was saved, not a pointer. html/template
	// writes + in an attribute as &#43;.
	orgs := get("/admin/orgs")
	if !strings.Contains(orgs, `value="14"`) || !strings.Contains(orgs, `value="^v\d&#43;"`) {
		t.Error("expected the organization form to show the saved defaults")
	}

	// The project edit page says what an empty field inherits, and from whom.
	if !strings.Contains(get("/admin/projects/member/edit"), "Organization default: 14 days") {
		t.Error("expected the project edit page to name the organization's 14 days as the default")
	}

	// A broken pattern is refused, and the saved one stays.
	resp = adminPost(t, app, cookies, edit, url.Values{"name": {"team"}, "version_keep_pattern": {`^v(`}})
	resp.Body.Close()
	got, _ = app.handler.orgs.GetByID(ctx, org.ID)
	if got.VersionKeepPattern == nil || *got.VersionKeepPattern != `^v\d+` {
		t.Errorf("expected an invalid pattern to leave the saved one alone, got %v", got.VersionKeepPattern)
	}

	// Empty fields go back to inheriting.
	resp = adminPost(t, app, cookies, edit, url.Values{"name": {"team"}})
	resp.Body.Close()
	got, _ = app.handler.orgs.GetByID(ctx, org.ID)
	if got.RetentionDays != nil || got.VersionKeepPattern != nil {
		t.Errorf("expected empty fields to clear the defaults, got %+v", got)
	}
}
