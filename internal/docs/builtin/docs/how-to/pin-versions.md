# Pin a Version as Latest

By default, the "latest" version of a project is the newest version its [keep pattern](version-retention.md) calls a release, by semantic version sorting (e.g., `v2.0.0` is newer than `v1.9.0`). A version the pattern does not keep — a release candidate, a nightly — is never picked as latest, since it is not a release the project stands behind and retention may delete it. If the pattern matches none of a project's versions, the newest version wins regardless.

You can override all of this by pinning any version as the latest.

## Prerequisites

- Editor or admin access to the project

## Pin Types

There are two ways to pin a version:

### Permanent Pin

A **permanent pin** persists across new uploads. Even when a newer version is uploaded, the pinned version remains the "latest". Use this when you want to keep a stable version visible while uploading pre-release or experimental versions.

A permanent pin also exempts the version from [retention](version-retention.md): it will not be auto-deleted even if it does not match the project's keep pattern.

### Temporary Pin

A **temporary pin** holds until a **semver-higher** version is uploaded. Then it is cleared, and "latest" goes back to the rule above. These uploads do not clear it:

- a branch build or any other tag that is not a version (`main`, `nightly`);
- a lower version, such as a backport `v1.1.5` while `v1.2.0` is pinned;
- a prerelease of the pinned version (`v1.2.0-rc2`);
- a re-upload of any existing version.

A release candidate of a *later* version (`v1.3.0-rc1`) is semver-higher and does clear it.

Use this when a version should be latest now, and the next proper release should take over without anyone having to unpin.

A temporary pin exempts the version from [retention](version-retention.md) too, but only for as long as the pin is held: once a higher upload clears it, the version is collectible again, and goes on the next pass if it is already past its retention window.

## Pinning a Version

1. Navigate to the project page (`/project/{slug}`)
2. Find the version you want to pin in the version list
3. Click **Pin** for a permanent pin, or **Temp. pin** for a temporary pin
4. The pinned version will show a **Pinned** or **Temp. latest** badge

## Pinning on Upload

An API upload can mark its version as latest with the `latest` form field. This is meant for pipelines; everything else is done on the project page.

| `latest=` | Effect |
|---|---|
| `true` | Temporary pin on the uploaded version |
| `permanent` | Permanent pin on the uploaded version |
| *(absent)* or `false` | No change to the pin. A temporary pin is cleared if this version is semver-higher. |

The field replaces whatever pin the project had, permanent or not. Any other value is refused with `400`, and nothing is stored.

```bash
curl -X POST \
  -H "Authorization: Bearer $DOCS_TOKEN" \
  -F "archive=@docs.zip" \
  -F "version=v1.2.0" \
  -F "latest=true" \
  https://docs.example.com/api/project/my-project/upload
```

Use `permanent` only if your pipeline also decides when to move the pin again. Nothing but another explicit pin moves it.

## Unpinning a Version

1. Navigate to the project page
2. Click the **Unpin** button next to the currently pinned version
3. The latest version will revert to semver sorting

## Effects of Pinning

When a version is pinned:

- The **frontpage** shows the pinned version as the latest for that project
- **Search** defaults to searching the pinned version (instead of the semver-sorted latest)
- The pinned version gets a badge in the version list
- The **latest permalink** (`/project/{slug}/latest/`) serves the pinned version
- **Retention** will not delete the pinned version while the pin is held

## Version Log

Every upload (including re-uploads) and every removal of a version is recorded in the project's version log. Editors and admins can view it on the project detail page by expanding the **Version Log** section. The log shows the 50 most recent entries:

- Date and time
- Version tag
- Content type (archive or PDF)
- Uploaded filename (uploads only)
- Who did it: the uploader, the editor or admin who deleted the version, or **(retention)** when the retention policy removed it
- The action: **New**, **Re-upload**, **Deleted** or **Expired**
