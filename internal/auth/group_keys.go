package auth

import (
	"strings"

	"github.com/go-ldap/ldap/v3"

	"github.com/qwc/asiakirjat/internal/database"
)

// ldapDNKey is the form two LDAP DNs are compared in: equal keys name the
// same entry. Comparing the DN strings case-insensitively, as every match
// did, treats one group as two whenever it is written in two ways (#167):
// with spaces after the commas ("CN=a, OU=b", as several admin tools show
// DNs), or with a character hex-escaped in one ("M\C3\BCller") and raw in
// the other ("Müller"). Parsing decodes both and go-ldap renders the result
// in one normalized form; DN matching is case-insensitive in practice.
//
// A string that does not parse as a DN falls back to the old comparison,
// so nothing that matched before stops matching.
func ldapDNKey(dn string) string {
	parsed, err := ldap.ParseDN(dn)
	if err != nil || len(parsed.RDNs) == 0 {
		return strings.ToLower(strings.TrimSpace(dn))
	}
	return strings.ToLower(parsed.String())
}

// subjectKey is the form a provider group is compared in: a DN for LDAP
// groups, and plain case-insensitive text for OAuth2 group names, which are
// not DNs.
func subjectKey(subjectType, identifier string) string {
	if subjectType == database.SubjectTypeLDAPGroup {
		return ldapDNKey(identifier)
	}
	return strings.ToLower(identifier)
}
