package handler

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/qwc/asiakirjat/internal/database"
)

// Grants through the management API (#198).
//
// A grant needs no managed_by column: its source already says who owns it,
// and the API's are "api". As with group members, the API changes only its
// own grants. Declaring one the UI made adopts it; one config.yaml owns is
// refused, since the next startup would take it back.

// manageGrant names its user by username: users are not managed through this
// API, and a username is what a configuration knows them by.
type manageGrant struct {
	ID        int64   `json:"id"`
	GroupID   *int64  `json:"group_id"`
	User      *string `json:"user"`
	OrgID     *int64  `json:"org_id"`
	ProjectID *int64  `json:"project_id"`
	Role      string  `json:"role"`
	Source    string  `json:"source"`
}

type manageGrantRequest struct {
	GroupID   *int64  `json:"group_id"`
	User      *string `json:"user"`
	OrgID     *int64  `json:"org_id"`
	ProjectID *int64  `json:"project_id"`
	Role      string  `json:"role"`
}

// resolve checks a request against what exists and builds the grant it asks
// for, or returns a message for a 400.
func (h *Handler) resolveManageGrant(ctx context.Context, req *manageGrantRequest) (*database.AccessGrant, string) {
	user := ""
	if req.User != nil {
		user = strings.TrimSpace(*req.User)
	}
	if (req.GroupID != nil) == (user != "") {
		return nil, "name exactly one of group_id and user"
	}
	if (req.OrgID != nil) == (req.ProjectID != nil) {
		return nil, "name exactly one of org_id and project_id"
	}
	if !database.ValidGrantRole(req.Role) {
		return nil, "role must be viewer, editor or admin"
	}

	grant := &database.AccessGrant{Role: req.Role, Source: database.GrantSourceAPI}
	if req.GroupID != nil {
		if g, err := h.accessGroups.GetByID(ctx, *req.GroupID); err != nil || g == nil {
			return nil, "no access group with that group_id"
		}
		grant.GroupID = req.GroupID
	} else {
		u, err := h.users.GetByUsername(ctx, user)
		if err != nil || u == nil {
			return nil, "no user called " + user + "; a user exists once they have signed in"
		}
		grant.UserID = &u.ID
	}
	if req.OrgID != nil {
		if o, err := h.orgs.GetByID(ctx, *req.OrgID); err != nil || o == nil {
			return nil, "no organization with that org_id"
		}
		grant.OrgID = req.OrgID
	} else {
		if p, err := h.projects.GetByID(ctx, *req.ProjectID); err != nil || p == nil {
			return nil, "no project with that project_id"
		}
		grant.ProjectID = req.ProjectID
	}
	return grant, ""
}

func sameGrantEdge(a, b *database.AccessGrant) bool {
	eq := func(x, y *int64) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	return eq(a.GroupID, b.GroupID) && eq(a.UserID, b.UserID) && eq(a.OrgID, b.OrgID) && eq(a.ProjectID, b.ProjectID)
}

// existingGrant finds the grant already on the same subject and scope, if any.
func (h *Handler) existingGrant(ctx context.Context, g *database.AccessGrant) (*database.AccessGrant, error) {
	var grants []database.AccessGrant
	var err error
	if g.OrgID != nil {
		grants, err = h.accessGrants.ListByOrg(ctx, *g.OrgID)
	} else {
		grants, err = h.accessGrants.ListByProject(ctx, *g.ProjectID)
	}
	if err != nil {
		return nil, err
	}
	for i := range grants {
		if sameGrantEdge(&grants[i], g) {
			return &grants[i], nil
		}
	}
	return nil, nil
}

func (h *Handler) grantToManage(ctx context.Context, g *database.AccessGrant) manageGrant {
	out := manageGrant{ID: g.ID, GroupID: g.GroupID, OrgID: g.OrgID, ProjectID: g.ProjectID, Role: g.Role, Source: g.Source}
	if g.UserID != nil {
		name := fmt.Sprintf("(deleted user %d)", *g.UserID)
		if u, err := h.users.GetByID(ctx, *g.UserID); err == nil && u != nil {
			name = u.Username
		}
		out.User = &name
	}
	return out
}

// grantFilter reads the list endpoint's lookup parameters.
func grantFilter(r *http.Request) func(manageGrant) bool {
	q := r.URL.Query()
	idMatches := func(param string, v *int64) bool {
		s := q.Get(param)
		if s == "" {
			return true
		}
		id, err := strconv.ParseInt(s, 10, 64)
		return err == nil && v != nil && *v == id
	}
	return func(g manageGrant) bool {
		if user := q.Get("user"); user != "" && (g.User == nil || *g.User != user) {
			return false
		}
		return idMatches("group_id", g.GroupID) && idMatches("org_id", g.OrgID) && idMatches("project_id", g.ProjectID)
	}
}

