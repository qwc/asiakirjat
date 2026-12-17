package handler

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/qwc/asiakirjat/internal/auth"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/validation"
)

// Admin handlers for projects and their per-project access.

func (h *Handler) handleAdminProjects(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)

	isAdmin := user != nil && user.Role == "admin"

	allProjects, err := h.projects.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing projects", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	// Admins see all projects; editors only see projects they have access to
	var projects []database.Project
	if isAdmin {
		projects = allProjects
	} else {
		projects = h.filterAccessibleProjects(ctx, user, allProjects)
	}

	// Resolve creator IDs to usernames for the "Created by" column. Build the
	// lookup from the full user list once.
	userMap := make(map[int64]string)
	for id, u := range h.usersByID(ctx) {
		userMap[id] = u.Username
	}

	// projectView decorates a project with its creator name and whether the
	// current user may manage it (so the template can show Edit/Delete only on
	// the rows that allow it — admins on all, editors on their own creations).
	type projectView struct {
		database.Project
		CreatedByName string
		CanManage     bool
	}
	projectViews := make([]projectView, 0, len(projects))
	for i := range projects {
		p := projects[i]
		name := ""
		if p.CreatedBy != nil {
			name = userMap[*p.CreatedBy]
		}
		projectViews = append(projectViews, projectView{
			Project:       p,
			CreatedByName: name,
			CanManage:     h.canManage(ctx, user, &p),
		})
	}

	orgs, err := h.orgs.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing orgs", "error", err)
	}

	reindexRunning, reindexProgress := h.reindex.snapshot()
	data := map[string]any{
		"User":            user,
		"IsAdmin":         isAdmin,
		"Orgs":            orgs,
		"Projects":        projectViews,
		"ReindexRunning":  reindexRunning,
		"ReindexProgress": reindexProgress,
	}

	// Check for flash message from query parameter
	switch r.URL.Query().Get("msg") {
	case "reindex_started":
		data["Flash"] = &Flash{
			Type:    "success",
			Message: "Search index rebuild started in background",
		}
	case "reindex_already_running":
		data["Flash"] = &Flash{
			Type:    "warning",
			Message: "Reindex is already running",
		}
	case "docs_deployed":
		data["Flash"] = &Flash{
			Type:    "success",
			Message: "Built-in documentation deployed successfully",
		}
	case "visibility_restricted":
		data["Flash"] = &Flash{
			Type:    "warning",
			Message: "Project visibility changed from public — review project access so the intended users still have access.",
		}
	}

	h.render(w, r, "admin_projects", data)
}

func (h *Handler) handleAdminCreateProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	// Parse retention_days form input.
	var retentionDays *int
	if rd := r.FormValue("retention_days"); rd != "" {
		if days, err := strconv.Atoi(rd); err == nil && days >= 0 {
			retentionDays = &days
		}
	}

	// A project can be placed in an organization at creation: putting it in the
	// wrong one first and moving it after is a needless round trip, and the
	// org decides who can already reach it.
	var orgID *int64
	if id, err := strconv.ParseInt(r.FormValue("org_id"), 10, 64); err == nil && id > 0 {
		orgID = &id
	}

	_, err := h.projectService.Create(ctx, projects.CreateOptions{
		Slug:          r.FormValue("slug"),
		Name:          r.FormValue("name"),
		Description:   r.FormValue("description"),
		Exposure:      r.FormValue("exposure"),
		OrgID:         orgID,
		RetentionDays: retentionDays,
		Creator:       auth.UserFromContext(ctx),
	})
	switch {
	case errors.Is(err, projects.ErrInvalidSlug):
		http.Error(w, "Invalid slug: must be 1-128 lowercase alphanumeric characters with single hyphens between segments", http.StatusBadRequest)
		return
	case errors.Is(err, projects.ErrInvalidVisibility):
		http.Error(w, "Invalid exposure: must be public, authenticated or granted", http.StatusBadRequest)
		return
	case errors.Is(err, projects.ErrPublicRequiresAdmin):
		http.Error(w, "Forbidden: only admins can create public projects", http.StatusForbidden)
		return
	case errors.Is(err, projects.ErrSlugConflict):
		http.Error(w, "Project with this slug already exists", http.StatusConflict)
		return
	case err != nil:
		h.logger.ErrorContext(ctx, "creating project", "error", err)
		http.Error(w, "Failed to create project", http.StatusInternalServerError)
		return
	}

	h.redirect(w, r, "/admin/projects", http.StatusSeeOther)
}

