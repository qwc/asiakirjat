package handler

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/docs"
)

// deployRequest is one upload of a version, from the web form or the API.
type deployRequest struct {
	project    *database.Project
	user       *database.User
	versionTag string
	filename   string
	size       int64 // bytes of the uploaded file, for the log
	file       io.Reader
	isPDF      bool
	latest     string // "", latestTemporary or latestPermanent (#159)
}

// The latest option of an API upload pins the uploaded version (#159). A
// temporary pin holds until a semver-higher version is uploaded; a permanent
// one until someone moves or removes it.
const (
	latestTemporary = "temporary"
	latestPermanent = "permanent"
)

// parseLatestOption reads the upload's latest field. Unknown values are an
// error rather than "no": a typo in a pipeline should fail, not silently
// leave the old version marked as latest.
func parseLatestOption(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "false", "0", "no":
		return "", true
	case "true", "1", "yes", latestTemporary:
		return latestTemporary, true
	case latestPermanent:
		return latestPermanent, true
	}
	return "", false
}

// deployError is a failed upload: the status and message for the uploader,
// and the cause for the log.
type deployError struct {
	status  int
	message string
	err     error
}

var errImmutableVersion = errors.New("re-upload of an immutable version refused")

// isImmutable reports whether a version tag may not be overwritten. The
// project's own pattern wins over projects.immutable_pattern. A pattern that
// does not compile is an error rather than "not immutable": the safe
// direction for this rule is to refuse, not to overwrite.
func (h *Handler) isImmutable(project *database.Project, tag string) (bool, error) {
	pattern := h.config.Projects.ImmutablePattern
	if project.VersionImmutablePattern != nil && *project.VersionImmutablePattern != "" {
		pattern = *project.VersionImmutablePattern
	}
	if pattern == "" {
		return false, nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false, fmt.Errorf("immutable version pattern %q of project %s: %w", pattern, project.Slug, err)
	}
	return re.MatchString(tag), nil
}

func (e *deployError) Error() string { return e.message + ": " + e.err.Error() }

