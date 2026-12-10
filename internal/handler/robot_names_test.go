package handler

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
)

// seedRobotWithToken creates a robot that holds a token on the project, the
// way the project tokens page sets up CI.
func seedRobotWithToken(t *testing.T, app *testApp, project *database.Project, name string) *database.User {
	t.Helper()
	ctx := context.Background()
	robot := &database.User{Username: name, AuthSource: "robot", Role: "editor", IsRobot: true}
	if err := app.handler.users.Create(ctx, robot); err != nil {
		t.Fatal(err)
	}
	raw, _ := auth.GenerateToken(32)
	if err := app.handler.tokens.Create(ctx, &database.APIToken{
		UserID: robot.ID, ProjectID: &project.ID, TokenHash: auth.HashToken(raw), Name: "ci", Scopes: "upload",
	}); err != nil {
		t.Fatal(err)
	}
	return robot
}

func pageAsAdmin(t *testing.T, app *testApp, path string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", app.server.URL+path, nil)
	for _, c := range loginUser(t, app, "admin", "admin123") {
		req.AddCookie(c)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", path, resp.StatusCode)
	}
	return string(body)
}

// Issue #177: an upload by a robot showed as "(deleted user)", because the
// name lookup listed people only.
func TestUploadLogNamesTheRobot(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "docs", "Documentation", true)
	robot := seedRobotWithToken(t, app, project, "docs-bot")

	if err := app.handler.uploadLogs.Create(context.Background(), &database.UploadLog{
		ProjectID: project.ID, VersionTag: "main", ContentType: "archive",
		UploadedBy: &robot.ID, Filename: "site.zip",
	}); err != nil {
		t.Fatal(err)
	}

	body := pageAsAdmin(t, app, "/project/docs")
	if strings.Contains(body, "(deleted user)") {
		t.Error("upload log calls the robot a deleted user")
	}
	if !strings.Contains(body, "docs-bot") {
		t.Error("upload log does not name the robot that uploaded")
	}
}

// The tokens page had the same blind spot: a robot's token showed no owner
// and was labelled a person's account, and existing robots were never
// offered as names to reuse.
func TestTokensPageNamesTheRobot(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	project := seedProject(t, app, "docs", "Documentation", true)
	seedRobotWithToken(t, app, project, "docs-bot")

	body := pageAsAdmin(t, app, "/project/docs/tokens")
	if strings.Contains(body, "a person&#39;s account") || strings.Contains(body, "a person's account") {
		t.Error("a robot's token is labelled as a person's account")
	}
	if !strings.Contains(body, `<option value="docs-bot">`) {
		t.Error("the existing robot is not offered for reuse")
	}
}