func (h *Handler) handleAdminEditProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}

	if !h.canManage(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	accessList, _ := h.access.ListByProject(ctx, project.ID)
	users, _ := h.users.List(ctx)

	type accessView struct {
		UserID   int64
		Username string
		Role     string
		Source   string
	}
	var accessViews []accessView
	hasSyncedAccess := false
	userMap := make(map[int64]string)
	for id, u := range h.usersByID(ctx) {
		userMap[id] = u.Username
	}
	for _, a := range accessList {
		if a.Source != database.AccessSourceManual {
			hasSyncedAccess = true
		}
		accessViews = append(accessViews, accessView{
			UserID:   a.UserID,
			Username: userMap[a.UserID],
			Role:     a.Role,
			Source:   a.Source,
		})
	}

	createdByName := ""
	if project.CreatedBy != nil {
		createdByName = userMap[*project.CreatedBy]
	}

	// Build retention display info: what an empty field falls back to, and
	// whose default that is (#160).
	retentionDisplay := ""
	if project.RetentionDays != nil {
		retentionDisplay = strconv.Itoa(*project.RetentionDays)
	}
	inheritedDays, daysSource := h.inheritedRetentionDays(ctx, project)
	inheritedRetention := sourceLabel(daysSource) + ": unlimited"
	if inheritedDays > 0 {
		inheritedRetention = sourceLabel(daysSource) + ": " + strconv.Itoa(inheritedDays) + " days"
	}
	inheritedPattern, patternSource := h.inheritedKeepPattern(ctx, project)
	inheritedKeep := sourceLabel(patternSource) + ": semver-looking tags"
	if inheritedPattern != "" {
		inheritedKeep = sourceLabel(patternSource) + ": " + inheritedPattern
	}

	grants, err := h.accessGrants.ListByProject(ctx, project.ID)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing project grants", "project", project.Slug, "error", err)
	}

	orgs, err := h.orgs.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing orgs", "error", err)
	}

	h.render(w, r, "admin_project_edit", map[string]any{
		"User":                   user,
		"Grants":                 h.grantViews(ctx, grants),
		"AccessGroups":           h.availableAccessGroups(ctx),
		"Orgs":                   orgs,
		"CurrentOrgID":           currentOrgID(project),
		"IsAdmin":                user != nil && user.Role == "admin",
		"Project":                project,
		"CreatedByName":          createdByName,
		"AccessList":             accessViews,
		"HasSyncedAccess":        hasSyncedAccess,
		"Users":                  users,
		"RetentionDisplay":       retentionDisplay,
		"VersionKeepPattern":     keepPatternDisplay(project),
		"ImmutablePattern":       immutablePatternDisplay(project),
		"GlobalImmutablePattern": h.config.Projects.ImmutablePattern,
		"InheritedRetention":     inheritedRetention,
		"InheritedKeepPattern":   inheritedKeep,
	})
}

// sourceLabel names where an inherited retention default comes from.
func sourceLabel(source string) string {
	if source == "org" {
		return "Organization default"
	}
	return "Instance default"
}

