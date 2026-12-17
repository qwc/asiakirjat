# Management API

The management API administers an instance as code: tools such as Terraform create and change organizations, projects, access groups and grants through it instead of through the web UI. Everything lives under `/api/manage/`.

Uploads, versions and pins are not part of it. They change at runtime, through CI, and do not belong in a tool's state.

## Authentication

The management API takes a bearer token only, never a browser session:

```
Authorization: Bearer YOUR_API_TOKEN
```

The token must:

- belong to a robot that is an **instance administrator**
- carry the **manage** scope
- not be limited to one project

There are two ways to get one:

- **From the environment.** Set `ASIAKIRJAT_MANAGEMENT_TOKEN` to a generated value of at least 32 characters, e.g. from `openssl rand -hex 32`. On startup it becomes a manage token of a robot called `management-api`. Changing the variable rotates the token, and unsetting it revokes it. This needs nobody to sign in, so a new instance can be set up entirely as code. See [Configuration](configuration.md#management-token).
- **In the web UI.** Go to **Admin > Robot Users**, create a robot with **Instance administrator** ticked, open its card and generate a token with **Manage** ticked. See [API Tokens](../how-to/api-tokens.md).

| Response | Meaning |
|---|---|
| `401` | No token, or one that does not authenticate |
| `403` | The token lacks the manage scope, is limited to a project, or its robot is not an instance administrator |

The manage scope does not stand in for the others: a token that should also read or upload needs those scopes too.

## Conventions

- **Numeric IDs.** Objects are addressed by ID in the path, never by slug or name, so a rename does not lose track of what is managed. Use the list endpoints with a lookup parameter to find an existing object's ID, e.g. to import it.
- **PUT replaces.** Every settable field is written. A field left out is cleared, not kept.
- **Strict bodies.** An unknown field is a `400`, so a misspelt field name fails instead of being ignored.
- **Errors** are JSON: `{"error": "message"}`.

## Managed objects

Everything written through this API records what manages it in `managed_by`. A request may set it, e.g. `"managed_by": "terraform"`; without it the value is `api`. It must be 1-64 lowercase letters, digits, dots, dashes or underscores.

To hand an object back to the web UI without changing anything else, send `DELETE` to its `/managed` path.

Grants and group members have no `managed_by`. They already record who owns them in `source`: `manual` for the web UI, `config` for `config.yaml`, and `api` for this API.

In the web UI, managed objects are read-only:

- Organizations, projects and access groups show a **managed by** badge. Their settings cannot be saved, and they cannot be deleted. The page says to contact the administrator.
- Grants and members this API owns are marked **managed** and cannot be revoked or removed. A grant made in the UI cannot replace one of them either.
- Everything else stays editable alongside: a grant added in the UI on a managed project, a member added to a managed group, a project's versions and its CI tokens.

To change a managed object from the web UI again, hand it back first.

## Organizations

| Method | Path | |
|---|---|---|
| `GET` | `/api/manage/orgs` | List all; `?slug=` finds one |
| `POST` | `/api/manage/orgs` | Create |
| `GET` | `/api/manage/orgs/{id}` | Read |
| `PUT` | `/api/manage/orgs/{id}` | Replace |
| `DELETE` | `/api/manage/orgs/{id}` | Delete |
| `DELETE` | `/api/manage/orgs/{id}/managed` | Hand back to the web UI |

An organization:

```json
{
  "id": 4,
  "slug": "platform",
  "name": "Platform Team",
  "description": "",
  "retention_days": 30,
  "version_keep_pattern": "^v\\d+\\.\\d+\\.\\d+$",
  "managed_by": "terraform"
}
```

| Field | |
|---|---|
| `slug` | Set on create, derived from the name if omitted. Cannot change afterwards: `config.yaml` refers to organizations by slug. |
| `name` | Required. |
| `retention_days` | Default retention for the organization's projects. `null` inherits the instance default, `0` keeps everything. See [Version Retention](../how-to/version-retention.md). |
| `version_keep_pattern` | Default keep pattern for its projects; `null` or empty inherits. |

Creating a slug that already exists is a `409`: import the existing organization instead. Deleting one that still holds projects, or the default organization, is a `409` too.

```bash
curl -X POST https://docs.example.com/api/manage/orgs \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name": "Platform Team", "slug": "platform", "retention_days": 30, "managed_by": "terraform"}'
```

## Projects

| Method | Path | |
|---|---|---|
| `GET` | `/api/manage/projects` | List all; `?slug=` finds one |
| `POST` | `/api/manage/projects` | Create |
| `GET` | `/api/manage/projects/{id}` | Read |
| `PUT` | `/api/manage/projects/{id}` | Replace; a changed slug renames |
| `DELETE` | `/api/manage/projects/{id}` | Delete; `?force=true` if it holds versions |
| `DELETE` | `/api/manage/projects/{id}/managed` | Hand back to the web UI |

A project:

```json
{
  "id": 12,
  "slug": "handbook",
  "name": "Handbook",
  "description": "",
  "org_id": 4,
  "exposure": "authenticated",
  "retention_days": null,
  "version_keep_pattern": null,
  "version_immutable_pattern": "^v\\d+\\.\\d+\\.\\d+$",
  "managed_by": "terraform",
  "version_count": 7
}
```

| Field | |
|---|---|
| `slug` | Required. Changing it renames the project: its documentation moves, and old links stop working, as with a rename in the web UI. |
| `name` | Defaults to the slug. |
| `org_id` | The organization it belongs to; `null` puts it in the default organization. |
| `exposure` | `public`, `authenticated` or `granted` (the default). Who else may see it is decided by [grants](../how-to/manage-access.md). |
| `retention_days`, `version_keep_pattern` | `null` inherits from the organization, then the instance. See [Version Retention](../how-to/version-retention.md). |
| `version_immutable_pattern` | Versions matching it cannot be overwritten; `null` inherits the instance setting. |
| `version_count` | Read-only. |

Versions, uploads and pinned versions are not part of a project here: they change through CI and the web UI.

A project created through this API gets no implicit grant for the robot that created it. Declare its access with grants.

**Deleting** a project that still holds versions is refused with `409` unless the request adds `?force=true`; it then removes the project's documentation as well. This keeps a change to a configuration, such as a renamed resource, from deleting documentation by accident.

```bash
curl -X POST https://docs.example.com/api/manage/projects \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"slug": "handbook", "name": "Handbook", "org_id": 4, "exposure": "authenticated", "managed_by": "terraform"}'
```

## Access groups

| Method | Path | |
|---|---|---|
| `GET` | `/api/manage/groups` | List all; `?name=` finds one |
| `POST` | `/api/manage/groups` | Create |
| `GET` | `/api/manage/groups/{id}` | Read |
| `PUT` | `/api/manage/groups/{id}` | Replace |
| `DELETE` | `/api/manage/groups/{id}` | Delete; `?force=true` if it still grants access |
| `DELETE` | `/api/manage/groups/{id}/managed` | Hand back to the web UI |

An access group:

```json
{
  "id": 3,
  "name": "Writers",
  "description": "Documentation team",
  "members": [
    {"type": "ldap_group", "identifier": "cn=writers,ou=groups,dc=example,dc=com"},
    {"type": "user", "identifier": "alice"}
  ],
  "other_members": [
    {"type": "user", "identifier": "bob", "source": "manual"}
  ],
  "grant_count": 2,
  "managed_by": "terraform"
}
```

| Field | |
|---|---|
| `name` | Required and unique. `config.yaml` refers to groups by name, so renaming one it names makes the next startup create a new group under the old name. |
| `members` | The members this API declares. Each has a `type` (`user`, `ldap_group` or `oauth2_group`) and an `identifier`: a username, an LDAP group DN, or an OAuth2 group name. See [Access Groups](../how-to/manage-access.md). |
| `other_members` | Read-only. Members added in the web UI (`manual`) or by `config.yaml` (`config`). |
| `grant_count` | Read-only. How many organizations and projects the group has access to. |

The API owns only the members it wrote. A replace adds and removes those, and leaves `other_members` alone, so people added in the web UI keep their place. Declaring a member that was added in the web UI takes it over: it moves to `members`, and leaving it out of a later replace removes it. Declaring one that `config.yaml` adds is refused with `409`; remove it from `config.yaml` first.

Handing a group back to the web UI turns its `members` into ordinary members the UI can remove.

**Deleting** a group removes its grants with it. A group that still grants access is refused with `409` unless the request adds `?force=true`, since those grants may not be the caller's.

```bash
curl -X POST https://docs.example.com/api/manage/groups \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"name": "Writers", "members": [{"type": "user", "identifier": "alice"}], "managed_by": "terraform"}'
```

## Grants

| Method | Path | |
|---|---|---|
| `GET` | `/api/manage/grants` | List all; `?group_id=`, `?user=`, `?org_id=` and `?project_id=` narrow it |
| `POST` | `/api/manage/grants` | Create |
| `GET` | `/api/manage/grants/{id}` | Read |
| `PUT` | `/api/manage/grants/{id}` | Replace; only the role can change |
| `DELETE` | `/api/manage/grants/{id}` | Revoke |
| `DELETE` | `/api/manage/grants/{id}/managed` | Hand back to the web UI |

A grant gives a group or a user a role on an organization or a project. See [Manage Access](../how-to/manage-access.md).

```json
{
  "id": 21,
  "group_id": 3,
  "user": null,
  "org_id": null,
  "project_id": 12,
  "role": "editor",
  "source": "api"
}
```

| Field | |
|---|---|
| `group_id`, `user` | Exactly one. `user` is a username; the user must exist, which for LDAP and OAuth2 users means they have signed in once. Granting to a group avoids that. |
| `org_id`, `project_id` | Exactly one. A grant on an organization applies to every project in it. |
| `role` | `viewer`, `editor` or `admin`. |
| `source` | Read-only. `api` for grants this API owns. |

A grant's subject and scope are what it is: a request that changes either is a `400`. Create a new grant and delete the old one instead.

Creating a grant that already exists through this API is a `409`; import it instead. Creating one where the web UI already granted the same subject on the same scope takes that grant over, with the requested role. A grant `config.yaml` declares cannot be created, changed or revoked here: each is a `409`. Change it in `config.yaml`. If `config.yaml` later declares a grant this API owns, the next startup takes it over and its `source` becomes `config`.

```bash
curl -X POST https://docs.example.com/api/manage/grants \
  -H "Authorization: Bearer $TOKEN" \
  -d '{"group_id": 3, "project_id": 12, "role": "editor"}'
```
