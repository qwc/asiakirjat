package handler

import (
	"net/http"
	"strings"

	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/projects"
	"github.com/qwc/asiakirjat/internal/validation"
)

// manageOrg is an organization as the management API reads and writes it.
type manageOrg struct {
	ID                 int64   `json:"id"`
	Slug               string  `json:"slug"`
	Name               string  `json:"name"`
	Description        string  `json:"description"`
	RetentionDays      *int    `json:"retention_days"`
	VersionKeepPattern *string `json:"version_keep_pattern"`
	ManagedBy          *string `json:"managed_by"`
}

// manageOrgRequest is the body of a create or replace. The slug is fixed once
// created: orgs are referred to by slug in config.yaml, so a slug that moved
// under it would quietly detach the config from the org.
type manageOrgRequest struct {
	Slug               string  `json:"slug"`
	Name               string  `json:"name"`
	Description        string  `json:"description"`
	RetentionDays      *int    `json:"retention_days"`
	VersionKeepPattern *string `json:"version_keep_pattern"`
	ManagedBy          *string `json:"managed_by"`
}

func orgToManage(o *database.Org) manageOrg {
	return manageOrg{
		ID: o.ID, Slug: o.Slug, Name: o.Name, Description: o.Description,
		RetentionDays: o.RetentionDays, VersionKeepPattern: o.VersionKeepPattern,
		ManagedBy: o.ManagedBy,
	}
}

// apply validates a request and copies it onto org. It returns the
// managed_by value to record, or a message for a 400.
func (req *manageOrgRequest) apply(org *database.Org) (string, string) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return "", "name is required"
	}
	if err := retentionDaysValue(req.RetentionDays); err != nil {
		return "", err.Error()
	}
	pattern := optionalPattern(req.VersionKeepPattern)
	if pattern != nil {
		if err := projects.ValidateVersionKeepPattern(*pattern); err != nil {
			return "", "invalid version_keep_pattern: " + err.Error()
		}
	}
	managedBy, err := managedByValue(req.ManagedBy)
	if err != nil {
		return "", err.Error()
	}
	org.Name = name
	org.Description = strings.TrimSpace(req.Description)
	org.RetentionDays = req.RetentionDays
	org.VersionKeepPattern = pattern
	return managedBy, ""
}

func (h *Handler) handleManageListOrgs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	orgs, err := h.orgs.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing orgs", "error", err)
		h.jsonError(w, "Failed to list organizations", http.StatusInternalServerError)
		return
	}
	out := make([]manageOrg, 0, len(orgs))
	for i := range orgs {
		if slug := r.URL.Query().Get("slug"); slug != "" && orgs[i].Slug != slug {
			continue
		}
		out = append(out, orgToManage(&orgs[i]))
	}
	writeManageJSON(w, http.StatusOK, out)
}

func (h *Handler) handleManageGetOrg(w http.ResponseWriter, r *http.Request) {
	org, ok := h.manageOrgFromPath(w, r)
	if !ok {
		return
	}
	writeManageJSON(w, http.StatusOK, orgToManage(org))
}

func (h *Handler) handleManageCreateOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req manageOrgRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	org := &database.Org{}
	managedBy, problem := req.apply(org)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	org.Slug = strings.TrimSpace(req.Slug)
	if org.Slug == "" {
		org.Slug = validation.Slugify(org.Name)
	}
	if !validation.IsValidSlug(org.Slug) {
		h.jsonError(w, "invalid slug: use lowercase letters, digits and single dashes", http.StatusBadRequest)
		return
	}
	if existing, err := h.orgs.GetBySlug(ctx, org.Slug); err == nil && existing != nil {
		h.jsonError(w, "an organization with that slug already exists; import it instead", http.StatusConflict)
		return
	}
	if err := h.orgs.Create(ctx, org); err != nil {
		h.logger.ErrorContext(ctx, "creating org via management API", "error", err)
		h.jsonError(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}
	// Create writes only the identity; the retention defaults and the flag
	// go through the same calls a replace uses.
	if err := h.orgs.Update(ctx, org); err != nil {
		h.logger.ErrorContext(ctx, "setting org defaults via management API", "error", err)
		h.jsonError(w, "Failed to create organization", http.StatusInternalServerError)
		return
	}
	if !h.setOrgManagedBy(w, r, org, &managedBy) {
		return
	}
	writeManageJSON(w, http.StatusCreated, orgToManage(org))
}

func (h *Handler) handleManageUpdateOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, ok := h.manageOrgFromPath(w, r)
	if !ok {
		return
	}
	var req manageOrgRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Slug != "" && req.Slug != org.Slug {
		h.jsonError(w, "an organization's slug cannot be changed", http.StatusBadRequest)
		return
	}
	managedBy, problem := req.apply(org)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	if err := h.orgs.Update(ctx, org); err != nil {
		h.logger.ErrorContext(ctx, "updating org via management API", "org_id", org.ID, "error", err)
		h.jsonError(w, "Failed to update organization", http.StatusInternalServerError)
		return
	}
	if !h.setOrgManagedBy(w, r, org, &managedBy) {
		return
	}
	writeManageJSON(w, http.StatusOK, orgToManage(org))
}

// handleManageDeleteOrg removes an empty org. One that still holds projects
// is refused, as in the UI: deleting the org must not orphan them.
func (h *Handler) handleManageDeleteOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	org, ok := h.manageOrgFromPath(w, r)
	if !ok {
		return
	}
	if org.Slug == database.DefaultOrgSlug {
		h.jsonError(w, "the default organization cannot be deleted", http.StatusConflict)
		return
	}
	if count, err := h.orgs.CountProjects(ctx, org.ID); err == nil && count > 0 {
		h.jsonError(w, "the organization still holds projects; move or delete them first", http.StatusConflict)
		return
	}
	if err := h.orgs.Delete(ctx, org.ID); err != nil {
		h.logger.ErrorContext(ctx, "deleting org via management API", "org_id", org.ID, "error", err)
		h.jsonError(w, "Failed to delete organization", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleManageReleaseOrg hands an org back to the web UI: it stays as it is,
// but is no longer marked as managed from outside.
func (h *Handler) handleManageReleaseOrg(w http.ResponseWriter, r *http.Request) {
	org, ok := h.manageOrgFromPath(w, r)
	if !ok {
		return
	}
	if h.setOrgManagedBy(w, r, org, nil) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) manageOrgFromPath(w http.ResponseWriter, r *http.Request) (*database.Org, bool) {
	id, ok := pathID(r)
	if !ok {
		h.jsonError(w, "invalid organization id", http.StatusBadRequest)
		return nil, false
	}
	org, err := h.orgs.GetByID(r.Context(), id)
	if err != nil || org == nil {
		h.jsonError(w, "organization not found", http.StatusNotFound)
		return nil, false
	}
	return org, true
}

func (h *Handler) setOrgManagedBy(w http.ResponseWriter, r *http.Request, org *database.Org, managedBy *string) bool {
	if err := h.orgs.SetManagedBy(r.Context(), org.ID, managedBy); err != nil {
		h.logger.ErrorContext(r.Context(), "setting org managed_by", "org_id", org.ID, "error", err)
		h.jsonError(w, "Failed to record who manages the organization", http.StatusInternalServerError)
		return false
	}
	org.ManagedBy = managedBy
	return true
}