// deployVersion stores an upload as a version and records it. The web form
// and the API both call it; they used to carry a copy each, and the copies
// had drifted (#176: only the form restarted the retention clock on a
// re-upload).
//
// The upload is written to a staging directory and replaces the version's
// content only once it is complete and its database row is written, so a
// re-upload serves exactly the new archive (#172) and a failed one leaves the
// version as it was (#173).
func (h *Handler) deployVersion(ctx context.Context, req deployRequest) *deployError {
	project, slug, tag := req.project, req.project.Slug, req.versionTag
	start := time.Now()

	// Serialize against a concurrent rename of this project or another upload
	// to it: both write to the project's directory. Keyed on the immutable ID.
	unlock := h.projectLocks.Lock(project.ID)
	defer unlock()

	// An immutable version is uploaded once (#158). Checked under the lock and
	// before staging, so a refused upload costs nothing and two first uploads
	// cannot both get through.
	if existing, _ := h.versions.GetByProjectAndTag(ctx, project.ID, tag); existing != nil {
		if immutable, err := h.isImmutable(project, tag); err != nil {
			return &deployError{http.StatusInternalServerError, "Internal Server Error", err}
		} else if immutable {
			return &deployError{http.StatusConflict,
				"Version " + tag + " is immutable and already exists; upload it under a new version",
				errImmutableVersion}
		}
	}

	staged, err := h.storage.StageVersion(slug, tag)
	if err != nil {
		return &deployError{http.StatusInternalServerError, "Internal Server Error", err}
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(staged)
		}
	}()

	contentType := "archive"
	if req.isPDF {
		contentType = "pdf"
		if err := storePDF(req.file, staged); err != nil {
			return &deployError{http.StatusBadRequest, "Failed to store PDF", err}
		}
	} else if err := docs.ExtractArchive(req.file, req.filename, staged); err != nil {
		return &deployError{http.StatusBadRequest,
			"Failed to extract archive — check that it is a supported format, within the size limits, and contains no absolute or parent paths",
			err}
	}

	destPath := h.storage.VersionPath(slug, tag)
	uid := req.user.ID

	version, _ := h.versions.GetByProjectAndTag(ctx, project.ID, tag)
	isReupload := version != nil
	var previous database.Version
	if isReupload {
		previous = *version
		version.StoragePath = destPath
		version.ContentType = contentType
		version.UploadedBy = &uid
		// Retention counts from CreatedAt: a re-upload is a fresh version.
		version.CreatedAt = time.Now()
		if err := h.versions.Update(ctx, version); err != nil {
			return &deployError{http.StatusInternalServerError, "Failed to update version", err}
		}
	} else {
		version = &database.Version{
			ProjectID:   project.ID,
			Tag:         tag,
			StoragePath: destPath,
			ContentType: contentType,
			UploadedBy:  &uid,
		}
		if err := h.versions.Create(ctx, version); err != nil {
			return &deployError{http.StatusConflict, "Failed to create version", err}
		}
	}

	if err := h.storage.CommitVersion(slug, tag, staged); err != nil && !errors.Is(err, docs.ErrStaleVersionLeftover) {
		// The files are as they were; put the row back to match them.
		if isReupload {
			if rerr := h.versions.Update(ctx, &previous); rerr != nil {
				h.logger.ErrorContext(ctx, "restoring version record", "error", rerr, "project", slug, "version", tag)
			}
		} else if derr := h.versions.Delete(ctx, version.ID); derr != nil {
			h.logger.ErrorContext(ctx, "removing version record", "error", derr, "project", slug, "version", tag)
		}
		return &deployError{http.StatusInternalServerError, "Failed to store version", err}
	} else if err != nil {
		h.logger.WarnContext(ctx, "version replaced, but its previous content stays on disk", "error", err, "project", slug, "version", tag)
	}
	committed = true

	if isReupload && h.searchIndex != nil {
		if err := h.searchIndex.DeleteVersion(project.ID, version.ID); err != nil {
			h.logger.ErrorContext(ctx, "removing old search entries", "error", err, "project", slug, "version", tag)
		}
	}

	if h.uploadLogs != nil {
		if err := h.uploadLogs.Create(ctx, &database.UploadLog{
			ProjectID:   project.ID,
			VersionTag:  tag,
			ContentType: contentType,
			UploadedBy:  &uid,
			IsReupload:  isReupload,
			Filename:    req.filename,
		}); err != nil {
			h.logger.ErrorContext(ctx, "creating upload log", "error", err)
		}
	}

	// The upload's own latest option moves the pin to it. Otherwise a
	// temporary pin holds until a semver-higher version arrives: a branch
	// build or a backport does not unseat it (#159).
	switch {
	case req.latest != "":
		project.PinnedVersion = &tag
		project.PinPermanent = req.latest == latestPermanent
		if err := h.projects.Update(ctx, project); err != nil {
			h.logger.ErrorContext(ctx, "pinning uploaded version", "error", err)
			return &deployError{http.StatusInternalServerError,
				"Version " + tag + " was stored, but could not be marked as latest", err}
		}
		h.logger.InfoContext(ctx, "version pinned", "project", slug, "version", tag,
			"permanent", project.PinPermanent, "user", req.user.Username)
	case project.PinnedVersion != nil && !project.PinPermanent && docs.SemverNewer(tag, *project.PinnedVersion):
		project.PinnedVersion = nil
		if err := h.projects.Update(ctx, project); err != nil {
			h.logger.ErrorContext(ctx, "clearing temporary pin", "error", err)
		}
	}

	h.invalidateLatestTagsCache()

	// The upload's counterpart to "upload started": received, unpacked and
	// live. event.duration is the processing after the body was received;
	// the request log line has the total.
	h.logger.InfoContext(ctx, "version deployed",
		"project", slug, "version", tag, "user", req.user.Username,
		"reupload", isReupload, "content_type", contentType,
		"file.name", req.filename, "file.size", req.size,
		"event.duration", time.Since(start).Nanoseconds())

	// Async index for full-text search — tracked so shutdown can drain it.
	if h.searchIndex != nil {
		versionID := version.ID
		h.runJob(func(ctx context.Context) {
			if err := h.searchIndex.IndexVersion(project.ID, versionID, slug, project.Name, tag, destPath); err != nil {
				h.logger.ErrorContext(ctx, "indexing version", "error", err, "project", slug, "version", tag)
			}
		})
	}

	// Enforce retention after uploading a version the project does not keep
	// indefinitely — also tracked.
	if !isReupload && !h.versionKeeper(ctx, project)(tag) {
		h.runJob(func(ctx context.Context) {
			h.enforceRetentionPolicy(ctx, project)
		})
	}

	return nil
}
