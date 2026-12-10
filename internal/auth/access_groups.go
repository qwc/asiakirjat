package auth

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/store"
)

// syncAccessGroupMembership records which access groups a user belongs to
// according to the auth source they just signed in with (issues #150, #151).
//
// This is the whole login-time authorization job in the new model, and it is
// smaller than what it replaces because it decides nothing about access. It
// records one fact — "this user is in these groups" — and the grant edge turns
// that into roles at check time. Previously each source had to work out roles
// for projects, for global access and for access lists separately, from three
// tables that happened to hold the same shape.
//
// Members naming a user need nothing here: they are matched by username when
// access is checked, so naming someone works immediately rather than waiting
// for a login that may never come (the bug behind issue #135).
//
// LDAP and OAuth2 share this rather than keeping a copy each; two copies of an
// authorization rule is how they drift.
func syncAccessGroupMembership(
	ctx context.Context,
	groups store.AccessGroupStore,
	logger *slog.Logger,
	user *database.User,
	providerGroups []string,
	subjectType string,
	source string,
) error {
	// Matched here rather than in SQL: an LDAP group is the same group however
	// its DN is written (subjectKey), which a string comparison in the
	// database cannot tell (#167).
	members, err := groups.ListMembersBySubjectType(ctx, subjectType)
	if err != nil {
		return fmt.Errorf("listing access group members: %w", err)
	}
	userGroups := make(map[string]bool, len(providerGroups))
	for _, g := range providerGroups {
		userGroups[subjectKey(subjectType, g)] = true
	}
	seen := map[int64]bool{}
	var matched []int64
	for _, m := range members {
		if seen[m.GroupID] || !userGroups[subjectKey(subjectType, m.SubjectIdentifier)] {
			continue
		}
		seen[m.GroupID] = true
		matched = append(matched, m.GroupID)
	}

	logger.DebugContext(ctx, "resolved access group membership",
		"user", user.Username, "source", source,
		"provider_groups", len(providerGroups), "access_groups", len(matched))

	// SetResolvedForUser reconciles rather than deleting and re-inserting, so a
	// user who is still in the group never loses access mid-login.
	if err := groups.SetResolvedForUser(ctx, user.ID, source, matched); err != nil {
		return fmt.Errorf("recording access group membership: %w", err)
	}
	return nil
}