func (h *Handler) handleAdminUpdateProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}

	if !h.canManage(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if project.ManagedBy != nil {
		h.projectAccessError(w, r, slug, managedRefusal("project", project.ManagedBy))
		return
	}

	newSlug := r.FormValue("slug")
	if !validation.IsValidSlug(newSlug) {
		http.Error(w, "Invalid slug: must be 1-128 lowercase alphanumeric characters with single hyphens between segments", http.StatusBadRequest)
		return
	}
	previousVisibility := project.Visibility
	project.Slug = newSlug
	project.Name = r.FormValue("name")
	project.Description = r.FormValue("description")
	// One rule for both paths: projects.ValidateVisibility is what
	// Service.Create applies, including that only admins may publish and
	// that list visibility needs the list it points at.
	// The form posts exposure; visibility is derived when absent, so a caller
	// that only knows the new field is not rejected. Both are kept in step
	// until the visibility column goes.
	exposure := r.FormValue("exposure")
	if exposure == "" {
		exposure = project.Exposure
	}
	visibility := r.FormValue("visibility")
	if visibility == "" {
		visibility = visibilityForExposure(exposure, project.Visibility)
	}
	// The access-list picker is gone: a project's audience is expressed with
	// grants now. ValidateVisibility still guards who may publish publicly.
	switch err := projects.ValidateVisibility(visibility, nil, user); {
	case errors.Is(err, projects.ErrPublicRequiresAdmin):
		http.Error(w, "Forbidden: only admins can make projects public", http.StatusForbidden)
		return
	case errors.Is(err, projects.ErrListRequired):
		http.Error(w, "Choose an access list for list visibility", http.StatusBadRequest)
		return
	case err != nil:
		http.Error(w, "Invalid visibility", http.StatusBadRequest)
		return
	}
	project.Visibility = visibility

	// Exposure is what the checker reads now (#150, #151); visibility is kept
	// in step with it until the column goes, so a downgrade of this build does
	// not resurrect a stale value.
	if !database.ValidExposure(exposure) {
		http.Error(w, "Invalid exposure", http.StatusBadRequest)
		return
	}
	// Only admins may publish to signed-out visitors, matching the rule that
	// already governed public visibility.
	if exposure == database.ExposurePublic && (user == nil || user.Role != "admin") {
		http.Error(w, "Only admins can make a project public", http.StatusForbidden)
		return
	}
	project.Exposure = exposure

	if orgID, err := strconv.ParseInt(r.FormValue("org_id"), 10, 64); err == nil && orgID > 0 {
		project.OrgID = &orgID
	}
	// Any list a project still points at is inert: the checker reads grants.
	// Clearing it keeps the row from implying otherwise.
	project.AccessListID = nil

	// A version keep pattern is optional; empty clears it and restores the
	// "keep semver tags" default.
	keepPattern := strings.TrimSpace(r.FormValue("version_keep_pattern"))
	if err := projects.ValidateVersionKeepPattern(keepPattern); err != nil {
		// Deliberately verbose: this error describes the regular expression
		// the admin just typed ("missing closing )"), which is the whole
		// point of showing it. Nothing internal is quoted.
		http.Error(w, "Invalid version keep pattern: "+err.Error(), http.StatusBadRequest)
		return
	}
	if keepPattern == "" {
		project.VersionKeepPattern = nil
	} else {
		project.VersionKeepPattern = &keepPattern
	}

	// Likewise optional; empty falls back to projects.immutable_pattern.
	immutablePattern := strings.TrimSpace(r.FormValue("version_immutable_pattern"))
	if err := projects.ValidateImmutablePattern(immutablePattern); err != nil {
		http.Error(w, "Invalid immutable version pattern: "+err.Error(), http.StatusBadRequest)
		return
	}
	if immutablePattern == "" {
		project.VersionImmutablePattern = nil
	} else {
		project.VersionImmutablePattern = &immutablePattern
	}

	// Parse retention_days: empty = NULL (use global default), "0" = unlimited, positive = override
	if rd := r.FormValue("retention_days"); rd == "" {
		project.RetentionDays = nil
	} else if days, err := strconv.Atoi(rd); err == nil && days >= 0 {
		project.RetentionDays = &days
	} else {
		project.RetentionDays = nil
	}

	// Persist under the per-project lock so a rename (which moves the on-disk
	// directory) can't race an in-flight archive extraction for the same
	// project. Keyed on the immutable ID; the slug is what's changing.
	unlock := h.projectLocks.Lock(project.ID)
	err = h.projectService.Update(ctx, project, slug)
	unlock()
	if err != nil {
		if errors.Is(err, projects.ErrSlugConflict) {
			http.Error(w, "A project with that slug already exists", http.StatusConflict)
			return
		}
		if errors.Is(err, projects.ErrStorageMissing) {
			http.Error(w, "Cannot rename: this project's documentation directory is missing on disk. "+
				"The rename was not applied. Restart the server to run storage repair, or contact an administrator.",
				http.StatusConflict)
			return
		}
		h.logger.ErrorContext(ctx, "updating project", "error", err)
		http.Error(w, "Failed to update project", http.StatusInternalServerError)
		return
	}

	// When the slug changed, the deployed docs were moved to the new path but
	// the search index still points at the old slug. Refresh it asynchronously
	// (it walks files) so search results link to the new URL.
	if project.Slug != slug {
		h.reindexProjectAsync(project)
	}

	// Flag visibility transitions away from public so the admin sees the
	// "review access" prompt (audit M-3). Editors who had implicit access
	// to a public project lose it the moment the project goes private/custom.
	dest := "/admin/projects"
	if previousVisibility == database.VisibilityPublic && project.Visibility != database.VisibilityPublic {
		dest += "?msg=visibility_restricted"
	}
	h.redirect(w, r, dest, http.StatusSeeOther)
}

func (h *Handler) handleAdminDeleteProject(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}

	if !h.canManage(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if project.ManagedBy != nil {
		h.projectAccessError(w, r, slug, managedRefusal("project", project.ManagedBy))
		return
	}

	if err := h.removeProject(ctx, project); err != nil {
		h.logger.ErrorContext(ctx, "deleting project", "error", err)
		http.Error(w, "Failed to delete project", http.StatusInternalServerError)
		return
	}
	h.redirect(w, r, "/admin/projects", http.StatusSeeOther)
}

