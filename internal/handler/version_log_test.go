package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

func logActions(t *testing.T, app *testApp, projectID int64) map[string]database.UploadLog {
	t.Helper()
	logs, err := app.handler.uploadLogs.ListByProject(context.Background(), projectID)
	if err != nil {
		t.Fatal(err)
	}
	byTag := map[string]database.UploadLog{}
	for _, l := range logs {
		if l.Action != database.UploadLogActionUpload {
			byTag[l.VersionTag] = l
		}
	}
	return byTag
}

// Issue #178: deleting a version by hand shows up in the log, with who did it.
func TestDeletedVersionIsLogged(t *testing.T) {
	app := setupTestApp(t)
	admin := seedAdmin(t, app)
	project := seedProject(t, app, "docs", "Documentation", true)
	seedAgedVersion(t, app, project, "old", 1)
	cookies := loginUser(t, app, "admin", "admin123")

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest("POST", app.server.URL+"/project/docs/version/old/delete", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	req.Header.Set("X-CSRF-Token", csrfTokenFor(t, app, cookies))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("delete = %d", resp.StatusCode)
	}

	entry, ok := logActions(t, app, project.ID)["old"]
	if !ok {
		t.Fatal("deletion not in the log")
	}
	if entry.Action != database.UploadLogActionDelete {
		t.Errorf("action = %q, want delete", entry.Action)
	}
	if entry.UploadedBy == nil || *entry.UploadedBy != admin.ID {
		t.Errorf("deletion not attributed to the admin: %v", entry.UploadedBy)
	}

	body := pageAsAdmin(t, app, "/project/docs")
	if !strings.Contains(body, "Version Log") || !strings.Contains(body, ">Deleted<") {
		t.Error("project page does not show the deletion in the version log")
	}
}

// Retention removals are logged too, attributed to retention rather than to
// a "(deleted user)".
func TestExpiredVersionIsLogged(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	ctx := context.Background()
	project := seedProject(t, app, "docs", "Documentation", true)
	days := 30
	project.RetentionDays = &days
	if err := app.handler.projects.Update(ctx, project); err != nil {
		t.Fatal(err)
	}
	seedAgedVersion(t, app, project, "stale", 400)
	seedAgedVersion(t, app, project, "fresh", 1)

	app.handler.enforceRetentionPolicy(ctx, project)

	logged := logActions(t, app, project.ID)
	if len(logged) != 1 || logged["stale"].Action != database.UploadLogActionExpire {
		t.Fatalf("want one expire entry for stale, got %+v", logged)
	}
	if logged["stale"].UploadedBy != nil {
		t.Error("an expiry should not be attributed to a user")
	}

	body := pageAsAdmin(t, app, "/project/docs")
	if !strings.Contains(body, ">Expired<") || !strings.Contains(body, "(retention)") {
		t.Error("project page does not show the expiry as done by retention")
	}
	if strings.Contains(body, "(deleted user)") {
		t.Error("expiry shown as done by a deleted user")
	}
}
