package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/docs"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/validation"
)

func (h *Handler) handleAPIProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	query := r.URL.Query().Get("q")

	var projects []database.Project
	var err error

	if query != "" {
		projects, err = h.projects.Search(ctx, query)
	} else {
		projects, err = h.projects.List(ctx)
	}

	if err != nil {
		h.jsonError(w, "Failed to list projects", http.StatusInternalServerError)
		return
	}

	// Filter based on access. A project-scoped token sees its project only.
	scope := tokenProjectScope(ctx)
	var filtered []database.Project
	for _, p := range projects {
		if scope != nil && p.ID != *scope {
			continue
		}
		if h.canViewProject(ctx, user, &p) {
			filtered = append(filtered, p)
		}
	}

	type projectJSON struct {
		Slug        string `json:"slug"`
		Name        string `json:"name"`
		Description string `json:"description"`
		// Exposure is the current field; visibility is still accepted from
		// callers that predate it and is translated.
		Exposure   string `json:"exposure"`
		Visibility string `json:"visibility"`
	}

	result := make([]projectJSON, 0, len(filtered))
	for _, p := range filtered {
		result = append(result, projectJSON{
			Slug:        p.Slug,
			Name:        p.Name,
			Description: p.Description,
			Exposure:    p.Exposure,
			Visibility:  p.Visibility,
		})
	}

	h.jsonResponse(w, result)
}

func (h *Handler) handleAPIVersions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		h.jsonError(w, "Project not found", http.StatusNotFound)
		return
	}

	// Hide project existence from callers who can't view it, and from a
	// token scoped to another project.
	if scope := tokenProjectScope(ctx); scope != nil && *scope != project.ID {
		h.jsonError(w, "Project not found", http.StatusNotFound)
		return
	}
	if !h.canViewProject(ctx, user, project) {
		h.jsonError(w, "Project not found", http.StatusNotFound)
		return
	}

	versions, err := h.versions.ListByProject(ctx, project.ID)
	if err != nil {
		h.jsonError(w, "Failed to list versions", http.StatusInternalServerError)
		return
	}

	// Sort versions by semver (descending)
	tags := make([]string, len(versions))
	versionMap := make(map[string]database.Version)
	for i, v := range versions {
		tags[i] = v.Tag
		versionMap[v.Tag] = v
	}
	docs.SortVersionTags(tags)

	type versionJSON struct {
		Tag         string `json:"tag"`
		ContentType string `json:"content_type"`
		CreatedAt   string `json:"created_at"`
	}

	result := make([]versionJSON, 0, len(tags))
	for _, tag := range tags {
		v := versionMap[tag]
		result = append(result, versionJSON{
			Tag:         v.Tag,
			ContentType: v.ContentType,
			CreatedAt:   v.CreatedAt.Format("2006-01-02T15:04:05Z"),
		})
	}

	h.jsonResponse(w, result)
}

func (h *Handler) handleAPIUpload(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	h.handleAPIUploadWithSlug(w, r, slug)
}

func (h *Handler) handleAPIUploadGeneral(w http.ResponseWriter, r *http.Request) {
	// Parse form first to get the project slug
	// The project is in the form, so it is not known until the form is read.
	if derr := h.parseUploadForm(w, r, ""); derr != nil {
		h.jsonError(w, derr.message, derr.status)
		return
	}

	slug := r.FormValue("project")
	if slug == "" {
		h.jsonError(w, "Project slug is required", http.StatusBadRequest)
		return
	}

	h.handleAPIUploadWithSlug(w, r, slug)
}

