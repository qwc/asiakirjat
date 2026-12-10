package handler

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/validation"
)

const maxUploadSize = 100 << 20 // 100 MB

func (h *Handler) handleUploadForm(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}

	if !h.canUpload(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	h.render(w, r, "upload", map[string]any{
		"User":    user,
		"Project": project,
	})
}

func (h *Handler) handleUploadSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		orgID, orgErr := h.autoCreateOrg(ctx, user)
		if h.config.Projects.AutoCreate && orgErr == nil && validation.IsValidSlug(slug) {
			project, err = h.autoCreateProject(ctx, slug, user, orgID)
			if err != nil {
				h.logger.ErrorContext(ctx, "auto-creating project", "error", err)
				http.Error(w, "Failed to create project", http.StatusInternalServerError)
				return
			}
		} else {
			http.Error(w, "Project not found", http.StatusNotFound)
			return
		}
	}

	if !h.canUpload(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	if err := r.ParseMultipartForm(maxUploadSize); err != nil {
		h.render(w, r, "upload", map[string]any{
			"User":    user,
			"Project": project,
			"Error":   "File too large (max 100 MB)",
		})
		return
	}

	// CSRF check goes here, not before ParseMultipartForm — the middleware
	// path can't parse the body without imposing a 32 MB cap that would
	// break large uploads. r.PostForm is populated by ParseMultipartForm.
	if !h.verifyCSRF(r) {
		h.failCSRF(w)
		return
	}

	versionTag := r.FormValue("version")
	if versionTag == "" {
		h.render(w, r, "upload", map[string]any{
			"User":    user,
			"Project": project,
			"Error":   "Version tag is required",
		})
		return
	}
	if !validation.IsValidVersionTag(versionTag) {
		h.render(w, r, "upload", map[string]any{
			"User":    user,
			"Project": project,
			"Error":   "Invalid version tag: must be 1-64 chars, starting with a letter or digit, then letters/digits/dots/underscores/hyphens only",
		})
		return
	}

	file, header, err := r.FormFile("archive")
	if err != nil {
		h.render(w, r, "upload", map[string]any{
			"User":    user,
			"Project": project,
			"Error":   "File is required",
		})
		return
	}
	defer file.Close()

	isPDF := strings.HasSuffix(strings.ToLower(header.Filename), ".pdf")

	if derr := h.deployVersion(ctx, deployRequest{
		project:    project,
		user:       user,
		versionTag: versionTag,
		filename:   header.Filename,
		file:       file,
		isPDF:      isPDF,
	}); derr != nil {
		h.logStatusError(r.Context(), derr.status, derr.message, derr.err, "project", slug, "version", versionTag)
		h.render(w, r, "upload", map[string]any{
			"User":    user,
			"Project": project,
			"Error":   derr.message,
		})
		return
	}

	h.redirect(w, r, "/project/"+slug, http.StatusSeeOther)
}

// storePDF copies a PDF file into destDir as "document.pdf".
func storePDF(src io.Reader, destDir string) error {
	path := filepath.Join(destDir, "document.pdf")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, src)
	return err
}

// canUpload is a thin forwarder to access.Checker.CanUpload; the rule
// lives in internal/access.
func (h *Handler) canUpload(ctx context.Context, user *database.User, project *database.Project) bool {
	return h.resolver.CanUpload(ctx, user, project)
}
