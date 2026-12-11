package handler

import (
	"context"
	"fmt"

	"github.com/qwc/asiakirjat/internal/database"
)

// What the web UI may change of things managed from outside it (#198).
//
// An org, project or access group with managed_by set is configuration a tool
// such as Terraform owns: the UI shows it but does not change or delete it,
// since the next apply would undo the change, or worse, recreate what was
// deleted without its documentation. Grants and group members owned by the
// management API are protected the same way. Everything else stays editable
// alongside, as it does next to config.yaml: a manual grant on a managed
// project, a member added by hand to a managed group.

// managedRefusal is what the UI says instead of changing a managed object.
func managedRefusal(what string, managedBy *string) string {
	return fmt.Sprintf("This %s is managed by %s. Contact your administrator to change it.", what, *managedBy)
}

const (
	apiGrantRefusal  = "This access is managed through the management API. Contact your administrator to change it."
	apiMemberRefusal = "This member is managed through the management API. Contact your administrator to change it."
)

// uiGrant applies a grant made in the UI. Grant upserts on subject and
// scope, so without this check a UI grant would quietly take over the
// management API's grant on the same edge.
func (h *Handler) uiGrant(ctx context.Context, grant *database.AccessGrant) string {
	grant.Source = database.GrantSourceManual
	existing, err := h.existingGrant(ctx, grant)
	if err != nil {
		h.logger.ErrorContext(ctx, "looking up access grant", "error", err)
		return "Could not grant that access."
	}
	if existing != nil && existing.Source == database.GrantSourceAPI {
		return apiGrantRefusal
	}
	if err := h.accessGrants.Grant(ctx, grant); err != nil {
		h.logger.ErrorContext(ctx, "granting access", "error", err)
		return "Could not grant that access."
	}
	return ""
}

// revocableGrant loads a grant a UI form asks to revoke: it must be in the
// page's scope and not owned by the management API.
func (h *Handler) revocableGrant(ctx context.Context, grantID int64, inScope func(*database.AccessGrant) bool) string {
	grant, problem := h.grantInScope(ctx, grantID, inScope)
	if problem != "" {
		return problem
	}
	if grant.Source == database.GrantSourceAPI {
		return apiGrantRefusal
	}
	return ""
}