func (h *Handler) handleAPIUploadWithSlug(w http.ResponseWriter, r *http.Request, slug string) {
	ctx := r.Context()

	project, err := h.projects.GetBySlug(ctx, slug)
	var user *database.User
	if err != nil {
		// Project doesn't exist — try auto-create path
		if h.config.Projects.AutoCreate && validation.IsValidSlug(slug) {
			// There is no project to scope to yet, so the token's own scope is
			// the whole check (#155). Auto-create is project creation wearing
			// an upload's clothes: a token scoped to project A must not be
			// able to bring project B into existence, exactly as POST
			// /api/projects refuses it.
			var token *database.APIToken
			user, token = h.tokenAuth.AuthenticateRequestWithToken(r)
			if user == nil {
				h.jsonError(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			if token.ProjectID != nil {
				h.jsonError(w, "Forbidden: project-scoped tokens cannot create projects; use a global token", http.StatusForbidden)
				return
			}
			if !tokenAllows(token, scopeCreate) {
				h.jsonError(w, "Forbidden: this token may not create projects", http.StatusForbidden)
				return
			}
			if !tokenAllows(token, scopeUpload) {
				h.jsonError(w, "Forbidden: this token may not upload", http.StatusForbidden)
				return
			}
			orgID, orgErr := h.autoCreateOrg(ctx, user)
			switch {
			case errors.Is(orgErr, errNoCreateRights):
				h.jsonError(w, "Forbidden: no rights to create projects", http.StatusForbidden)
				return
			case errors.Is(orgErr, errAmbiguousCreateOrg):
				h.jsonError(w, "Ambiguous: you may create projects in several organizations; create it explicitly with POST /api/projects", http.StatusConflict)
				return
			}
			project, err = h.autoCreateProject(ctx, slug, user, orgID)
			if err != nil {
				h.logger.ErrorContext(ctx, "auto-creating project", "error", err)
				h.jsonError(w, "Failed to create project", http.StatusInternalServerError)
				return
			}
		} else {
			h.jsonError(w, "Project not found", http.StatusNotFound)
			return
		}
	} else {
		// Project exists — use project-scoped auth
		var token *database.APIToken
		user, token = h.tokenAuth.AuthenticateRequestWithToken(r)
		if user == nil || (token.ProjectID != nil && *token.ProjectID != project.ID) {
			h.jsonError(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		// Every token could upload until read-only ones existed (#156); now
		// the scope is what says so.
		if !tokenAllows(token, scopeUpload) {
			h.jsonError(w, "Forbidden: this token may not upload", http.StatusForbidden)
			return
		}
	}

	if !h.canUpload(ctx, user, project) {
		h.jsonError(w, "Forbidden", http.StatusForbidden)
		return
	}

	// Parse form if not already parsed (for path-based endpoint)
	if r.MultipartForm == nil {
		if derr := h.parseUploadForm(w, r, slug); derr != nil {
			h.jsonError(w, derr.message, derr.status)
			return
		}
	}

	versionTag := r.FormValue("version")
	if versionTag == "" {
		h.jsonError(w, "Version tag is required", http.StatusBadRequest)
		return
	}
	if !validation.IsValidVersionTag(versionTag) {
		h.jsonError(w, "Invalid version tag: must be 1-64 chars, starting with a letter or digit, then letters/digits/dots/underscores/hyphens only", http.StatusBadRequest)
		return
	}

	latest, ok := parseLatestOption(r.FormValue("latest"))
	if !ok {
		h.jsonError(w, "Invalid latest: use true (until a higher version is uploaded) or permanent", http.StatusBadRequest)
		return
	}

	file, header, err := r.FormFile("archive")
	if err != nil {
		h.jsonError(w, "File is required", http.StatusBadRequest)
		return
	}
	defer file.Close()

	isPDF := strings.HasSuffix(strings.ToLower(header.Filename), ".pdf")

	if derr := h.deployVersion(ctx, deployRequest{
		project:    project,
		user:       user,
		versionTag: versionTag,
		filename:   header.Filename,
		size:       header.Size,
		file:       file,
		isPDF:      isPDF,
		latest:     latest,
	}); derr != nil {
		h.jsonUserError(w, r, derr.status, derr.message, derr.err, "project", slug, "version", versionTag)
		return
	}

	resp := map[string]string{
		"status":  "ok",
		"version": versionTag,
		"project": slug,
	}
	if latest != "" {
		resp["latest"] = latest
	}
	h.jsonResponse(w, resp)
}

func (h *Handler) handleAPICreateProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	user, token := h.tokenAuth.AuthenticateRequestWithToken(r)
	if user == nil {
		h.jsonError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	if user.Role != "admin" && user.Role != "editor" {
		h.jsonError(w, "Forbidden: admin or editor role required", http.StatusForbidden)
		return
	}

	// Project creation operates above a single project, so project-scoped
	// tokens are not permitted here — an editor token scoped to project A
	// must not be able to spawn project B. Use a global (unscoped) token.
	if token.ProjectID != nil {
		h.jsonError(w, "Forbidden: project-scoped tokens cannot create projects; use a global token", http.StatusForbidden)
		return
	}
	if !tokenAllows(token, scopeCreate) {
		h.jsonError(w, "Forbidden: this token may not create projects", http.StatusForbidden)
		return
	}

	var req struct {
		Slug        string `json:"slug"`
		Name        string `json:"name"`
		Description string `json:"description"`
		// Exposure is the current field; visibility is still accepted from
		// callers that predate it and is translated.
		Exposure   string `json:"exposure"`
		Visibility string `json:"visibility"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.jsonError(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	project, err := h.projectService.Create(ctx, projects.CreateOptions{
		Slug:        req.Slug,
		Name:        req.Name,
		Description: req.Description,
		Exposure:    req.Exposure,
		Visibility:  req.Visibility,
		Creator:     user,
	})
	switch {
	case errors.Is(err, projects.ErrInvalidSlug):
		h.jsonError(w, "Invalid slug: must be 1-128 lowercase alphanumeric characters with hyphens", http.StatusBadRequest)
		return
	case errors.Is(err, projects.ErrInvalidVisibility):
		h.jsonError(w, "Invalid exposure: must be public, authenticated or granted", http.StatusBadRequest)
		return
	case errors.Is(err, projects.ErrPublicRequiresAdmin):
		h.jsonError(w, "Forbidden: only admins can create public projects", http.StatusForbidden)
		return
	case errors.Is(err, projects.ErrSlugConflict):
		h.jsonError(w, "Project with this slug already exists", http.StatusConflict)
		return
	case err != nil:
		h.logger.ErrorContext(ctx, "creating project via API", "error", err)
		h.jsonError(w, "Failed to create project", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]any{
		"slug":        project.Slug,
		"name":        project.Name,
		"description": project.Description,
		// visibility is kept in the response for callers that read it; exposure
		// is what the server actually decides with.
		"visibility": project.Visibility,
		"exposure":   project.Exposure,
	})
}

func (h *Handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	h.jsonResponse(w, map[string]string{"status": "ok"})
}

func (h *Handler) jsonResponse(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (h *Handler) jsonError(w http.ResponseWriter, message string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
