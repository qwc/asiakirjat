// Package projects centralizes project lifecycle operations that previously
// lived in three near-duplicate handlers (admin form, JSON API, auto-create
// on upload). Each handler maps its request to CreateOptions, calls
// Service.Create, and maps the returned typed error to its own HTTP shape.
package projects

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/qwc/asiakirjat/internal/database"
	"github.com/qwc/asiakirjat/internal/docs"
	"github.com/qwc/asiakirjat/internal/store"
	"github.com/qwc/asiakirjat/internal/validation"
)

// Sentinel errors returned by Service.Create. Callers should use errors.Is.
var (
	ErrInvalidSlug             = errors.New("invalid slug")
	ErrInvalidVisibility       = errors.New("invalid visibility")
	ErrListRequired            = errors.New("list visibility requires an access list")
	ErrInvalidKeepPattern      = errors.New("invalid version keep pattern")
	ErrInvalidImmutablePattern = errors.New("invalid immutable version pattern")
	ErrPublicRequiresAdmin     = errors.New("only admins can create public projects")
	ErrSlugConflict            = errors.New("project slug already exists")

	// ErrStorageMissing reports that a rename was refused because the
	// project has deployed versions but no directory at its current storage
	// path. Committing the rename would leave the documentation unreachable
	// (issue #129), so Update rolls back instead. Recovering the files is
	// ReconcileStorage's job.
	ErrStorageMissing = errors.New("project storage directory is missing")
)

// CreateOptions is the input to Service.Create. Name defaults to Slug when
// empty; Visibility defaults to VisibilityPrivate when empty.
type CreateOptions struct {
	Slug        string
	Name        string
	Description string
	// Exposure says how far the project reaches beyond its access grants.
	// Empty means the narrowest, ExposureGranted, so a caller that forgets it
	// creates a closed project rather than an open one.
	Exposure string
	// OrgID is the organization to create it in. Nil lands it in the default
	// org, resolved by the store.
	OrgID         *int64
	Visibility    string
	RetentionDays *int
	AccessListID  *int64
	Creator       *database.User
	// NoOwnerGrant skips the grants that make the creator an owner of the
	// new project. The management API (#198) sets it: there the creator is
	// a tool such as Terraform, not an owner, and access is declared as
	// grants of its own. CreatedBy is still recorded as provenance.
	NoOwnerGrant bool
}

// ExposureFromVisibility maps a legacy visibility onto the exposure that means
// the same thing. Only 'public' reached beyond a project's grants; private,
// custom and list differed in *which* grants applied, which the grant table
// now decides on its own.
func ExposureFromVisibility(visibility string) string {
	if visibility == database.VisibilityPublic {
		return database.ExposurePublic
	}
	return database.ExposureGranted
}

// ValidateExposure checks an exposure value and who is allowed to set it.
// Only admins may publish to signed-out visitors, the same rule that governed
// public visibility.
func ValidateExposure(exposure string, creator *database.User) error {
	if !database.ValidExposure(exposure) {
		return ErrInvalidVisibility
	}
	if exposure == database.ExposurePublic && (creator == nil || creator.Role != "admin") {
		return ErrPublicRequiresAdmin
	}
	return nil
}

// ValidateVisibility checks a visibility value together with the fields it
// depends on. Kept exported and separate so the HTTP layer applies the same
// rule as Create rather than re-deriving it.
//
//   - Unknown values are rejected.
//   - VisibilityPublic is admin-only.
//   - VisibilityList needs the access list it points at; without one the
//     project would name no admitted subjects at all.
func ValidateVisibility(visibility string, accessListID *int64, creator *database.User) error {
	switch visibility {
	case database.VisibilityPublic:
		if creator == nil || creator.Role != "admin" {
			return ErrPublicRequiresAdmin
		}
	case database.VisibilityPrivate, database.VisibilityCustom:
	case database.VisibilityList:
		if accessListID == nil {
			return ErrListRequired
		}
	default:
		return ErrInvalidVisibility
	}
	return nil
}

// maxKeepPatternLen bounds the version keep pattern. Go's regexp is RE2, so a
// pattern cannot backtrack catastrophically at match time; the limit is about
// keeping the field a readable rule rather than an unbounded blob.
const maxKeepPatternLen = 200

// ValidateVersionKeepPattern checks a per-project version keep pattern
// (issue #127). An empty pattern is valid and means "fall back to keeping
// semver tags". Kept here beside ValidateVisibility so the HTTP layer and the
// service agree on what a project may be saved with.
func ValidateVersionKeepPattern(pattern string) error {
	return validateTagPattern(pattern, ErrInvalidKeepPattern)
}

// ValidateImmutablePattern checks an immutable-version pattern (issue #158),
// per project or the instance default. Empty is valid: nothing is immutable.
func ValidateImmutablePattern(pattern string) error {
	return validateTagPattern(pattern, ErrInvalidImmutablePattern)
}

