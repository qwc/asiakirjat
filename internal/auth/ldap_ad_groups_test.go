package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-ldap/ldap/v3"

	"github.com/qwc/asiakirjat/internal/config"
)

const (
	adUserDN = `CN=Doe\, John (IT),OU=Staff,OU=Users,DC=corp,DC=local`
	adTeam   = "CN=team-x,OU=Teams,OU=Groups,DC=corp,DC=local"
	adDept   = "CN=dept-y,OU=Departments,OU=Groups,DC=corp,DC=local"
)

func adConfig() config.LDAPConfig {
	return config.LDAPConfig{
		URL: "ldap://dc:389", BindDN: "CN=svc,DC=corp,DC=local", BindPassword: "svc",
		BaseDN: "OU=Users,DC=corp,DC=local", UserFilter: "(sAMAccountName={{.Username}})",
		EditorGroup: adDept, ViewerGroup: adTeam,
		RecursiveGroups: true, RecursiveGroupsMode: RecursiveGroupsAD,
	}
}

// adConn answers the user search, and the in-chain query in two pages, the
// way Active Directory does. inChain is called for the in-chain query.
func adConn(t *testing.T, inChain func(req *ldap.SearchRequest) (*ldap.SearchResult, error), walked *int) *mockLDAPConn {
	return &mockLDAPConn{
		searchFunc: func(req *ldap.SearchRequest) (*ldap.SearchResult, error) {
			switch {
			case strings.Contains(req.Filter, ldapMatchingRuleInChain):
				return inChain(req)
			case req.Scope == ldap.ScopeBaseObject:
				*walked++
				if strings.EqualFold(req.BaseDN, adTeam) {
					return &ldap.SearchResult{Entries: []*ldap.Entry{
						ldap.NewEntry(adTeam, map[string][]string{"memberOf": {adDept}}),
					}}, nil
				}
				return &ldap.SearchResult{Entries: []*ldap.Entry{ldap.NewEntry(req.BaseDN, nil)}}, nil
			default:
				return &ldap.SearchResult{Entries: []*ldap.Entry{
					createTestEntry(adUserDN, "jdoe", "jdoe@corp.local", []string{adTeam}),
				}}, nil
			}
		},
	}
}

func TestADModeResolvesNestedGroupsInOneQuery(t *testing.T) {
	userStore, _, _, _ := setupLDAPTest(t)
	walked, pages := 0, 0
	conn := adConn(t, func(req *ldap.SearchRequest) (*ldap.SearchResult, error) {
		pages++
		if req.BaseDN != "DC=corp,DC=local" && !strings.EqualFold(req.BaseDN, "dc=corp,dc=local") {
			t.Errorf("in-chain query searched %q, want the user's domain", req.BaseDN)
		}
		// The user DN carries a comma and parentheses; they must be escaped
		// or the filter would not parse.
		if _, err := ldap.CompileFilter(req.Filter); err != nil {
			t.Errorf("in-chain filter does not parse: %v (%s)", err, req.Filter)
		}
		paging, _ := ldap.FindControl(req.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging)
		if paging == nil {
			t.Fatal("in-chain query is not paged")
		}
		if len(paging.Cookie) == 0 { // first page
			next := ldap.NewControlPaging(0)
			next.SetCookie([]byte("page-2"))
			return &ldap.SearchResult{Entries: []*ldap.Entry{ldap.NewEntry(adTeam, nil)}, Controls: []ldap.Control{next}}, nil
		}
		return &ldap.SearchResult{Entries: []*ldap.Entry{ldap.NewEntry(adDept, nil)}}, nil
	}, &walked)

	a := NewLDAPAuthenticatorWithDialer(adConfig(), userStore, testLogger(), &mockLDAPDialer{conn: conn})
	user, err := a.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if user.Role != "editor" {
		t.Errorf("role = %q, want editor through the department group on the second page", user.Role)
	}
	if pages != 2 {
		t.Errorf("in-chain query fetched %d pages, want 2", pages)
	}
	if walked != 0 {
		t.Errorf("AD mode also walked memberOf (%d lookups)", walked)
	}
}

// A directory that is not Active Directory, or a query that fails, still
// resolves nested groups the old way.
func TestADModeFallsBackToTheWalk(t *testing.T) {
	userStore, _, _, _ := setupLDAPTest(t)
	walked := 0
	conn := adConn(t, func(*ldap.SearchRequest) (*ldap.SearchResult, error) {
		return nil, errors.New("LDAP Result Code 53 \"Unwilling To Perform\"")
	}, &walked)

	a := NewLDAPAuthenticatorWithDialer(adConfig(), userStore, testLogger(), &mockLDAPDialer{conn: conn})
	user, err := a.Authenticate(context.Background(), "jdoe", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if user.Role != "editor" {
		t.Errorf("role = %q, want editor through the walk", user.Role)
	}
	if walked == 0 {
		t.Error("failed in-chain query did not fall back to the walk")
	}
}

func TestDomainRoot(t *testing.T) {
	cases := map[string]string{
		adUserDN:                                "dc=corp,dc=local",
		"uid=alice,ou=people,dc=example,dc=com": "dc=example,dc=com",
		"cn=alice,o=Example":                    "fallback",
		"not a dn":                              "fallback",
	}
	for dn, want := range cases {
		if got := domainRoot(dn, "fallback"); !strings.EqualFold(got, want) {
			t.Errorf("domainRoot(%q) = %q, want %q", dn, got, want)
		}
	}
}

func TestValidateRecursiveGroupsMode(t *testing.T) {
	cfg := adConfig()
	for _, mode := range []string{"", RecursiveGroupsWalk, RecursiveGroupsAD} {
		cfg.RecursiveGroupsMode = mode
		if err := ValidateLDAPConfig(cfg); err != nil {
			t.Errorf("mode %q refused: %v", mode, err)
		}
	}
	cfg.RecursiveGroupsMode = "AD-chain"
	if err := ValidateLDAPConfig(cfg); err == nil {
		t.Error("an unknown mode was accepted")
	}
}
