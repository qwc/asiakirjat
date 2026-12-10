package auth

import (
	"fmt"
	"strings"

	"github.com/go-ldap/ldap/v3"
)

// Values of recursive_groups_mode.
const (
	RecursiveGroupsWalk = "walk"
	RecursiveGroupsAD   = "ad"
)

// ldapMatchingRuleInChain is Active Directory's LDAP_MATCHING_RULE_IN_CHAIN:
// "member:<rule>:=<dn>" matches every group the DN is in, directly or through
// any depth of nesting, evaluated by the directory itself.
const ldapMatchingRuleInChain = "1.2.840.113556.1.4.1941"

// adGroupsPageSize stays under Active Directory's default MaxPageSize (1000).
const adGroupsPageSize = 500

// resolveNestedGroups returns the user's groups including the ones they are
// in through nesting, by the configured mode.
//
// The "ad" mode answers in one paged query, with no lookup limit, no
// group_prefix, and no lookups of single groups that can fail on their own.
// If the query fails, for example because the directory is not Active
// Directory, it falls back to the walk, so a wrong setting costs speed and
// not access.
func (a *LDAPAuthenticator) resolveNestedGroups(conn LDAPConn, userDN string, memberOf []string) []string {
	if a.config.RecursiveGroupsMode == RecursiveGroupsAD {
		base := a.config.GroupBaseDN
		if base == "" {
			base = domainRoot(userDN, a.config.BaseDN)
		}
		groups, err := resolveADNestedGroups(conn, userDN, base)
		if err == nil {
			return unionDNs(memberOf, groups)
		}
		a.logger.Warn("Active Directory nested group query failed, falling back to the memberOf walk",
			"user_dn", userDN, "group_base_dn", base, "error", err)
	}
	return resolveTransitiveGroups(conn, memberOf, a.config.GroupPrefix, a.logger)
}

// resolveADNestedGroups asks Active Directory for every group under baseDN
// that userDN is a member of, at any depth.
func resolveADNestedGroups(conn LDAPConn, userDN, baseDN string) ([]string, error) {
	filter := fmt.Sprintf("(&(objectClass=group)(member:%s:=%s))", ldapMatchingRuleInChain, ldap.EscapeFilter(userDN))
	paging := ldap.NewControlPaging(adGroupsPageSize)

	var groups []string
	for {
		req := ldap.NewSearchRequest(
			baseDN,
			ldap.ScopeWholeSubtree,
			ldap.NeverDerefAliases,
			0, // no size limit: paging bounds each response
			0,
			false,
			filter,
			[]string{"1.1"}, // no attributes: the entry DN is the answer
			[]ldap.Control{paging},
		)
		result, err := conn.Search(req)
		if err != nil {
			return nil, err
		}
		for _, e := range result.Entries {
			groups = append(groups, e.DN)
		}
		next, ok := ldap.FindControl(result.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging)
		if !ok || len(next.Cookie) == 0 {
			return groups, nil
		}
		paging.SetCookie(next.Cookie)
	}
}

// domainRoot is the DC= suffix of dn ("DC=corp,DC=local"), where Active
// Directory keeps a domain's groups whichever OU they are in. fallback is
// used when dn has none.
func domainRoot(dn, fallback string) string {
	parsed, err := ldap.ParseDN(dn)
	if err != nil {
		return fallback
	}
	start := len(parsed.RDNs)
	for start > 0 {
		rdn := parsed.RDNs[start-1]
		if len(rdn.Attributes) != 1 || !strings.EqualFold(rdn.Attributes[0].Type, "DC") {
			break
		}
		start--
	}
	if start == len(parsed.RDNs) {
		return fallback
	}
	parts := make([]string, 0, len(parsed.RDNs)-start)
	for _, rdn := range parsed.RDNs[start:] {
		parts = append(parts, rdn.String())
	}
	return strings.Join(parts, ",")
}

// unionDNs joins two lists of group DNs, keeping the first spelling of each.
func unionDNs(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, dn := range list {
			if key := ldapDNKey(dn); !seen[key] {
				seen[key] = true
				out = append(out, dn)
			}
		}
	}
	return out
}