func (h *Handler) handleManageListGrants(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	grants, err := h.accessGrants.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing access grants", "error", err)
		h.jsonError(w, "Failed to list grants", http.StatusInternalServerError)
		return
	}
	keep := grantFilter(r)
	out := make([]manageGrant, 0, len(grants))
	for i := range grants {
		if g := h.grantToManage(ctx, &grants[i]); keep(g) {
			out = append(out, g)
		}
	}
	writeManageJSON(w, http.StatusOK, out)
}

func (h *Handler) handleManageGetGrant(w http.ResponseWriter, r *http.Request) {
	if grant, ok := h.manageGrantFromPath(w, r); ok {
		writeManageJSON(w, http.StatusOK, h.grantToManage(r.Context(), grant))
	}
}

// handleManageCreateGrant creates a grant, or adopts one made in the UI on
// the same subject and scope: declaring it is taking it over.
func (h *Handler) handleManageCreateGrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var req manageGrantRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	grant, problem := h.resolveManageGrant(ctx, &req)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	existing, err := h.existingGrant(ctx, grant)
	if err != nil {
		h.logger.ErrorContext(ctx, "looking up access grant", "error", err)
		h.jsonError(w, "Failed to create grant", http.StatusInternalServerError)
		return
	}
	if existing != nil {
		switch existing.Source {
		case database.GrantSourceConfig:
			h.jsonError(w, "this grant is declared in config.yaml; remove it there first", http.StatusConflict)
			return
		case database.GrantSourceAPI:
			h.jsonError(w, fmt.Sprintf("this grant already exists with id %d; import it instead", existing.ID), http.StatusConflict)
			return
		}
	}
	if !h.writeGrant(w, r, grant) {
		return
	}
	writeManageJSON(w, http.StatusCreated, h.grantToManage(ctx, grant))
}

// handleManageUpdateGrant changes a grant's role. Its subject and scope are
// what the grant is; changing them means replacing the grant.
func (h *Handler) handleManageUpdateGrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	existing, ok := h.manageGrantFromPath(w, r)
	if !ok || !h.notConfigGrant(w, existing) {
		return
	}
	var req manageGrantRequest
	if err := decodeManageJSON(r, &req); err != nil {
		h.jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	grant, problem := h.resolveManageGrant(ctx, &req)
	if problem != "" {
		h.jsonError(w, problem, http.StatusBadRequest)
		return
	}
	if !sameGrantEdge(grant, existing) {
		h.jsonError(w, "a grant's subject and scope cannot change; create a new grant instead", http.StatusBadRequest)
		return
	}
	if !h.writeGrant(w, r, grant) {
		return
	}
	writeManageJSON(w, http.StatusOK, h.grantToManage(ctx, grant))
}

func (h *Handler) handleManageDeleteGrant(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	grant, ok := h.manageGrantFromPath(w, r)
	if !ok || !h.notConfigGrant(w, grant) {
		return
	}
	if _, err := h.accessGrants.Revoke(ctx, grant.ID); err != nil {
		h.logger.ErrorContext(ctx, "revoking access grant via management API", "grant_id", grant.ID, "error", err)
		h.jsonError(w, "Failed to delete grant", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleManageReleaseGrant hands a grant back to the web UI unchanged.
func (h *Handler) handleManageReleaseGrant(w http.ResponseWriter, r *http.Request) {
	grant, ok := h.manageGrantFromPath(w, r)
	if !ok || !h.notConfigGrant(w, grant) {
		return
	}
	grant.Source = database.GrantSourceManual
	if h.writeGrant(w, r, grant) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) notConfigGrant(w http.ResponseWriter, grant *database.AccessGrant) bool {
	if grant.Source == database.GrantSourceConfig {
		h.jsonError(w, "this grant is declared in config.yaml; change it there", http.StatusConflict)
		return false
	}
	return true
}

// writeGrant stores a grant. Grant upserts on subject and scope, so this also
// adopts a UI grant on the same edge.
func (h *Handler) writeGrant(w http.ResponseWriter, r *http.Request, grant *database.AccessGrant) bool {
	if err := h.accessGrants.Grant(r.Context(), grant); err != nil {
		h.logger.ErrorContext(r.Context(), "writing access grant via management API", "error", err)
		h.jsonError(w, "Failed to write grant", http.StatusInternalServerError)
		return false
	}
	return true
}

func (h *Handler) manageGrantFromPath(w http.ResponseWriter, r *http.Request) (*database.AccessGrant, bool) {
	id, ok := pathID(r)
	if !ok {
		h.jsonError(w, "invalid grant id", http.StatusBadRequest)
		return nil, false
	}
	grant, err := h.accessGrants.GetByID(r.Context(), id)
	if err != nil || grant == nil {
		h.jsonError(w, "grant not found", http.StatusNotFound)
		return nil, false
	}
	return grant, true
}
