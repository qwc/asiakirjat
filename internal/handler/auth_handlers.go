package handler

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/qwc/asiakirjat/internal/auth"
)

// redirectToLogin sends someone who must log in to the login page, naming
// the page they asked for so that logging in brings them back to it (#170).
// Only a GET or HEAD is worth returning to: a form post cannot be replayed.
func (h *Handler) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	target := "/login"
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		target += "?next=" + url.QueryEscape(r.URL.RequestURI())
	}
	h.redirect(w, r, target, http.StatusSeeOther)
}

// returnPath is where to send someone once they are logged in: next if it is
// a path on this site, under the base path, and otherwise the front page.
// next comes from the query string, so it is checked here, at the one place
// every login path goes through: anything that could leave the site
// ("//host", "https://host", "/\host") is an open redirect.
func (h *Handler) returnPath(next string) string {
	base := h.config.Server.BasePath
	home := base + "/"
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return home
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return home
	}
	if base != "" && u.Path != base && !strings.HasPrefix(u.Path, base+"/") {
		return home
	}
	return next
}

func (h *Handler) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	next := r.URL.Query().Get("next")
	user := auth.UserFromContext(r.Context())
	if user != nil {
		http.Redirect(w, r, h.returnPath(next), http.StatusSeeOther)
		return
	}

	h.render(w, r, "login", map[string]any{
		"User":          nil,
		"OAuth2Enabled": h.config.Auth.OAuth2.Enabled,
		"Next":          next,
	})
}

func (h *Handler) handleLoginSubmit(w http.ResponseWriter, r *http.Request) {
	username := r.FormValue("username")
	password := r.FormValue("password")
	next := r.FormValue("next")

	if username == "" || password == "" {
		h.render(w, r, "login", map[string]any{
			"Error":         "Username and password are required",
			"OAuth2Enabled": h.config.Auth.OAuth2.Enabled,
			"Next":          next,
		})
		return
	}

	for _, a := range h.authenticators {
		user, err := a.Authenticate(r.Context(), username, password)
		if err == nil && user != nil {
			if err := h.sessionMgr.CreateSession(r.Context(), w, user.ID); err != nil {
				h.logger.ErrorContext(r.Context(), "creating session", "error", err)
				http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				return
			}
			http.Redirect(w, r, h.returnPath(next), http.StatusSeeOther)
			return
		}
	}

	h.render(w, r, "login", map[string]any{
		"Error":         "Invalid username or password",
		"OAuth2Enabled": h.config.Auth.OAuth2.Enabled,
		"Next":          next,
	})
}

func (h *Handler) handleOAuth2Login(w http.ResponseWriter, r *http.Request) {
	if h.oauth2Auth == nil {
		http.Error(w, "OAuth2 not configured", http.StatusNotImplemented)
		return
	}

	authURL, err := h.oauth2Auth.GenerateAuthURL(h.returnPath(r.URL.Query().Get("next")))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "generating OAuth2 auth URL", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	h.sessionMgr.DestroySession(w, r)
	h.redirect(w, r, "/", http.StatusSeeOther)
}

func (h *Handler) handleOAuth2Callback(w http.ResponseWriter, r *http.Request) {
	if h.oauth2Auth == nil {
		http.Error(w, "OAuth2 not configured", http.StatusNotImplemented)
		return
	}

	// Validate CSRF state and pull the matching PKCE verifier.
	state := r.URL.Query().Get("state")
	codeVerifier, returnTo, ok := h.oauth2Auth.ConsumeState(state)
	if !ok {
		h.render(w, r, "login", map[string]any{
			"Error":         "Invalid or expired OAuth2 state (CSRF check failed)",
			"OAuth2Enabled": true,
		})
		return
	}

	// Exchange code for user
	code := r.URL.Query().Get("code")
	if code == "" {
		h.render(w, r, "login", map[string]any{
			"Error":         "Missing authorization code",
			"OAuth2Enabled": true,
		})
		return
	}

	user, err := h.oauth2Auth.HandleCallback(r.Context(), code, codeVerifier)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "OAuth2 callback failed", "error", err)
		h.render(w, r, "login", map[string]any{
			"Error":         "OAuth2 authentication failed",
			"OAuth2Enabled": true,
		})
		return
	}

	if err := h.sessionMgr.CreateSession(r.Context(), w, user.ID); err != nil {
		h.logger.ErrorContext(r.Context(), "creating session after OAuth2", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// returnTo was checked by returnPath when the login started.
	http.Redirect(w, r, returnTo, http.StatusSeeOther)
}