func validateTagPattern(pattern string, kind error) error {
	if pattern == "" {
		return nil
	}
	if len(pattern) > maxKeepPatternLen {
		return fmt.Errorf("%w: longer than %d characters", kind, maxKeepPatternLen)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("%w: %s", kind, err)
	}
	return nil
}

// Service performs project lifecycle operations. Construct via NewService.
type Service struct {
	projects store.ProjectStore
	versions store.VersionStore
	access   store.ProjectAccessStore
	grants   store.AccessGrantStore
	storage  docs.Storage
	logger   *slog.Logger
}

// NewService wires the dependencies. logger may be nil; in that case slog's
// default logger is used.
func NewService(p store.ProjectStore, v store.VersionStore, a store.ProjectAccessStore, s docs.Storage, l *slog.Logger) *Service {
	if l == nil {
		l = slog.Default()
	}
	return &Service{projects: p, versions: v, access: a, storage: s, logger: l}
}

// SetGrants wires the unified access model's grant store, so creating a
// project can make its creator an admin of it. Separate from NewService to
// keep the transitional wiring out of every call site.
func (s *Service) SetGrants(g store.AccessGrantStore) {
	s.grants = g
}

// Create validates the input, persists the project, ensures its storage
// directory, and auto-grants the creator editor access on non-public projects
// (when Creator is non-admin). Returns the persisted project on success or
// one of the sentinel errors above.
//
// Storage-directory creation failures are non-fatal: the project exists in
// the DB and the directory is created on first upload. The failure is logged.
func (s *Service) Create(ctx context.Context, opts CreateOptions) (*database.Project, error) {
	if !validation.IsValidSlug(opts.Slug) {
		return nil, ErrInvalidSlug
	}
	if opts.Name == "" {
		opts.Name = opts.Slug
	}
	// Callers that predate exposure — the JSON API, existing CI scripts — still
	// send visibility. Translate it rather than ignore it: a field that was
	// quietly dropped would change a project's reach without anyone being told,
	// and the old values still validate exactly as they did.
	if opts.Exposure == "" && opts.Visibility != "" {
		if err := ValidateVisibility(opts.Visibility, opts.AccessListID, opts.Creator); err != nil {
			return nil, err
		}
		opts.Exposure = ExposureFromVisibility(opts.Visibility)
	}
	if opts.Exposure == "" {
		opts.Exposure = database.ExposureGranted
	}
	if err := ValidateExposure(opts.Exposure, opts.Creator); err != nil {
		return nil, err
	}
	// The legacy column is kept in step until it is dropped, so a downgrade of
	// this build does not read a stale value.
	if opts.Visibility == "" {
		opts.Visibility = database.VisibilityCustom
		if opts.Exposure == database.ExposurePublic {
			opts.Visibility = database.VisibilityPublic
		}
	}

	project := &database.Project{
		Slug:          opts.Slug,
		Name:          opts.Name,
		Description:   opts.Description,
		Visibility:    opts.Visibility,
		Exposure:      opts.Exposure,
		OrgID:         opts.OrgID,
		RetentionDays: opts.RetentionDays,
		AccessListID:  opts.AccessListID,
	}
	// Record provenance for all creators (admin and non-admin alike) so the
	// manage-projects view can show "created by" and CanManage can grant the
	// creator authority over their own project.
	if opts.Creator != nil {
		project.CreatedBy = &opts.Creator.ID
	}

	if err := s.projects.Create(ctx, project); err != nil {
		if isSlugConflict(err) {
			return nil, ErrSlugConflict
		}
		return nil, fmt.Errorf("creating project: %w", err)
	}

	if err := s.storage.EnsureProjectDir(opts.Slug); err != nil {
		s.logger.ErrorContext(ctx, "creating project directory", "project", opts.Slug, "error", err)
	}

	if opts.Creator != nil && !opts.NoOwnerGrant &&
		opts.Creator.Role != "admin" &&
		opts.Exposure != database.ExposurePublic {
		grant := &database.ProjectAccess{
			ProjectID: project.ID,
			UserID:    opts.Creator.ID,
			Role:      "editor",
		}
		if err := s.access.Grant(ctx, grant); err != nil {
			s.logger.ErrorContext(ctx, "auto-granting creator access", "project", opts.Slug, "user", opts.Creator.Username, "error", err)
		}
	}

	// Ownership as data: the creator becomes an admin of their project
	// (#150, #151). created_by stays as provenance for the "created by"
	// column, but it no longer decides anything — an org admin and a project
	// creator now reach the same rule instead of two.
	//
	// Admins are included: their instance role already covers every project,
	// but recording the grant keeps the project's access list honest about
	// who owns it, and survives a later demotion.
	if opts.Creator != nil && !opts.NoOwnerGrant && s.grants != nil {
		if err := s.grants.Grant(ctx, &database.AccessGrant{
			UserID:    &opts.Creator.ID,
			ProjectID: &project.ID,
			Role:      database.GrantRoleAdmin,
		}); err != nil {
			s.logger.ErrorContext(ctx, "granting creator admin of new project", "project", opts.Slug, "user", opts.Creator.Username, "error", err)
		}
	}

	return project, nil
}

