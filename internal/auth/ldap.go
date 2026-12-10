package auth

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"strings"
	"text/template"

	"github.com/go-ldap/ldap/v3"
	"github.com/qwc/asiakirjat/internal/config"
	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/store"
)

// LDAPConn represents an LDAP connection interface for mockable testing.
type LDAPConn interface {
	Bind(username, password string) error
	Search(searchRequest *ldap.SearchRequest) (*ldap.SearchResult, error)
	Close() error
}

// LDAPDialer creates LDAP connections. This interface allows mocking in tests.
type LDAPDialer interface {
	DialURL(addr string) (LDAPConn, error)
}

// realLDAPDialer is the production implementation using go-ldap.
type realLDAPDialer struct {
	tlsConfig *tls.Config
}

func (d *realLDAPDialer) DialURL(addr string) (LDAPConn, error) {
	return ldap.DialURL(addr, ldap.DialWithTLSConfig(d.tlsConfig))
}

// DefaultLDAPDialer returns the default production LDAP dialer.
func DefaultLDAPDialer(skipVerify bool) LDAPDialer {
	return &realLDAPDialer{
		tlsConfig: &tls.Config{InsecureSkipVerify: skipVerify},
	}
}

// LDAPAuthenticator authenticates users against an LDAP directory.
type LDAPAuthenticator struct {
	config        config.LDAPConfig
	users         store.UserStore
	access        store.ProjectAccessStore
	groupMappings store.AuthGroupMappingStore
	accessGroups  store.AccessGroupStore
	globalAccess  store.GlobalAccessStore
	accessLists   store.AccessListStore
	logger        *slog.Logger
	dialer        LDAPDialer
}

// NewLDAPAuthenticator creates a new LDAP authenticator.
func NewLDAPAuthenticator(cfg config.LDAPConfig, users store.UserStore, logger *slog.Logger) *LDAPAuthenticator {
	return &LDAPAuthenticator{
		config: cfg,
		users:  users,
		logger: logger,
		dialer: DefaultLDAPDialer(cfg.SkipVerify),
	}
}

// NewLDAPAuthenticatorWithDialer creates a new LDAP authenticator with a custom dialer (for testing).
func NewLDAPAuthenticatorWithDialer(cfg config.LDAPConfig, users store.UserStore, logger *slog.Logger, dialer LDAPDialer) *LDAPAuthenticator {
	return &LDAPAuthenticator{
		config: cfg,
		users:  users,
		logger: logger,
		dialer: dialer,
	}
}

// SetStores sets the access, group mapping, and global access stores.
// This is called after authenticator creation to avoid circular dependencies.
func (a *LDAPAuthenticator) SetStores(access store.ProjectAccessStore, groupMappings store.AuthGroupMappingStore, globalAccess store.GlobalAccessStore, accessLists store.AccessListStore) {
	a.access = access
	a.groupMappings = groupMappings
	a.globalAccess = globalAccess
	a.accessLists = accessLists
}

// SetAccessGroups wires the unified access model's group store. It is separate
// from SetStores so the transitional model can be wired without disturbing
// callers of the old one; both syncs run until the old tables are retired.
func (a *LDAPAuthenticator) SetAccessGroups(groups store.AccessGroupStore) {
	a.accessGroups = groups
}

func (a *LDAPAuthenticator) Name() string {
	return "ldap"
}

