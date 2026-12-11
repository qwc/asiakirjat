package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/validation"
)

// manageProject is a project as the management API reads and writes it.
// Versions, pins and uploads are left out on purpose: they change at runtime,
// through CI, and do not belong in a declarative tool's state. VersionCount is
// read-only, so a plan can show what a forced delete would take with it.
type manageProject struct {
	ID                      int64   `json:"id"`
	Slug                    string  `json:"slug"`
	Name                    string  `json:"name"`
	Description             string  `json:"description"`
	OrgID                   int64   `json:"org_id"`
	Exposure                string  `json:"exposure"`
	RetentionDays           *int    `json:"retention_days"`
	VersionKeepPattern      *string `json:"version_keep_pattern"`
	VersionImmutablePattern *string `json:"version_immutable_pattern"`
	ManagedBy               *string `json:"managed_by"`
	VersionCount            int     `json:"version_count"`
}

type manageProjectRequest struct {
	Slug                    string  `json:"slug"`
	Name                    string  `json:"name"`
	Description             string  `json:"description"`
	OrgID                   *int64  `json:"org_id"`
	Exposure                string  `json:"exposure"`
	RetentionDays           *int    `json:"retention_days"`
	VersionKeepPattern      *string `json:"version_keep_pattern"`
	VersionImmutablePattern *string `json:"version_immutable_pattern"`
	ManagedBy               *string `json:"managed_by"`
}

func (h *Handler) projectToManage(r *http.Request, p *database.Project) manageProject {
	out := manageProject{
		ID: p.ID, Slug: p.Slug, Name: p.Name, Description: p.Description,
		Exposure: p.Exposure, RetentionDays: p.RetentionDays,
		VersionKeepPattern: p.VersionKeepPattern, VersionImmutablePattern: p.VersionImmutablePattern,
		ManagedBy: p.ManagedBy,
	}
	if p.OrgID != nil {
		out.OrgID = *p.OrgID
	}
	if versions, err := h.versions.ListByProject(r.Context(), p.ID); err == nil {
		out.VersionCount = len(versions)
	}
	return out
}

// apply validates a request and copies it onto project. It returns the
// managed_by value to record, or a message for a 400.
func (h *Handler) applyManageProject(r *http.Request, req *manageProjectRequest, project *database.Project) (string, string) {
	slug := strings.TrimSpace(req.Slug)
	if !validation.IsValidSlug(slug) {
		return "", "slug is required: 1-128 lowercase letters, digits and single dashes"
	}
	exposure := req.Exposure
	if exposure == "" {
		exposure = database.ExposureGranted
	}
	if !database.ValidExposure(exposure) {
		return "", "exposure must be public, authenticated or granted"
	}
	if err := retentionDaysValue(req.RetentionDays); err != nil {
		return "", err.Error()
	}
	keep := optionalPattern(req.VersionKeepPattern)
	if keep != nil {
		if err := projects.ValidateVersionKeepPattern(*keep); err != nil {
			return "", "invalid version_keep_pattern: " + err.Error()
		}
	}
	immutable := optionalPattern(req.VersionImmutablePattern)
	if immutable != nil {
		if err := projects.ValidateImmutablePattern(*immutable); err != nil {
			return "", "invalid version_immutable_pattern: " + err.Error()
		}
	}
	// Null lands the project in the default org, as everywhere else. An org
	// that does not exist is refused here rather than by a foreign key, so the
	// message names the field.
	if req.OrgID != nil {
		if org, err := h.orgs.GetByID(r.Context(), *req.OrgID); err != nil || org == nil {
			return "", fmt.Sprintf("org_id %d: no such organization", *req.OrgID)
		}
	}
	managedBy, err := managedByValue(req.ManagedBy)
	if err != nil {
		return "", err.Error()
	}

	project.Slug = slug
	project.Name = strings.TrimSpace(req.Name)
	if project.Name == "" {
		project.Name = slug
	}
	project.Description = strings.TrimSpace(req.Description)
	project.OrgID = req.OrgID
	project.Exposure = exposure
	project.Visibility = visibilityForExposure(exposure, project.Visibility)
	project.RetentionDays = req.RetentionDays
	project.VersionKeepPattern = keep
	project.VersionImmutablePattern = immutable
	// Grants decide a project's audience; a list it still pointed at is inert.
	project.AccessListID = nil
	return managedBy, ""
}

func (h *Handler) handleManageListProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	all, err := h.projects.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing projects", "error", err)
		h.jsonError(w, "Failed to list projects", http.StatusInternalServerError)
		return
	}
	out := make([]manageProject, 0, len(all))
	for i := range all {
		if slug := r.URL.Query().Get("slug"); slug != "" && all[i].Slug != slug {
			continue
		}
		out = append(out, h.projectToManage(r, &all[i]))
	}
	writeManageJSON(w, http.StatusOK, out)
}

func (h *Handler) handleManageGetProject(w http.ResponseWriter, r *http.Request) {
	if project, ok := h.manageProjectFromPath(w, r); ok {
		writeManageJSON(w, http.StatusOK, h.projectToManage(r, project))
	}
}

