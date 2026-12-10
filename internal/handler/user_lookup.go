package handler

import (
	"context"

	"github.com/qwc/asiakirjat/internal/database"
)

// usersByID maps every account, people and robots alike, by ID, for showing
// who did something. users.List leaves robots out because the admin users
// page lists them separately; a name lookup built on it alone called every
// robot a deleted user (#177) and every robot token a person's (the tokens
// page). A failed lookup is logged rather than silently rendered as
// "(deleted user)" everywhere.
func (h *Handler) usersByID(ctx context.Context) map[int64]database.User {
	byID := make(map[int64]database.User)
	people, err := h.users.List(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing users", "error", err)
	}
	robots, err := h.users.ListRobots(ctx)
	if err != nil {
		h.logger.ErrorContext(ctx, "listing robots", "error", err)
	}
	for _, u := range append(people, robots...) {
		byID[u.ID] = u
	}
	return byID
}