// Authenticate verifies credentials against LDAP and auto-provisions users.
func (a *LDAPAuthenticator) Authenticate(ctx context.Context, username, password string) (*database.User, error) {
	if password == "" {
		return nil, fmt.Errorf("empty password")
	}

	// Connect to LDAP server
	conn, err := a.dialer.DialURL(a.config.URL)
	if err != nil {
		return nil, fmt.Errorf("connecting to LDAP: %w", err)
	}
	defer conn.Close()

	// Bind with service account to search
	if err := conn.Bind(a.config.BindDN, a.config.BindPassword); err != nil {
		return nil, fmt.Errorf("service account bind failed: %w", err)
	}

	// Build user filter
	filter, err := RenderUserFilter(a.config.UserFilter, username)
	if err != nil {
		return nil, fmt.Errorf("rendering user filter: %w", err)
	}

	// Search for the user
	searchReq := ldap.NewSearchRequest(
		a.config.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		1, // size limit
		0, // time limit
		false,
		filter,
		[]string{"dn", "uid", "mail", "memberOf"},
		nil,
	)

	result, err := conn.Search(searchReq)
	if err != nil {
		return nil, fmt.Errorf("LDAP search failed: %w", err)
	}

	if len(result.Entries) == 0 {
		return nil, fmt.Errorf("user not found in LDAP")
	}

	entry := result.Entries[0]
	userDN := entry.DN

	// Extract group membership while still bound as service account
	memberOf := entry.GetAttributeValues("memberOf")
	if a.config.RecursiveGroups {
		memberOf = a.resolveNestedGroups(conn, userDN, memberOf)
	}
	a.logger.DebugContext(ctx, "LDAP user groups", "user", username, "memberOf", memberOf)

	// Bind as the user to verify password
	if err := conn.Bind(userDN, password); err != nil {
		return nil, fmt.Errorf("invalid LDAP credentials")
	}
	role, allowed := MapGroupToRole(memberOf, a.config.AdminGroup, a.config.EditorGroup, a.config.ViewerGroup)
	if !allowed {
		a.logger.DebugContext(ctx, "LDAP user not in any allowed group", "user", username, "admin_group", a.config.AdminGroup, "editor_group", a.config.EditorGroup, "viewer_group", a.config.ViewerGroup)
		return nil, fmt.Errorf("user not in any allowed group")
	}
	a.logger.DebugContext(ctx, "LDAP role resolved", "user", username, "role", role)

	email := entry.GetAttributeValue("mail")

	// Auto-provision or update user
	user, err := a.provisionUser(ctx, username, email, role)
	if err != nil {
		return nil, fmt.Errorf("provisioning user: %w", err)
	}

	// Sync project access based on group mappings
	if a.access != nil && a.groupMappings != nil {
		if err := a.syncProjectAccess(ctx, user, memberOf); err != nil {
			a.logger.WarnContext(ctx, "syncing LDAP project access", "user", username, "error", err)
		}
	}

	// Sync global access based on group membership
	if a.globalAccess != nil {
		if err := a.syncGlobalAccess(ctx, user, memberOf); err != nil {
			a.logger.WarnContext(ctx, "syncing LDAP global access", "user", username, "error", err)
		}
	}

	// Sync named access list membership for the user's groups
	if a.accessLists != nil {
		if err := syncAccessListGrants(ctx, a.accessLists, a.logger, user, memberOf, database.SubjectTypeLDAPGroup, "ldap"); err != nil {
			a.logger.WarnContext(ctx, "syncing LDAP access lists", "user", username, "error", err)
		}
	}

	// Record access group membership for the unified model (#150, #151).
	if a.accessGroups != nil {
		if err := syncAccessGroupMembership(ctx, a.accessGroups, a.logger, user, memberOf, database.SubjectTypeLDAPGroup, "ldap"); err != nil {
			a.logger.WarnContext(ctx, "syncing LDAP access groups", "user", username, "error", err)
		}
	}

	return user, nil
}

// provisionUser creates or updates a user record for an LDAP-authenticated user.
func (a *LDAPAuthenticator) provisionUser(ctx context.Context, username, email, role string) (*database.User, error) {
	existing, err := a.users.GetByUsername(ctx, username)
	if err == nil && existing != nil {
		// A robot is a service account, never a login identity. Adopting one
		// here would hand this person the robot's grants, and hand whoever
		// holds the robot's token this person's access — the two directions of
		// the same collision (#155).
		if existing.IsRobot {
			return nil, fmt.Errorf("username %q belongs to a robot account", username)
		}
		// Only update email if changed; preserve manually-assigned role
		if existing.Email != email {
			existing.Email = email
			if err := a.users.Update(ctx, existing); err != nil {
				a.logger.WarnContext(ctx, "updating LDAP user", "user", username, "error", err)
			}
		}
		return existing, nil
	}

	// Create new user
	user := &database.User{
		Username:   username,
		Email:      email,
		AuthSource: "ldap",
		Role:       role,
	}
	if err := a.users.Create(ctx, user); err != nil {
		return nil, fmt.Errorf("creating LDAP user: %w", err)
	}

	a.logger.InfoContext(ctx, "auto-provisioned LDAP user", "user", username, "role", role)
	return user, nil
}

