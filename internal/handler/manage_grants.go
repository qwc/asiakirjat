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
