package handler

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/qwc/asiakirjat/internal/database"
)

// A token's scopes say what it may do, as opposed to where: the project_id
// says where. Four things are worth separating: reading what is there
// (#156), pushing documentation, bringing new projects into existence, and
// administering the instance through the management API (#198).
const (
	scopeRead   = "read"
	scopeUpload = "upload"
	scopeCreate = "create"
	scopeManage = "manage"
)

// scopesFromForm reads the scope checkboxes of a token form. A token that may
// do nothing is a token nobody would issue, so at least one is required.
//
// allowCreate is false for project-scoped tokens: they cannot create projects
// whatever the form says, so the row states that rather than implying
// otherwise. allowManage is true only for a global token of a robot that is an
// instance administrator; asking for manage anywhere else is refused out loud
// rather than dropped, since a token that silently lacks it would only fail
// later, in someone's terraform plan.
func scopesFromForm(r *http.Request, allowCreate, allowManage bool) (string, string) {
	var scopes []string
	if checked(r.FormValue("scope_read")) {
		scopes = append(scopes, scopeRead)
	}
	if checked(r.FormValue("scope_upload")) {
		scopes = append(scopes, scopeUpload)
	}
	if allowCreate && checked(r.FormValue("may_create")) {
		scopes = append(scopes, scopeCreate)
	}
	if checked(r.FormValue("scope_manage")) {
		if !allowManage {
			return "", "Only a token for the whole instance, issued to a robot that is an instance administrator, may manage."
		}
		scopes = append(scopes, scopeManage)
	}
	if len(scopes) == 0 {
		return "", "A token needs at least one scope: read, upload, create or manage."
	}
	return strings.Join(scopes, ","), ""
}

func checked(v string) bool {
	return v != "" && v != "0" && v != "false"
}

// tokenScopeList is a token's scopes for display.
func tokenScopeList(token *database.APIToken) []string {
	var out []string
	for _, s := range []string{scopeRead, scopeUpload, scopeCreate, scopeManage} {
		if tokenAllows(token, s) {
			out = append(out, s)
		}
	}
	return out
}

// tokenAllows reports whether a token carries one scope. Existing tokens are
// backfilled with what they could already do before this was read at all —
// see MigrateTokenScopes — so enforcement can be literal.
func tokenAllows(token *database.APIToken, scope string) bool {
	if token == nil {
		return false
	}
	for _, s := range strings.Split(token.Scopes, ",") {
		if strings.TrimSpace(s) == scope {
			return true
		}
	}
	return false
}

// expiryFromForm turns a number of days into an expiry instant. Empty means
// no expiry, which is what every token issued before this field had.
func expiryFromForm(days string) (*time.Time, string) {
	days = strings.TrimSpace(days)
	if days == "" {
		return nil, ""
	}
	n, err := strconv.Atoi(days)
	if err != nil || n <= 0 {
		return nil, "An expiry is a number of days, or blank for none."
	}
	if n > 3650 {
		return nil, "Ten years is not an expiry."
	}
	at := time.Now().AddDate(0, 0, n)
	return &at, ""
}
