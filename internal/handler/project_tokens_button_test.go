package handler

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// The way to a project's tokens used to sit inside the collapsed "API Upload
// Example". Whoever may upload now sees it next to Upload Version; nobody
// else sees it at all.
func TestProjectPageShowsTokensButtonToUploaders(t *testing.T) {
	app := setupTestApp(t)
	seedAdmin(t, app)
	seedProject(t, app, "docs", "Docs", true)

	get := func(cookies []*http.Cookie) string {
		req, _ := http.NewRequest("GET", app.server.URL+"/project/docs", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	body := get(loginUser(t, app, "admin", "admin123"))
	button := strings.Index(body, `/project/docs/tokens" class="btn`)
	details := strings.Index(body, `<details class="upload-hint">`)
	if button < 0 {
		t.Fatal("expected an API Tokens button for someone who may upload")
	}
	if details >= 0 && button > details {
		t.Error("expected the tokens button in the header, not inside the collapsed upload example")
	}

	if strings.Contains(get(nil), "/project/docs/tokens") {
		t.Error("expected no tokens link for an anonymous visitor")
	}
}
