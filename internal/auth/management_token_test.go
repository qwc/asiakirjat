package auth

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
)

// The management token from the environment is what lets Terraform reach an
// instance nobody has signed in to. The environment is authoritative: setting
// it makes the token work, changing it rotates, clearing it revokes.
func TestEnsureManagementToken(t *testing.T) {
	authn, tokens, users, _ := setupTokenAuth(t)
	ctx := context.Background()
	first := strings.Repeat("a", 64)
	second := strings.Repeat("b", 64)

	works := func(raw string) bool {
		req := httptest.NewRequest("GET", "/api/manage/orgs", nil)
		req.Header.Set("Authorization", "Bearer "+raw)
		user, token := authn.AuthenticateRequestWithToken(req)
		return user != nil && user.Role == "admin" && token.ProjectID == nil && token.Scopes == "manage"
	}
	ensure := func(raw string, want ManagementTokenResult) {
		t.Helper()
		got, err := EnsureManagementToken(ctx, users, tokens, raw)
		if err != nil || got != want {
			t.Fatalf("EnsureManagementToken: got %q, %v; want %q", got, err, want)
		}
	}

	ensure("", ManagementTokenNone)
	ensure(first, ManagementTokenCreated)
	if !works(first) {
		t.Fatal("the management token does not authenticate as an instance-admin manage token")
	}
	ensure(first, ManagementTokenUnchanged)

	// A token an admin gave the same robot in the UI is not startup's.
	robot, _ := users.GetByUsername(ctx, ManagementRobot)
	if err := tokens.Create(ctx, &database.APIToken{UserID: robot.ID, TokenHash: HashToken("ui-token"), Name: "ci", Scopes: "manage"}); err != nil {
		t.Fatal(err)
	}

	ensure(second, ManagementTokenRotated)
	if works(first) || !works(second) {
		t.Errorf("after rotation: first works=%v, second works=%v", works(first), works(second))
	}

	// Demoted in the UI, the robot is made an administrator again.
	robot, _ = users.GetByUsername(ctx, ManagementRobot)
	robot.Role = "viewer"
	if err := users.Update(ctx, robot); err != nil {
		t.Fatal(err)
	}
	ensure(second, ManagementTokenUnchanged)
	if !works(second) {
		t.Error("a demoted management robot was not restored to admin")
	}

	ensure("", ManagementTokenRevoked)
	if works(second) {
		t.Error("clearing the variable did not revoke the token")
	}
	if _, err := tokens.GetByHash(ctx, HashToken("ui-token")); err != nil {
		t.Errorf("revoking removed a token startup does not own: %v", err)
	}
}

func TestEnsureManagementTokenRefuses(t *testing.T) {
	_, tokens, users, _ := setupTokenAuth(t)
	ctx := context.Background()

	if _, err := EnsureManagementToken(ctx, users, tokens, "short"); err == nil {
		t.Error("a short token was accepted")
	}

	// A person who happens to have the robot's name must not become the
	// token's owner.
	hash := "x"
	if err := users.Create(ctx, &database.User{Username: ManagementRobot, Password: &hash, AuthSource: "builtin", Role: "viewer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureManagementToken(ctx, users, tokens, strings.Repeat("c", 64)); err == nil {
		t.Error("the token was attached to a non-robot user")
	}
}
