package handler

import (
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