// removeProject deletes a project with everything it holds: its search index
// entries, its row (versions and grants cascade) and its directory. The web
// UI and the management API both end here.
func (h *Handler) removeProject(ctx context.Context, project *database.Project) error {
	// Delete search index entries for all versions before deleting project
	if h.searchIndex != nil {
		versions, err := h.versions.ListByProject(ctx, project.ID)
		if err == nil {
			for _, v := range versions {
				if err := h.searchIndex.DeleteVersion(project.ID, v.ID); err != nil {
					h.logger.ErrorContext(ctx, "deleting version from search index", "error", err, "project", project.Slug, "version", v.Tag)
				}
			}
		}
	}

	// Under the per-project lock, like a rename: removing the directory while
	// an upload is extracting into it would leave half a project on disk, and
	// a leftover directory is exactly what this delete exists to prevent.
	unlock := h.projectLocks.Lock(project.ID)
	err := h.projects.Delete(ctx, project.ID)
	if err == nil {
		// The row is gone, so the project is deleted as far as the user is
		// concerned. A directory that resists removal is a disk leak worth
		// reporting, not a reason to fail a delete that already happened.
		if storageErr := h.storage.DeleteProject(project.Slug); storageErr != nil {
			h.logger.ErrorContext(ctx, "deleting project storage", "error", storageErr, "project", project.Slug)
		}
	}
	unlock()
	if err != nil {
		return err
	}

	h.invalidateLatestTagsCache()
	return nil
}

// currentOrgID flattens the project's nullable org for the edit form, which
// cannot dereference a pointer. 0 means "not set", which the store resolves to
// the default org on save.
func currentOrgID(project *database.Project) int64 {
	if project.OrgID == nil {
		return 0
	}
	return *project.OrgID
}

// exposureForVisibility mirrors the store's transitional mapping so the edit
// form can fall back to it when a caller posts only the legacy field.
func exposureForVisibility(visibility string) string {
	if visibility == database.VisibilityPublic {
		return database.ExposurePublic
	}
	return database.ExposureGranted
}

// handleAdminGrantProjectAccess points a group or a user at this project with
// a role. This is the whole per-project access UI now: one table, one form,
// the same shape as an org's.
func (h *Handler) handleAdminGrantProjectAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}
	if !h.canManage(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	grant, problem := h.grantFromForm(ctx, r)
	if problem != "" {
		h.projectAccessError(w, r, slug, problem)
		return
	}
	grant.ProjectID = &project.ID

	if problem := h.uiGrant(ctx, grant); problem != "" {
		h.projectAccessError(w, r, slug, problem)
		return
	}
	h.redirect(w, r, "/admin/projects/"+slug+"/edit?msg=granted", http.StatusSeeOther)
}

// handleAdminRevokeProjectAccess removes one grant, and says so when the click
// matched nothing rather than redirecting as though it worked (issue #126).
func (h *Handler) handleAdminRevokeProjectAccess(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := auth.UserFromContext(ctx)
	slug := r.PathValue("slug")

	project, err := h.projects.GetBySlug(ctx, slug)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}
	if !h.canManage(ctx, user, project) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	grantID, err := strconv.ParseInt(r.FormValue("grant_id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid grant", http.StatusBadRequest)
		return
	}

	// The form names a grant by id; only one on this project may go, or the
	// admin of one project could revoke access to any other.
	if problem := h.revocableGrant(ctx, grantID, func(g *database.AccessGrant) bool {
		return g.ProjectID != nil && *g.ProjectID == project.ID
	}); problem != "" {
		h.projectAccessError(w, r, slug, problem)
		return
	}

	removed, err := h.accessGrants.Revoke(ctx, grantID)
	if err != nil {
		h.logger.ErrorContext(ctx, "revoking project access", "project", slug, "grant_id", grantID, "error", err)
		h.projectAccessError(w, r, slug, "Could not revoke that access.")
		return
	}
	if !removed {
		h.projectAccessError(w, r, slug, "That grant no longer exists.")
		return
	}
	h.redirect(w, r, "/admin/projects/"+slug+"/edit?msg=revoked", http.StatusSeeOther)
}

func (h *Handler) projectAccessError(w http.ResponseWriter, r *http.Request, slug, message string) {
	h.redirect(w, r, "/admin/projects/"+slug+"/edit?msg=error&error="+url.QueryEscape(message), http.StatusSeeOther)
}

// visibilityForExposure keeps the legacy column in step with exposure while
// both exist. A project that is not public keeps whichever narrow visibility
// it already had, since the four old values differ only in which grants
// applied — a distinction the grant table now carries on its own.
func visibilityForExposure(exposure, current string) string {
	if exposure == database.ExposurePublic {
		return database.VisibilityPublic
	}
	if current == "" || current == database.VisibilityPublic {
		return database.VisibilityCustom
	}
	return current
}