// syncProjectAccess synchronizes project access for a user based on their LDAP group membership.
// It grants access for groups the user is a member of and revokes access for groups they're no longer in.
func (a *LDAPAuthenticator) syncProjectAccess(ctx context.Context, user *database.User, memberOf []string) error {
	// Get all LDAP group mappings from the database
	mappings, err := a.groupMappings.ListBySource(ctx, "ldap")
	if err != nil {
		return fmt.Errorf("listing LDAP group mappings: %w", err)
	}

	if len(mappings) == 0 {
		a.logger.DebugContext(ctx, "no LDAP group mappings configured, skipping project access sync", "user", user.Username)
		return nil
	}

	a.logger.DebugContext(ctx, "syncing LDAP project access", "user", user.Username, "mappings_count", len(mappings), "user_groups", memberOf)

	// Build a set of user's groups for fast lookup (case-insensitive)
	userGroups := make(map[string]bool)
	for _, g := range memberOf {
		userGroups[ldapDNKey(g)] = true
	}

	// Track which projects the user should have access to via LDAP
	grantedProjects := make(map[int64]string) // project_id -> highest role

	for _, mapping := range mappings {
		matched := userGroups[ldapDNKey(mapping.GroupIdentifier)]
		a.logger.DebugContext(ctx, "LDAP group mapping check", "user", user.Username, "group", mapping.GroupIdentifier, "project_id", mapping.ProjectID, "role", mapping.Role, "matched", matched)
		if matched {
			currentRole := grantedProjects[mapping.ProjectID]
			if roleHigher(mapping.Role, currentRole) {
				grantedProjects[mapping.ProjectID] = mapping.Role
			}
		}
	}

	// Get existing LDAP-sourced access for this user
	existingAccess, err := a.access.ListByUserAndSource(ctx, user.ID, "ldap")
	if err != nil {
		return fmt.Errorf("listing existing LDAP access: %w", err)
	}

	existingProjects := make(map[int64]string)
	for _, access := range existingAccess {
		existingProjects[access.ProjectID] = access.Role
	}

	// Grant new or update existing access
	for projectID, role := range grantedProjects {
		if existingRole, exists := existingProjects[projectID]; !exists || existingRole != role {
			a.logger.DebugContext(ctx, "granting LDAP project access", "user", user.Username, "project_id", projectID, "role", role)
			access := &database.ProjectAccess{
				ProjectID: projectID,
				UserID:    user.ID,
				Role:      role,
				Source:    "ldap",
			}
			if err := a.access.Grant(ctx, access); err != nil {
				a.logger.WarnContext(ctx, "granting LDAP project access", "project_id", projectID, "error", err)
			}
		}
	}

	// Revoke access for projects no longer granted by LDAP
	for projectID := range existingProjects {
		if _, shouldHave := grantedProjects[projectID]; !shouldHave {
			a.logger.DebugContext(ctx, "revoking LDAP project access", "user", user.Username, "project_id", projectID)
			if err := a.access.RevokeBySource(ctx, projectID, user.ID, "ldap"); err != nil {
				a.logger.WarnContext(ctx, "revoking LDAP project access", "project_id", projectID, "error", err)
			}
		}
	}

	a.logger.DebugContext(ctx, "LDAP project access sync complete", "user", user.Username, "granted_projects", len(grantedProjects))
	return nil
}

