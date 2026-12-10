package auth

import (
	"context"
	"testing"

	"github.com/qwc/asiakirjat/internal/database"
	sqlstore "github.com/qwc/asiakirjat/internal/store/sql"
	"github.com/qwc/asiakirjat/internal/testutil"
)

func TestLDAPDNKey(t *testing.T) {
	server := "CN=Team X,OU=Teams,OU=Groups,DC=corp,DC=local"
	same := []string{
		"CN=Team X, OU=Teams, OU=Groups, DC=corp, DC=local", // spaces after commas
		"cn=team x,ou=teams,ou=groups,dc=corp,dc=local",     // case
		" CN=Team X,OU=Teams,OU=Groups,DC=corp,DC=local ",   // surrounding space
	}
	for _, dn := range same {
		if ldapDNKey(dn) != ldapDNKey(server) {
			t.Errorf("%q and %q name the same group but compare unequal", dn, server)
		}
	}

	if ldapDNKey(`CN=M\C3\BCller,OU=Groups,DC=corp,DC=local`) != ldapDNKey("CN=Müller,OU=Groups,DC=corp,DC=local") {
		t.Error("a hex-escaped character and the raw character compare unequal")
	}

	different := [][2]string{
		{"CN=Team X,OU=Teams,DC=corp,DC=local", "CN=Team Y,OU=Teams,DC=corp,DC=local"},
		{"CN=Team X,OU=Teams,DC=corp,DC=local", "CN=Team X,OU=Other,DC=corp,DC=local"},
		// An escaped comma is part of the value, not a separator.
		{`CN=a\,OU=b,DC=corp`, "CN=a,OU=b,DC=corp"},
	}
	for _, d := range different {
		if ldapDNKey(d[0]) == ldapDNKey(d[1]) {
			t.Errorf("%q and %q are different groups but compare equal", d[0], d[1])
		}
	}

	// Not a DN: compared as before, case-insensitively.
	if ldapDNKey("Editors") != ldapDNKey("editors") {
		t.Error("a plain group name no longer matches case-insensitively")
	}
}

// OAuth2 group names are not DNs and must not be parsed as one.
func TestSubjectKeyLeavesOAuth2NamesAlone(t *testing.T) {
	if subjectKey(database.SubjectTypeOAuth2Group, "Team, A") == subjectKey(database.SubjectTypeOAuth2Group, "team,a") {
		t.Error("OAuth2 group names were normalized like DNs")
	}
	if subjectKey(database.SubjectTypeOAuth2Group, "Team-A") != subjectKey(database.SubjectTypeOAuth2Group, "team-a") {
		t.Error("OAuth2 group names no longer match case-insensitively")
	}
}

// An access group naming an LDAP group the way an admin tool shows it must
// match the DN the server reports in memberOf (#167).
func TestAccessGroupMatchesDNWrittenDifferently(t *testing.T) {
	ctx := context.Background()
	db := testutil.NewTestDB(t)
	users := sqlstore.NewUserStore(db)
	groups := sqlstore.NewAccessGroupStore(db)

	user := &database.User{Username: "alice", AuthSource: "ldap", Role: "viewer"}
	if err := users.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	group := &database.AccessGroup{Name: "team-x"}
	if err := groups.Create(ctx, group); err != nil {
		t.Fatal(err)
	}
	if err := groups.AddMember(ctx, &database.AccessGroupMember{
		GroupID: group.ID, SubjectType: database.SubjectTypeLDAPGroup,
		SubjectIdentifier: "CN=Team X, OU=Teams, OU=Groups, DC=corp, DC=local",
		Source:            database.GrantSourceManual,
	}); err != nil {
		t.Fatal(err)
	}

	memberOf := []string{"CN=Team X,OU=Teams,OU=Groups,DC=corp,DC=local"}
	if err := syncAccessGroupMembership(ctx, groups, testLogger(), user, memberOf, database.SubjectTypeLDAPGroup, "ldap"); err != nil {
		t.Fatal(err)
	}
	resolved, err := groups.ListResolvedForUser(ctx, user.ID, "ldap")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || resolved[0] != group.ID {
		t.Errorf("resolved groups = %v, want the access group naming that LDAP group", resolved)
	}
}

func TestRoleGroupMatchesDNWrittenDifferently(t *testing.T) {
	memberOf := []string{"CN=Doc Editors,OU=Groups,DC=corp,DC=local"}
	role, ok := MapGroupToRole(memberOf, "", "CN=Doc Editors, OU=Groups, DC=corp, DC=local", "")
	if !ok || role != "editor" {
		t.Errorf("role = %q, %v; want editor from the configured editor group", role, ok)
	}
}
