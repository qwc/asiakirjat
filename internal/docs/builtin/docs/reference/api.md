# API Reference

REST API endpoints for programmatic access to Asiakirjat.

## Authentication

Send a token as a Bearer credential in the `Authorization` header:

```
Authorization: Bearer YOUR_API_TOKEN
```

What a token may do is set by its **scopes**:

| Scope | Allows |
|---|---|
| `read` | `GET /api/projects`, `GET /api/project/{slug}/versions`, `GET /api/search` |
| `upload` | uploading versions |
| `create` | creating projects (global tokens only) |
| `manage` | the [Management API](management-api.md) under `/api/manage/` (instance-administrator robots, global tokens only) |

A token limited to one project reads, searches and uploads within that project only, whatever else its robot is granted.

The read endpoints also work without a token. They then answer with what a signed-in browser session, or a signed-out visitor, may see. A token that is sent but does not authenticate is refused with `401`, rather than treated as signed-out.

See [API Tokens](../how-to/api-tokens.md) for token creation.

## Endpoints

### List Projects

List the projects the caller may view. Optional `?q=` filters by name.

```
GET /api/projects
```

**Response:**

```json
[
  {
    "slug": "my-project",
    "name": "My Project",
    "description": "Project description",
    "exposure": "granted",
    "visibility": "custom"
  }
]
```

`exposure` is one of `public`, `authenticated` or `granted`. `visibility` is the older field, kept for callers that read it.

**Status Codes:**
- `200 OK` - Success
- `401 Unauthorized` - The token does not authenticate
- `403 Forbidden` - The token lacks the `read` scope

### Create Project

Create a new project.

```
POST /api/projects
```

**Request Body (JSON):**
- `slug` (required) - URL-friendly identifier (lowercase alphanumeric with hyphens, 1-128 chars)
- `name` - Display name (defaults to slug)
- `description` - Project description
- `visibility` - One of `public`, `private`, `custom` (default: `private`)

**Example:**

```bash
curl -X POST \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"slug": "my-project", "name": "My Project"}' \
  https://docs.example.com/api/projects
```

**Response (201 Created):**

```json
{
  "slug": "my-project",
  "name": "My Project",
  "description": "",
  "visibility": "private"
}
```

**Status Codes:**
- `201 Created` - Project created
- `400 Bad Request` - Invalid slug or visibility
- `401 Unauthorized` - Invalid or missing token
- `403 Forbidden` - Requires admin or editor role; only admins may create `public` projects
- `409 Conflict` - Project with this slug already exists

**Notes:**
- Requires a global (unscoped) API token — project-scoped tokens cannot create projects
- Non-admin creators are automatically granted editor access to the new project
- Only admins can create projects with `visibility: public`; editors must use `private` or `custom`

### List Versions

List all versions for a project.

```
GET /api/project/{slug}/versions
```

**Path Parameters:**
- `slug` - Project slug

**Response:**

```json
[
  {
    "tag": "v2.0.0",
    "content_type": "archive",
    "created_at": "2024-01-20T14:00:00Z"
  },
  {
    "tag": "v1.0.0",
    "content_type": "pdf",
    "created_at": "2024-01-15T10:30:00Z"
  }
]
```

The `content_type` field is either `"archive"` (HTML documentation) or `"pdf"` (single PDF document).

Versions are sorted by semantic version (newest first).

**Status Codes:**
- `200 OK` - Success
- `401 Unauthorized` - The token does not authenticate
- `403 Forbidden` - The token lacks the `read` scope
- `404 Not Found` - Project not found, not visible to the caller, or outside the token's project

### Upload Documentation

Upload a documentation archive for a project version.

**Option 1: Project in URL path**

```
POST /api/project/{slug}/upload
```

**Path Parameters:**
- `slug` - Project slug

**Form Parameters:**
- `archive` - Archive file (multipart/form-data)
- `version` - Version tag (e.g., "v1.0.0")
- `latest` - Optional: `true` pins this version as latest until a semver-higher version is uploaded, `permanent` pins it until someone moves the pin. See "Pinning on Upload" in [Pin a Version as Latest](../how-to/pin-versions.md)

**Example:**

```bash
curl -X POST \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -F "archive=@docs.zip" \
  -F "version=v1.0.0" \
  https://docs.example.com/api/project/my-project/upload
```

**Option 2: Project as form parameter**

```
POST /api/upload
```

**Form Parameters:**
- `project` - Project slug
- `archive` - Archive file (multipart/form-data)
- `version` - Version tag (e.g., "v1.0.0")
- `latest` - Optional: `true` pins this version as latest until a semver-higher version is uploaded, `permanent` pins it until someone moves the pin. See "Pinning on Upload" in [Pin a Version as Latest](../how-to/pin-versions.md)

**Example:**

```bash
curl -X POST \
  -H "Authorization: Bearer YOUR_TOKEN" \
  -F "project=my-project" \
  -F "archive=@docs.zip" \
  -F "version=v1.0.0" \
  https://docs.example.com/api/upload
```

**Response:**

```json
{
  "status": "ok",
  "project": "my-project",
  "version": "v1.0.0"
}
```

With `latest`, the response also has `"latest": "temporary"` or `"latest": "permanent"`. An unknown `latest` value is a `400`.

**Status Codes:**
- `200 OK` - Upload successful
- `400 Bad Request` - Invalid request (missing file, unsupported format)
- `401 Unauthorized` - Invalid or missing token
- `403 Forbidden` - No upload permission for project
- `404 Not Found` - Project not found

**Notes:**
- Both endpoints are functionally identical; choose based on your preference
- If the version already exists, it will be replaced
- Supported formats: .zip, .tar.gz, .tgz, .tar.bz2, .tbz2, .tar.xz, .txz, .7z, .pdf
- PDF files are stored directly; archives are extracted
- All uploads are indexed for full-text search
- Maximum upload size is 100 MB
- **Auto-create:** When `projects.auto_create` is enabled in config, uploading to a non-existent project slug will automatically create the project (requires admin or editor role and a global token). See [Configuration](configuration.md) for details.

### Search

Search documentation content.

```
GET /api/search?q={query}
```

**Query Parameters:**
- `q` - Search query (required)
- `project` - Filter by project slug (optional)
- `version` - Filter by version tag (optional)
- `all_versions` - Search all versions, not just latest (optional, default: false)
- `limit` - Results per page (optional, default: 20)
- `offset` - Pagination offset (optional, default: 0)

**Example:**

```bash
curl "https://docs.example.com/api/search?q=authentication&project=api-docs"
```

**Response:**

```json
{
  "results": [
    {
      "project_slug": "api-docs",
      "project_name": "API Documentation",
      "version_tag": "v2.0.0",
      "file_path": "auth/overview.html",
      "page_title": "Authentication Overview",
      "snippet": "...configure <mark>authentication</mark> for your API...",
      "url": "/project/api-docs/v2.0.0/auth/overview.html"
    }
  ],
  "total": 15
}
```

Results are limited to projects the caller may view. With a project-scoped token they come from that project only.

**Status Codes:**
- `200 OK` - Success (an empty `q` returns no results)
- `401 Unauthorized` - The token does not authenticate
- `403 Forbidden` - The token lacks the `read` scope

## Error Responses

Errors return JSON with an error message:

```json
{
  "error": "Description of the error"
}
```

## Rate Limiting

The API does not currently implement rate limiting. Consider implementing rate limiting at the reverse proxy level for production deployments.

## Content Types

- Requests: `multipart/form-data` (for uploads) or URL parameters
- Responses: `application/json`
