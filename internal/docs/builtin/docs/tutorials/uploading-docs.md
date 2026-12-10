# Uploading Documentation

This tutorial shows you how to upload documentation to Asiakirjat.

## Prerequisites

- A project created in Asiakirjat
- Editor or admin access to the project
- An HTML documentation archive or a PDF file

## Preparing Your Documentation

Asiakirjat serves static HTML documentation or PDF documents. For HTML archives, your archive should contain:

- An `index.html` file at the root (or in a single subdirectory)
- All HTML, CSS, JS, and image files your docs need

Supported archive formats:
- `.zip`
- `.tar.gz` / `.tgz`
- `.tar.bz2` / `.tbz2`
- `.tar.xz` / `.txz`
- `.7z`
- `.pdf` (single PDF document)

The maximum upload size is **100 MB**.

## Uploading via Web Interface

1. Navigate to your project page (`/project/{slug}`)
2. Click **Upload New Version**
3. Fill in the form:
   - **Version Tag**: e.g., `v1.0.0`, `2.0.0`, `latest`
   - **Archive File**: Select your documentation archive or PDF file
4. Click **Upload**

The archive is extracted and indexed for full-text search automatically.

## PDF Upload

You can upload a single PDF file instead of an HTML archive. The PDF is:

- Stored as `document.pdf` in the version directory
- Displayed in the browser's built-in PDF viewer
- Text is extracted and indexed for full-text search

## Uploading via API

For CI/CD integration, use the REST API:

```bash
curl -X POST \
  -H "Authorization: Bearer YOUR_API_TOKEN" \
  -F "archive=@docs.zip" \
  -F "version=v1.0.0" \
  https://your-server/api/project/my-docs/upload
```

See [API Tokens](../how-to/api-tokens.md) for token creation.

## Version Sorting

Versions are sorted using semantic versioning (semver) rules:

- `v2.0.0` appears before `v1.9.0`
- `latest` and `main` are sorted to the top
- Non-semver versions are sorted alphabetically

## Which Versions Are Shown

The version picker in the documentation top bar lists **stable releases** only:
tags that are digits and dots after an optional `v`, such as `1.4`, `v2.0.0`.
Release candidates and prereleases (`v2.0.0-rc1`, `v1.0-beta`) and branch builds
(`main`, `feature-login`) are hidden, so a project that publishes a build per
branch still has a readable picker.

Tick **All** in the top bar to list everything; the choice is remembered as you
move between pages. Two exceptions keep the picker honest: the version you are
currently reading is always listed even if it is a prerelease, and a project
with no stable releases at all shows every version and hides the checkbox.

The **Compare** dropdown follows the same filter.

## Overwriting Versions

Uploading the same version tag again replaces the version with the new archive:

1. The new archive is extracted next to the version, which keeps serving its current content meanwhile
2. Once extraction succeeds, the new content takes the old content's place, and files the new archive does not contain are gone
3. The version is re-indexed for search
4. Its upload date becomes the time of the re-upload, so [retention](../how-to/version-retention.md) counts from there

If the upload fails (a damaged or unsupported archive, a path outside the archive), the version is left exactly as it was and the upload reports the error. If the server stops in the middle of an upload, the half-unpacked copy (a hidden `.upload-*` directory next to the versions) is removed at the next start, once it is more than an hour old.

### Immutable Versions

A project can name versions that may never be overwritten, typically releases: once `v1.2.0` is published, what readers see under `v1.2.0` should not change. Set **Immutable Versions (regex)** on the project's edit page, for example `^v\d+\.\d+\.\d+$`. Projects without their own pattern use the instance default, `projects.immutable_pattern` (empty unless configured: nothing is immutable).

The first upload of a matching tag works as usual. Any later upload to it is refused with `409 Conflict` and the message *"Version v1.2.0 is immutable and already exists"*, and the published version stays as it is. Upload the fix as a new version instead.

Immutability is about overwriting only: an editor can still delete the version, and [retention](../how-to/version-retention.md) still applies to it unless the keep pattern covers it. A pattern that does not compile refuses every re-upload rather than allowing them.

## Deleting Versions

To delete a version you no longer need:

1. Navigate to the project page (`/project/{slug}`)
2. Click the **Delete** button next to the version
3. Confirm the deletion

Deleting a version removes its files from storage and its entries from the search index. This action cannot be undone.

You must have editor or admin access to the project to delete versions.

## Version Log

Every upload is recorded in the project's version log, and so is every version that is deleted by hand or expired by retention. Editors and admins can view the log by expanding the **Version Log** section on the project detail page. The log tracks who uploaded or deleted what, when, and whether an upload was new or a re-upload.

## What's Next?

- [Pin a Version as Latest](../how-to/pin-versions.md) - Override which version is "latest"
- [CI/CD Integration](../how-to/ci-cd-integration.md) - Automate uploads
- [Archive Formats](../reference/archive-formats.md) - Detailed format info
- [Search](../explanation/search-indexing.md) - How search works
