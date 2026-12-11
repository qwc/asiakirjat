package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func decodeManageOrg(t *testing.T, body string) manageOrg {
	t.Helper()
	var o manageOrg
	if err := json.Unmarshal([]byte(body), &o); err != nil {
		t.Fatalf("decoding %q: %v", body, err)
	}
	return o
}

// An organization's whole life through the management API, as a Terraform
// resource would drive it: create, read, replace, hand back, delete.
func TestManageOrgLifecycle(t *testing.T) {
	app := setupTestApp(t)
	token := manageToken(t, app, "admin", nil, "manage")

	code, body := manageDo(t, app, "POST", "/api/manage/orgs", token,
		`{"name":"Platform Team","retention_days":30,"version_keep_pattern":"^v\\d+","managed_by":"terraform"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	created := decodeManageOrg(t, body)
	if created.Slug != "platform-team" || created.RetentionDays == nil || *created.RetentionDays != 30 ||
		created.VersionKeepPattern == nil || created.ManagedBy == nil || *created.ManagedBy != "terraform" {
		t.Fatalf("create returned %+v", created)
	}
	path := fmt.Sprintf("/api/manage/orgs/%d", created.ID)

	// What was stored is what reads back.
	if code, body = manageDo(t, app, "GET", path, token, ""); code != http.StatusOK {
		t.Fatalf("get: %d %s", code, body)
	}
	if got := decodeManageOrg(t, body); got.ID != created.ID || got.RetentionDays == nil || *got.RetentionDays != 30 ||
		got.ManagedBy == nil || *got.ManagedBy != "terraform" {
		t.Errorf("get returned %+v, want %+v", got, created)
	}

	// The slug is found by lookup, which is how an import resolves it.
	if code, body = manageDo(t, app, "GET", "/api/manage/orgs?slug=platform-team", token, ""); code != http.StatusOK ||
		!strings.Contains(body, fmt.Sprintf(`"id":%d`, created.ID)) || strings.Contains(body, `"slug":"default"`) {
		t.Errorf("lookup by slug: %d %s", code, body)
	}

	// A second create of the same slug points at import rather than
	// overwriting what is there.
	if code, _ = manageDo(t, app, "POST", "/api/manage/orgs", token, `{"name":"Platform Team"}`); code != http.StatusConflict {
		t.Errorf("duplicate create: got %d, want 409", code)
	}

	// PUT replaces: fields left out are cleared, not kept.
	if code, body = manageDo(t, app, "PUT", path, token, `{"name":"Platform","managed_by":"terraform"}`); code != http.StatusOK {
		t.Fatalf("replace: %d %s", code, body)
	}
	org, _ := app.handler.orgs.GetByID(t.Context(), created.ID)
	if org.Name != "Platform" || org.RetentionDays != nil || org.VersionKeepPattern != nil {
		t.Errorf("replace did not clear omitted fields: %+v", org)
	}

	for name, req := range map[string]string{
		"unknown field":      `{"name":"x","retention":5}`,
		"slug change":        `{"name":"x","slug":"other"}`,
		"negative retention": `{"name":"x","retention_days":-1}`,
		"bad pattern":        `{"name":"x","version_keep_pattern":"("}`,
		"bad managed_by":     `{"name":"x","managed_by":"Terraform Cloud"}`,
		"no name":            `{"name":" "}`,
	} {
		if code, body = manageDo(t, app, "PUT", path, token, req); code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400: %s", name, code, body)
		}
	}

	// An org holding a project is not deleted out from under it.
	p := seedProject(t, app, "inside", "Inside", false)
	p.OrgID = &created.ID
	if err := app.handler.projects.Update(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if code, _ = manageDo(t, app, "DELETE", path, token, ""); code != http.StatusConflict {
		t.Errorf("delete with a project inside: got %d, want 409", code)
	}
	if err := app.handler.projects.Delete(t.Context(), p.ID); err != nil {
		t.Fatal(err)
	}

	// Handing it back clears the flag and nothing else.
	if code, _ = manageDo(t, app, "DELETE", path+"/managed", token, ""); code != http.StatusNoContent {
		t.Errorf("release: got %d", code)
	}
	if org, _ = app.handler.orgs.GetByID(t.Context(), created.ID); org.ManagedBy != nil || org.Name != "Platform" {
		t.Errorf("after release: %+v", org)
	}

	if code, _ = manageDo(t, app, "DELETE", path, token, ""); code != http.StatusNoContent {
		t.Errorf("delete: got %d", code)
	}
	if code, _ = manageDo(t, app, "GET", path, token, ""); code != http.StatusNotFound {
		t.Errorf("get after delete: got %d, want 404", code)
	}
}

// Without managed_by the object is still marked: everything the API writes is
// shown as managed outside the UI.
func TestManageOrgDefaultsManagedBy(t *testing.T) {
	app := setupTestApp(t)
	token := manageToken(t, app, "admin", nil, "manage")
	code, body := manageDo(t, app, "POST", "/api/manage/orgs", token, `{"name":"Ops","slug":"ops"}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	if o := decodeManageOrg(t, body); o.ManagedBy == nil || *o.ManagedBy != "api" {
		t.Errorf("managed_by = %v, want api", o.ManagedBy)
	}
	def, err := app.handler.orgs.GetBySlug(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := app.handler.orgs.CountProjects(t.Context(), def.ID); n != 0 {
		t.Fatalf("expected the default org to be empty here, it holds %d", n)
	}
	if code, _ := manageDo(t, app, "DELETE", fmt.Sprintf("/api/manage/orgs/%d", def.ID), token, ""); code != http.StatusConflict {
		t.Errorf("deleting the default org: got %d, want 409", code)
	}
}