// syncGlobalAccess resolves the user's LDAP group membership against global access rules
// and upserts or deletes the user's global access grant accordingly.
func (a *LDAPAuthenticator) syncGlobalAccess(ctx context.Context, user *database.User, memberOf []string) error {
	rules, err := a.globalAccess.ListRules(ctx)
	if err != nil {
		return fmt.Errorf("listing global access rules: %w", err)
	}

	a.logger.DebugContext(ctx, "syncing LDAP global access", "user", user.Username, "rules_count", len(rules), "user_groups", memberOf)

	// Build a set of user's groups for fast lookup (case-insensitive)
	userGroups := make(map[string]bool)
	for _, g := range memberOf {
		userGroups[ldapDNKey(g)] = true
	}

	// Find the highest role from matching LDAP group rules
	var bestRole string
	for _, rule := range rules {
		if rule.SubjectType != "ldap_group" {
			continue
		}
		matched := userGroups[ldapDNKey(rule.SubjectIdentifier)]
		a.logger.DebugContext(ctx, "global access rule check", "user", user.Username, "rule_subject", rule.SubjectIdentifier, "rule_role", rule.Role, "matched", matched)
		if matched {
			if roleHigher(rule.Role, bestRole) {
				bestRole = rule.Role
			}
		}
	}

	if bestRole != "" {
		a.logger.DebugContext(ctx, "granting global access", "user", user.Username, "role", bestRole, "source", "ldap")
		grant := &database.GlobalAccessGrant{
			UserID: user.ID,
			Role:   bestRole,
			Source: "ldap",
		}
		if err := a.globalAccess.UpsertGrant(ctx, grant); err != nil {
			return fmt.Errorf("upserting global access grant: %w", err)
		}
	} else {
		a.logger.DebugContext(ctx, "no matching global access rules, removing LDAP grants", "user", user.Username)
		if err := a.globalAccess.DeleteGrantsBySource(ctx, user.ID, "ldap"); err != nil {
			return fmt.Errorf("deleting global access grants: %w", err)
		}
	}

	return nil
}

// roleHigher returns true if role a is higher priority than role b
func roleHigher(a, b string) bool {
	priority := map[string]int{"admin": 3, "editor": 2, "viewer": 1, "": 0}
	return priority[a] > priority[b]
}

// groupCN extracts the CN value from a distinguished name.
// Returns empty string if the DN cannot be parsed or has no CN attribute.
func groupCN(dn string) string {
	parsed, err := ldap.ParseDN(dn)
	if err != nil || len(parsed.RDNs) == 0 {
		return ""
	}
	for _, attr := range parsed.RDNs[0].Attributes {
		if strings.EqualFold(attr.Type, "CN") {
			return attr.Value
		}
	}
	return ""
}

// maxGroupLookups bounds the memberOf walk. It was 50, shared by the whole
// walk, and the walk looks up a user's direct groups first: a user in more
// than 50 groups, ordinary in a corporate directory, never had the rest
// expanded, so a team group listed late never reached its department group
// (#167). It is a guard against a runaway walk, not a tuning knob, and hitting
// it is logged.
const maxGroupLookups = 1000