// Update persists edits to an existing project and, when the slug changed,
// migrates its deployed documentation so URLs keep resolving. The caller is
// responsible for having already applied field changes to project and for
// passing the project's previous slug as oldSlug.
//
// Storage and the search index are keyed on the slug, so a bare DB update
// leaves the files stranded at the old-slug path (the rename bug). Here we:
//  1. persist the row (mapping a slug collision to ErrSlugConflict);
//  2. os.Rename the on-disk project directory to the new slug;
//  3. rewrite each version's stored path to match.
//
// If the storage move fails we roll the slug back in the DB so the project
// stays reachable at its old URL rather than pointing at files that never
// moved. The search index is refreshed by the caller (it walks files and is
// best-effort/async), not here.
//
// Callers must serialize Update against concurrent uploads for the same
// project (both mutate the project directory) — the handler holds a
// per-project lock around this call and around archive extraction.
func (s *Service) Update(ctx context.Context, project *database.Project, oldSlug string) error {
	if err := s.projects.Update(ctx, project); err != nil {
		if isSlugConflict(err) {
			return ErrSlugConflict
		}
		return fmt.Errorf("updating project: %w", err)
	}

	if project.Slug == oldSlug {
		return nil
	}

	if err := s.storage.MoveProject(oldSlug, project.Slug); err != nil {
		// A missing source directory is only benign when the project has
		// nothing deployed; then there is genuinely nothing to move and the
		// rename is safe to keep. With versions on record the files should
		// have been there, so treat it as corruption rather than success —
		// silently committing here is what produced issue #129.
		if errors.Is(err, docs.ErrNoSourceDir) && !s.hasVersions(ctx, project.ID) {
			return nil
		}

		// Roll the slug back so the project keeps resolving to its existing
		// files instead of a path that was never populated.
		project.Slug = oldSlug
		if rbErr := s.projects.Update(ctx, project); rbErr != nil {
			s.logger.ErrorContext(ctx, "rolling back slug after failed storage move",
				"project", project.ID, "error", rbErr)
		}
		if errors.Is(err, docs.ErrNoSourceDir) {
			s.logger.ErrorContext(ctx, "refusing rename: project has versions but no storage directory",
				"project", project.ID, "project", oldSlug,
				"expected_path", s.storage.ProjectPath(oldSlug))
			return fmt.Errorf("%w: %s", ErrStorageMissing, oldSlug)
		}
		return fmt.Errorf("moving project storage: %w", err)
	}

	// Point version records at the new location. Serving recomputes the path
	// from the slug and doesn't consult StoragePath, so a failure here only
	// affects reindexing — log and carry on rather than fail the rename.
	if err := s.rewriteVersionPaths(ctx, project); err != nil {
		s.logger.ErrorContext(ctx, "rewriting version storage paths after rename",
			"project", project.ID, "project", project.Slug, "error", err)
	}

	return nil
}

// hasVersions reports whether the project has any version rows. A store
// failure is reported as "has versions" so an unreadable database makes
// Update refuse the rename rather than commit a possibly-breaking one.
func (s *Service) hasVersions(ctx context.Context, projectID int64) bool {
	versions, err := s.versions.ListByProject(ctx, projectID)
	if err != nil {
		s.logger.ErrorContext(ctx, "listing versions while checking storage",
			"project", projectID, "error", err)
		return true
	}
	return len(versions) > 0
}

// rewriteVersionPaths updates every version's StoragePath to reflect the
// project's current slug after a rename.
func (s *Service) rewriteVersionPaths(ctx context.Context, project *database.Project) error {
	versions, err := s.versions.ListByProject(ctx, project.ID)
	if err != nil {
		return fmt.Errorf("listing versions: %w", err)
	}
	for i := range versions {
		v := &versions[i]
		v.StoragePath = s.storage.VersionPath(project.Slug, v.Tag)
		if err := s.versions.Update(ctx, v); err != nil {
			return fmt.Errorf("updating version %d: %w", v.ID, err)
		}
	}
	return nil
}

// isSlugConflict reports whether err is a unique-constraint violation on the
// slug column. Error strings differ by dialect; match the two we see
// (SQLite "UNIQUE", postgres/mysql "duplicate").
func isSlugConflict(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE") || strings.Contains(msg, "duplicate")
}
