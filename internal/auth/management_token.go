package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/store"
)

// The management token (#198) lets a tool such as Terraform administer an
// instance that nobody has signed in to yet: the token comes from the
// environment, and startup makes it valid. Without it, the first token has to
// be created by hand in the web UI, which is exactly the step configuration as
// code is meant to remove.

// ManagementRobot is the robot the management token belongs to.
const ManagementRobot = "management-api"

// managementTokenName marks the token startup owns, so it can be rotated and
// revoked without touching tokens an admin gave the same robot in the UI.
const managementTokenName = "ASIAKIRJAT_MANAGEMENT_TOKEN"

// MinManagementTokenLen is the shortest token accepted. The token is an
// instance-administrator credential; it should be generated, not chosen.
const MinManagementTokenLen = 32

// ManagementTokenResult says what EnsureManagementToken did, for the log.
type ManagementTokenResult string

const (
	ManagementTokenUnchanged ManagementTokenResult = "unchanged"
	ManagementTokenCreated   ManagementTokenResult = "created"
	ManagementTokenRotated   ManagementTokenResult = "rotated"
	ManagementTokenRevoked   ManagementTokenResult = "revoked"
	ManagementTokenNone      ManagementTokenResult = "none"
)

// EnsureManagementToken makes raw the one startup-owned token of the
// management robot, creating the robot as an instance administrator if
// needed. The environment is authoritative: a changed value replaces the old
// token, and an empty one revokes it.
func EnsureManagementToken(ctx context.Context, users store.UserStore, tokens store.TokenStore, raw string) (ManagementTokenResult, error) {
	robot, err := users.GetByUsername(ctx, ManagementRobot)
	if err != nil || robot == nil {
		robot = nil
	}

	if raw == "" {
		if robot == nil || !robot.IsRobot {
			return ManagementTokenNone, nil
		}
		removed, err := deleteManagementTokens(ctx, tokens, robot.ID, "")
		if err != nil {
			return "", err
		}
		if removed {
			return ManagementTokenRevoked, nil
		}
		return ManagementTokenNone, nil
	}

	if len(raw) < MinManagementTokenLen {
		return "", fmt.Errorf("the management token must be at least %d characters; generate one, e.g. with openssl rand -hex 32", MinManagementTokenLen)
	}

	if robot == nil {
		robot = &database.User{Username: ManagementRobot, AuthSource: "robot", Role: "admin", IsRobot: true}
		if err := users.Create(ctx, robot); err != nil {
			return "", fmt.Errorf("creating the %s robot: %w", ManagementRobot, err)
		}
	} else if !robot.IsRobot {
		return "", fmt.Errorf("a user called %s exists and is not a robot; rename it so the management token cannot act as that person", ManagementRobot)
	} else if robot.Role != "admin" {
		// The management API authorizes by role; a robot demoted in the UI
		// would leave a token that authenticates and can do nothing.
		robot.Role = "admin"
		if err := users.Update(ctx, robot); err != nil {
			return "", fmt.Errorf("making the %s robot an instance administrator: %w", ManagementRobot, err)
		}
	}

	hash := HashToken(raw)
	removed, err := deleteManagementTokens(ctx, tokens, robot.ID, hash)
	if err != nil {
		return "", err
	}
	existing, err := tokens.GetByHash(ctx, hash)
	if err == nil && existing != nil {
		if existing.UserID == robot.ID && existing.Name == managementTokenName {
			return ManagementTokenUnchanged, nil
		}
		return "", errors.New("the management token is already in use as another token; generate a new one")
	}

	if err := tokens.Create(ctx, &database.APIToken{
		UserID: robot.ID, TokenHash: hash, Name: managementTokenName, Scopes: "manage",
	}); err != nil {
		return "", fmt.Errorf("creating the management token: %w", err)
	}
	if removed {
		return ManagementTokenRotated, nil
	}
	return ManagementTokenCreated, nil
}

// deleteManagementTokens removes the robot's startup-owned tokens except the
// one with keepHash, and reports whether any went.
func deleteManagementTokens(ctx context.Context, tokens store.TokenStore, robotID int64, keepHash string) (bool, error) {
	list, err := tokens.ListByUser(ctx, robotID)
	if err != nil {
		return false, fmt.Errorf("listing the management robot's tokens: %w", err)
	}
	removed := false
	for _, t := range list {
		if t.Name != managementTokenName || (keepHash != "" && t.TokenHash == keepHash) {
			continue
		}
		if err := tokens.Delete(ctx, t.ID); err != nil {
			return removed, fmt.Errorf("removing an old management token: %w", err)
		}
		removed = true
	}
	return removed, nil
}