// resolveTransitiveGroups walks up the memberOf chain for each group to build
// the full transitive set of group memberships. Only groups whose CN starts with
// groupPrefix (case-insensitive) are recursed into; if groupPrefix is empty, all
// groups are followed. Groups outside the prefix still appear in results but
// their own parent groups are not expanded. Capped at maxGroupLookups lookups.
func resolveTransitiveGroups(conn LDAPConn, directGroups []string, groupPrefix string, logger *slog.Logger) []string {
	visited := make(map[string]bool)
	queue := make([]string, 0, len(directGroups))

	for _, g := range directGroups {
		key := ldapDNKey(g)
		if !visited[key] {
			visited[key] = true
			queue = append(queue, g)
		}
	}

	iterations := 0
	i := 0
	for ; i < len(queue) && iterations < maxGroupLookups; i++ {
		groupDN := queue[i]

		// Only recurse into groups whose CN matches the prefix
		if groupPrefix != "" {
			cn := groupCN(groupDN)
			if !strings.HasPrefix(strings.ToLower(cn), strings.ToLower(groupPrefix)) {
				continue
			}
		}

		iterations++
		searchReq := ldap.NewSearchRequest(
			groupDN,
			ldap.ScopeBaseObject,
			ldap.NeverDerefAliases,
			1, // size limit
			0, // time limit
			false,
			"(objectClass=*)",
			[]string{"memberOf"},
			nil,
		)

		result, err := conn.Search(searchReq)
		if err != nil {
			// Not Debug: a group outside the service account's reach (another
			// domain answering with a referral, an ACL) silently cut its
			// parents out of the user's groups.
			logger.Warn("LDAP group lookup failed, its parent groups are not resolved", "group_dn", groupDN, "error", err)
			continue
		}

		if len(result.Entries) == 0 {
			continue
		}

		for _, parent := range result.Entries[0].GetAttributeValues("memberOf") {
			key := ldapDNKey(parent)
			if !visited[key] {
				visited[key] = true
				queue = append(queue, parent)
			}
		}
	}

	if i < len(queue) {
		logger.Warn("LDAP group lookup limit reached, some groups' parents are not resolved",
			"limit", maxGroupLookups, "unexpanded_groups", len(queue)-i)
	}
	return queue
}

// RenderUserFilter applies the username to the LDAP user filter template.
// The template uses {{.Username}} as a placeholder.
func RenderUserFilter(filterTemplate, username string) (string, error) {
	tmpl, err := template.New("filter").Parse(filterTemplate)
	if err != nil {
		return "", fmt.Errorf("parsing filter template: %w", err)
	}

	var buf strings.Builder
	data := struct{ Username string }{Username: ldap.EscapeFilter(username)}
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("executing filter template: %w", err)
	}

	return buf.String(), nil
}

// MapGroupToRole determines a user's role based on LDAP group membership.
// Returns the role and whether the user is allowed.
// If viewerGroup is set, the user must be in at least one of the configured groups.
// If viewerGroup is empty, any user is allowed and defaults to "viewer" (backward compatible).
func MapGroupToRole(memberOf []string, adminGroup, editorGroup, viewerGroup string) (string, bool) {
	// Check for admin group first (highest priority)
	for _, group := range memberOf {
		if adminGroup != "" && ldapDNKey(group) == ldapDNKey(adminGroup) {
			return "admin", true
		}
	}
	// Check for editor group
	for _, group := range memberOf {
		if editorGroup != "" && ldapDNKey(group) == ldapDNKey(editorGroup) {
			return "editor", true
		}
	}
	// Check for viewer group
	for _, group := range memberOf {
		if viewerGroup != "" && ldapDNKey(group) == ldapDNKey(viewerGroup) {
			return "viewer", true
		}
	}

	// If viewerGroup is set, user must be in one of the groups to be allowed
	if viewerGroup != "" {
		return "", false
	}

	// Backward compatible: if no viewerGroup configured, allow everyone as viewer
	return "viewer", true
}

// ValidateLDAPConfig checks that required LDAP config fields are set.
func ValidateLDAPConfig(cfg config.LDAPConfig) error {
	if cfg.URL == "" {
		return fmt.Errorf("LDAP URL is required")
	}
	if cfg.BindDN == "" {
		return fmt.Errorf("LDAP bind DN is required")
	}
	if cfg.BaseDN == "" {
		return fmt.Errorf("LDAP base DN is required")
	}
	if cfg.UserFilter == "" {
		return fmt.Errorf("LDAP user filter is required")
	}
	switch cfg.RecursiveGroupsMode {
	case "", RecursiveGroupsWalk, RecursiveGroupsAD:
	default:
		return fmt.Errorf("LDAP recursive_groups_mode must be %q or %q, not %q",
			RecursiveGroupsWalk, RecursiveGroupsAD, cfg.RecursiveGroupsMode)
	}
	return nil
}
