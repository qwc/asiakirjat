package handler

import (
	"context"
	"net/http"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/logging"
)

type sessionContext struct {
	User  *database.User
	Flash *Flash
}

type Flash struct {
	Type    string // "error", "success", "warning"
	Message string
}

// withSession loads the user from the session cookie into the request context.
func (h *Handler) withSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := h.sessionMgr.GetUserFromRequest(r)
		if user != nil {
			r = r.WithContext(auth.ContextWithUser(r.Context(), user))
			logging.SetUser(r.Context(), user.Username)
		}
		next(w, r)
	}
}

type tokenCtxKey struct{}

// withReadAuth is withSession for the read API (#156): a session cookie
// first, a bearer token second. A token must carry the read scope, and a
// project-scoped one is kept in the context so the handlers can narrow what
// it sees to its project. A bearer credential that does not authenticate is
// a 401 rather than a silent fall back to the signed-out view: a script with
// an expired token should find out, not get an empty list.
func (h *Handler) withReadAuth(next http.HandlerFunc) http.HandlerFunc {
	return h.withSession(func(w http.ResponseWriter, r *http.Request) {
		if auth.UserFromContext(r.Context()) != nil || r.Header.Get("Authorization") == "" {
			next(w, r)
			return
		}
		user, token := h.tokenAuth.AuthenticateRequestWithToken(r)
		if user == nil {
			h.jsonError(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		if !tokenAllows(token, scopeRead) {
			h.jsonError(w, "Forbidden: this token may not read; issue one with the read scope", http.StatusForbidden)
			return
		}
		ctx := auth.ContextWithUser(r.Context(), user)
		ctx = context.WithValue(ctx, tokenCtxKey{}, token)
		next(w, r.WithContext(ctx))
	})
}

// withManageAuth guards the management API (#198), which tools such as
// Terraform use to administer orgs, projects and access. It takes a bearer
// token only: a browser session posting JSON here would need CSRF protection
// the web UI already provides through its own forms, and nothing in a browser
// needs this API.
//
// The token must carry the manage scope and must not be limited to one
// project, and its robot must be an instance administrator: the role
// authorizes, the scope narrows, as everywhere else (#155).
func (h *Handler) withManageAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, token := h.tokenAuth.AuthenticateRequestWithToken(r)
		if user == nil {
			h.jsonError(w, "Unauthorized: the management API takes a bearer token with the manage scope", http.StatusUnauthorized)
			return
		}
		if !tokenAllows(token, scopeManage) || token.ProjectID != nil {
			h.jsonError(w, "Forbidden: this token may not manage; issue one with the manage scope for the whole instance", http.StatusForbidden)
			return
		}
		if user.Role != "admin" {
			h.jsonError(w, "Forbidden: the management API needs an instance administrator", http.StatusForbidden)
			return
		}
		logging.SetUser(r.Context(), user.Username)
		ctx := auth.ContextWithUser(r.Context(), user)
		ctx = context.WithValue(ctx, tokenCtxKey{}, token)
		next(w, r.WithContext(ctx))
	}
}

// tokenProjectScope returns the project a request's token is limited to, or
// nil for a session, an anonymous caller or a global token.
func tokenProjectScope(ctx context.Context) *int64 {
	token, _ := ctx.Value(tokenCtxKey{}).(*database.APIToken)
	if token == nil {
		return nil
	}
	return token.ProjectID
}

// requireAuth redirects to login if the user is not authenticated.
func (h *Handler) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := auth.UserFromContext(r.Context())
		if user == nil {
			h.redirectToLogin(w, r)
			return
		}
		next(w, r)
	}
}

// requireEditorOrAdmin returns 403 if the user is not an editor or admin.
func (h *Handler) requireEditorOrAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := auth.UserFromContext(r.Context())
		if user == nil {
			h.redirectToLogin(w, r)
			return
		}
		if user.Role != "admin" && user.Role != "editor" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// requireAdmin returns 403 if the user is not an admin.
func (h *Handler) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := auth.UserFromContext(r.Context())
		if user == nil {
			h.redirectToLogin(w, r)
			return
		}
		if user.Role != "admin" {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
