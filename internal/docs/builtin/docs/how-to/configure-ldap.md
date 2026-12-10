# Configure LDAP Authentication

This guide shows you how to configure LDAP/Active Directory authentication.

## Overview

LDAP authentication allows users to log in with their corporate directory credentials. Asiakirjat supports:

- LDAP and LDAPS (TLS)
- Active Directory
- OpenLDAP
- Other LDAP-compatible directories

## Basic Configuration

Add the following to your `config.yaml`:

```yaml
auth:
  ldap:
    enabled: true
    url: "ldap://ldap.example.com:389"
    bind_dn: "cn=service,dc=example,dc=com"
    bind_password: "service-password"
    base_dn: "ou=users,dc=example,dc=com"
    user_filter: "(uid={{.Username}})"
```

## Configuration Options

| Option | Description |
|--------|-------------|
| `enabled` | Set to `true` to enable LDAP |
| `url` | LDAP server URL. Use `ldaps://` for TLS |
| `skip_verify` | Skip TLS certificate verification (for testing only) |
| `bind_dn` | Service account DN for searching users |
| `bind_password` | Service account password |
| `base_dn` | Base DN for user searches |
| `user_filter` | LDAP filter to find users. `{{.Username}}` is replaced with the login username |
| `admin_group` | LDAP group DN — members get admin role |
| `editor_group` | LDAP group DN — members get editor role |
| `viewer_group` | LDAP group DN — members get viewer role |

## Active Directory Example

```yaml
auth:
  ldap:
    enabled: true
    url: "ldaps://ad.corp.example.com:636"
    bind_dn: "CN=AsiakirjatSvc,OU=Service Accounts,DC=corp,DC=example,DC=com"
    bind_password: "secure-password"
    base_dn: "OU=Users,DC=corp,DC=example,DC=com"
    user_filter: "(sAMAccountName={{.Username}})"
```

## TLS Configuration

For secure connections, use `ldaps://` in the URL. To skip certificate verification (for testing only):

```yaml
auth:
  ldap:
    url: "ldaps://ldap.example.com:636"
    skip_verify: false        # Set true only for testing
```

## Recursive Group Resolution

By default, Asiakirjat only checks a user's direct LDAP group memberships. If your directory uses nested groups (e.g., a user is in `team-a` and `team-a` is a member of `editors`), enable recursive group resolution to walk up the `memberOf` chain:

```yaml
auth:
  ldap:
    recursive_groups: true
    editor_group: "cn=editors,ou=groups,dc=example,dc=com"
```

With this configuration, a user who is a direct member of `cn=team-a,ou=groups,dc=example,dc=com` will also match `editor_group` if `team-a` is itself a member of `cn=editors,ou=groups,dc=example,dc=com`.

Recursive resolution is performed while bound as the service account, before the user's password is verified. It takes one LDAP lookup per group and is capped at 1000 lookups per login to prevent runaway traversals. Reaching the cap, or a group lookup that fails (for example a group in another domain, or one the service account may not read), is logged as a warning, because the parents of those groups are then missing from the user's groups.

### Limiting Recursion with Group Prefix

In large directories you may want to limit which groups are recursed into. The `group_prefix` option restricts recursion to groups whose CN (common name) starts with the given prefix (case-insensitive). Groups outside the prefix still appear in the user's group list but their own parent groups are not expanded:

```yaml
auth:
  ldap:
    recursive_groups: true
    group_prefix: "team-"
```

With this configuration, only groups like `cn=team-a,...`, `cn=team-frontend,...` are recursed into. Groups such as `cn=external-admins,...` or `cn=distribution-list,...` are kept in the user's membership set but their parents are not followed. This avoids unnecessary lookups against unrelated groups.

### Active Directory: Resolving Nesting in One Query

On Active Directory, let the directory resolve the nesting itself:

```yaml
auth:
  ldap:
    recursive_groups: true
    recursive_groups_mode: ad
```

Asiakirjat then asks for every group the user is a member of, at any depth, in a single paged query, using Active Directory's `LDAP_MATCHING_RULE_IN_CHAIN` (`member:1.2.840.113556.1.4.1941:=`). Compared with the walk, there is no lookup limit, `group_prefix` is not needed (and not used), and a group the walk could not read cannot hide its parents.

The query searches the user's domain, the `DC=` part of their DN, because Active Directory keeps groups in any OU. To search somewhere narrower, set `group_base_dn`, for example `OU=Groups,DC=corp,DC=example`. Groups outside it are then not found.

If the query fails, for example because the directory is not Active Directory, a warning is logged and the walk is used instead, so the setting never costs a user their access.

### How Groups Are Compared

Group DNs in the configuration, in group mappings, and in access groups are compared as DNs, not as text. `CN=Team A, OU=Groups, DC=corp, DC=example`, as some admin tools show it, matches the `CN=Team A,OU=Groups,DC=corp,DC=example` the server reports, and so do differences in letter case or in how a character such as `ü` is escaped.

## Role Assignment via Groups

Assign global roles based on LDAP group membership:

```yaml
auth:
  ldap:
    admin_group: "cn=admins,ou=groups,dc=example,dc=com"
    editor_group: "cn=editors,ou=groups,dc=example,dc=com"
    viewer_group: "cn=readers,ou=groups,dc=example,dc=com"
```

Members of `admin_group` are granted the admin role, `editor_group` the editor role, and `viewer_group` the viewer role.

## Project-Level Access via Groups

Grant project-specific access based on LDAP group membership:

```yaml
auth:
  ldap:
    project_groups:
      - group: "docs-team"
        project: "internal-docs"
        role: "editor"
      - group: "engineering"
        project: "api-docs"
        role: "viewer"
```

You can also manage group mappings in the Admin UI under **Group Mappings**.

## Testing

1. Restart Asiakirjat after config changes
2. Try logging in with an LDAP user
3. Check logs for authentication errors:

```bash
./asiakirjat -config config.yaml 2>&1 | grep -i ldap
```

## Troubleshooting

**"Invalid credentials"**
- Verify bind_dn and bind_password are correct
- Check that the user exists in user_base_dn

**"User not found"**
- Check user_filter syntax
- Verify user_base_dn is correct
- Test with `ldapsearch` command

**TLS errors**
- Ensure CA certificate is valid
- Try `skip_verify: true` temporarily to diagnose

## Environment Variables

All LDAP settings can be overridden with environment variables:

```bash
ASIAKIRJAT_LDAP_ENABLED=true
ASIAKIRJAT_LDAP_URL=ldaps://ldap.example.com:636
ASIAKIRJAT_LDAP_BIND_DN=cn=service,dc=example,dc=com
ASIAKIRJAT_LDAP_BIND_PASSWORD=secret
ASIAKIRJAT_LDAP_BASE_DN=ou=users,dc=example,dc=com
ASIAKIRJAT_LDAP_SKIP_VERIFY=false
ASIAKIRJAT_LDAP_RECURSIVE_GROUPS=true
ASIAKIRJAT_LDAP_GROUP_PREFIX="team-"
```
