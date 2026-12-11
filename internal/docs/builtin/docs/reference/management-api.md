# Management API

The management API administers an instance as code: tools such as Terraform create and change organizations and projects through it instead of through the web UI. Everything lives under `/api/manage/`.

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

To issue one, go to **Admin > Robot Users**, create a robot with **Instance administrator** ticked, open its card and generate a token with **Manage** ticked. See [API Tokens](../how-to/api-tokens.md).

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