func (h *Handler) handleManageCreateProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req manageProjectRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	draft := &database.Project{}
	managedBy, problem := h.applyManageProject(r, &req, draft)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}

	// Through the service, so the directory is created and a taken slug is
	// told apart from a failure, exactly as for the other two create paths.
	project, err := h.projectService.Create(ctx, projects.CreateOptions{
		Slug: draft.Slug, Name: draft.Name, Description: draft.Description,
		Exposure: draft.Exposure, OrgID: draft.OrgID, RetentionDays: draft.RetentionDays,
		Creator: auth.UserFromContext(ctx), NoOwnerGrant: true,
	})
	switch {
	case errors.Is(err, projects.ErrSlugConflict):
		h.jsonError(w, "a project with that slug already exists; import it instead", http.StatusConflict)
		return
	case err != nil:
		h.logger.ErrorContext(ctx, "creating project via management API", "project", draft.Slug, "error", err)
		h.jsonError(w, "Failed to create project", http.StatusInternalServerError)
		return
	}

	// The patterns are not create options; write them like a replace would.
	project.VersionKeepPattern = draft.VersionKeepPattern
	project.VersionImmutablePattern = draft.VersionImmutablePattern
	if err := h.projects.Update(ctx, project); err != nil {
		h.logger.ErrorContext(ctx, "setting project patterns via management API", "project", project.Slug, "error", err)
		h.jsonError(w, "Failed to create project", http.StatusInternalServerError)
		return
	}
	if !h.setProjectManagedBy(w, r, project, &managedBy) {
		return
	}
	writeManageJSON(w, http.StatusCreated, h.projectToManage(r, project))
}

// handleManageUpdateProject replaces a project's settings. A changed slug is a
// rename: the service moves the documentation on disk, under the same
// per-project lock the web UI and uploads take.
func (h *Handler) handleManageUpdateProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	project, ok := h.manageProjectFromPath(w, r)
	if !ok {
		return
	}
	var req manageProjectRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	oldSlug := project.Slug
	managedBy, problem := h.applyManageProject(r, &req, project)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}

	unlock := h.projectLocks.Lock(project.ID)
	err := h.projectService.Update(ctx, project, oldSlug)
	unlock()
	switch {
	case errors.Is(err, projects.ErrSlugConflict):
		h.jsonError(w, "a project with that slug already exists", http.StatusConflict)
		return
	case errors.Is(err, projects.ErrStorageMissing):
		h.jsonError(w, "cannot rename: the project's documentation directory is missing on disk; restart the server to run storage repair", http.StatusConflict)
		return
	case err != nil:
		h.logger.ErrorContext(ctx, "updating project via management API", "project", oldSlug, "error", err)
		h.jsonError(w, "Failed to update project", http.StatusInternalServerError)
		return
	}
	if project.Slug != oldSlug {
		h.reindexProjectAsync(project)
	}
	if !h.setProjectManagedBy(w, r, project, &managedBy) {
		return
	}
	writeManageJSON(w, http.StatusOK, h.projectToManage(r, project))
}

// handleManageDeleteProject deletes a project. One that still holds versions
// is refused unless the request says ?force=true: removing a resource from a
// configuration must not take its documentation with it by accident.
func (h *Handler) handleManageDeleteProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	project, ok := h.manageProjectFromPath(w, r)
	if !ok {
		return
	}
	versions, err := h.versions.ListByProject(ctx, project.ID)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing versions before delete", "project", project.Slug, "error", err)
		h.jsonError(w, "Failed to delete project", http.StatusInternalServerError)
		return
	}
	if len(versions) > 0 && r.URL.Query().Get("force") != "true" {
		h.jsonError(w, fmt.Sprintf("project %s still holds %d version(s); delete with ?force=true to remove them too",
			project.Slug, len(versions)), http.StatusConflict)
		return
	}
	if err := h.removeProject(ctx, project); err != nil {
		h.logger.ErrorContext(ctx, "deleting project via management API", "project", project.Slug, "error", err)
		h.jsonError(w, "Failed to delete project", http.StatusInternalServerError)
		return
	}
	h.logger.InfoContext(ctx, "project deleted via management API", "project", project.Slug, "versions", len(versions))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleManageReleaseProject(w http.ResponseWriter, r *http.Request) {
	project, ok := h.manageProjectFromPath(w, r)
	if ok && h.setProjectManagedBy(w, r, project, nil) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) manageProjectFromPath(w http.ResponseWriter, r *http.Request) (*database.Project, bool) {
	id, ok := pathID(r)
	if !ok {
		h.jsonError(w, "invalid project id", http.StatusBadRequest)
		return nil, false
	}
	project, err := h.projects.GetByID(r.Context(), id)
	if err != nil || project == nil {
		h.jsonError(w, "project not found", http.StatusNotFound)
		return nil, false
	}
	return project, true
}

func (h *Handler) setProjectManagedBy(w http.ResponseWriter, r *http.Request, project *database.Project, managedBy *string) bool {
	if err := h.projects.SetManagedBy(r.Context(), project.ID, managedBy); err != nil {
		h.logger.ErrorContext(r.Context(), "setting project managed_by", "project", project.Slug, "error", err)
		h.jsonError(w, "Failed to record who manages the project", http.StatusInternalServerError)
		return false
	}
	project.ManagedBy = managedBy
	return true
}
