package docs

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoSourceDir reports that MoveProject found nothing to move: the source
// project directory does not exist. Callers must decide whether that is
// benign (a project that was never deployed) or a corruption signal (the
// project has deployed versions, so its files should have been there).
// Returning success here is what let a rename commit in the database while
// the documentation stayed behind at its old path — see issue #129.
var ErrNoSourceDir = errors.New("source project directory does not exist")

type Storage interface {
	BasePath() string
	ProjectPath(slug string) string
	VersionPath(slug, tag string) string
	EnsureProjectDir(slug string) error
	EnsureVersionDir(slug, tag string) error
	VersionExists(slug, tag string) bool
	StageVersion(slug, tag string) (string, error)
	CommitVersion(slug, tag, staged string) error
	DeleteVersion(slug, tag string) error
	DeleteProject(slug string) error
	MoveProject(oldSlug, newSlug string) error
}

type FilesystemStorage struct {
	basePath string
}

func NewFilesystemStorage(basePath string) *FilesystemStorage {
	return &FilesystemStorage{basePath: basePath}
}

func (s *FilesystemStorage) BasePath() string {
	return s.basePath
}

func (s *FilesystemStorage) ProjectPath(slug string) string {
	return filepath.Join(s.basePath, slug)
}

func (s *FilesystemStorage) VersionPath(slug, tag string) string {
	return filepath.Join(s.basePath, slug, tag)
}

func (s *FilesystemStorage) EnsureProjectDir(slug string) error {
	path := s.ProjectPath(slug)
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("creating project directory: %w", err)
	}
	return nil
}

func (s *FilesystemStorage) EnsureVersionDir(slug, tag string) error {
	path := s.VersionPath(slug, tag)
	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("creating version directory: %w", err)
	}
	return nil
}

func (s *FilesystemStorage) VersionExists(slug, tag string) bool {
	path := s.VersionPath(slug, tag)
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// StageVersion creates an empty directory to build a new upload of a version
// in. It sits inside the project directory, so CommitVersion can move it into
// place with a rename on the same filesystem. Its name starts with a dot, and
// a version tag cannot, so it never collides with or is served as a version.
//
// Extracting straight into the version directory kept files the new archive
// no longer has (issue #172), and cleaning up after a failed extraction there
// removed the previous upload along with it (issue #173).
func (s *FilesystemStorage) StageVersion(slug, tag string) (string, error) {
	if err := s.EnsureProjectDir(slug); err != nil {
		return "", err
	}
	staged, err := os.MkdirTemp(s.ProjectPath(slug), ".upload-"+tag+"-")
	if err != nil {
		return "", fmt.Errorf("creating staging directory: %w", err)
	}
	return staged, nil
}

// ErrStaleVersionLeftover reports that CommitVersion put the new content in
// place but could not remove the previous content it moved aside. The version
// serves the new upload; only disk space is lost.
var ErrStaleVersionLeftover = errors.New("previous version content could not be removed")

// CommitVersion makes a directory from StageVersion the version's content,
// replacing whatever the version held before. On failure the previous content
// is put back and the staged directory is left for the caller to remove.
func (s *FilesystemStorage) CommitVersion(slug, tag, staged string) error {
	dest := s.VersionPath(slug, tag)

	var aside string
	if _, err := os.Lstat(dest); err == nil {
		aside, err = os.MkdirTemp(s.ProjectPath(slug), ".replaced-"+tag+"-")
		if err != nil {
			return fmt.Errorf("preparing to replace version: %w", err)
		}
		if err := os.Rename(dest, filepath.Join(aside, tag)); err != nil {
			os.Remove(aside)
			return fmt.Errorf("moving previous version aside: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking version directory: %w", err)
	}

	if err := os.Rename(staged, dest); err != nil {
		if aside != "" {
			if restoreErr := os.Rename(filepath.Join(aside, tag), dest); restoreErr == nil {
				os.Remove(aside)
			}
		}
		return fmt.Errorf("moving upload into place: %w", err)
	}

	if aside != "" {
		if err := os.RemoveAll(aside); err != nil {
			return fmt.Errorf("%w: %s: %v", ErrStaleVersionLeftover, aside, err)
		}
	}
	return nil
}

func (s *FilesystemStorage) DeleteVersion(slug, tag string) error {
	path := s.VersionPath(slug, tag)
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("deleting version directory: %w", err)
	}
	return nil
}

// DeleteProject removes a project's whole documentation directory.
//
// Deleting a project used to touch the database only, so every project ever
// deleted left its files behind for good: nothing reads those directories
// again and retention only ever looks at projects that still exist. A slug
// reused later would then inherit the previous project's files (issue #164).
//
// A missing directory is success — a project can be deleted before anything
// was ever deployed to it.
func (s *FilesystemStorage) DeleteProject(slug string) error {
	path := s.ProjectPath(slug)

	// ProjectPath joins the base path with the slug and filepath.Join cleans
	// the result, so a slug of "", "." or ".." resolves to the base path or
	// above it and RemoveAll would take every other project with it. Only a
	// direct child of the base path may be removed.
	if filepath.Dir(path) != filepath.Clean(s.basePath) || filepath.Base(path) != slug {
		return fmt.Errorf("refusing to delete project directory outside storage: %q", slug)
	}

	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("deleting project directory: %w", err)
	}
	return nil
}

// MoveProject relocates a project's deployed documentation from oldSlug to
// newSlug when the project is renamed. Storage is keyed on slug, so without
// this the files would be orphaned at the old path and every doc URL would
// 404 (see the rename bug). It is a no-op if the old directory does not exist
// yet (a project can be renamed before anything is deployed). It refuses to
// overwrite an existing destination so a rename can never clobber another
// project's docs.
func (s *FilesystemStorage) MoveProject(oldSlug, newSlug string) error {
	if oldSlug == newSlug {
		return nil
	}
	oldPath := s.ProjectPath(oldSlug)
	if _, err := os.Stat(oldPath); os.IsNotExist(err) {
		return fmt.Errorf("moving project %q: %w", oldSlug, ErrNoSourceDir)
	} else if err != nil {
		return fmt.Errorf("checking project directory: %w", err)
	}
	newPath := s.ProjectPath(newSlug)
	if _, err := os.Stat(newPath); err == nil {
		return fmt.Errorf("destination project directory already exists: %s", newSlug)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("checking destination directory: %w", err)
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("moving project directory: %w", err)
	}
	return nil
}

// CleanStaleStaging removes what interrupted uploads left behind: staging
// directories (.upload-*) from an upload the process died during, and
// previous content (.replaced-*) a re-upload could not remove. Neither is
// served or referenced by anything.
//
// Only entries last modified more than olderThan ago are removed, so an
// upload still in progress, say on another replica sharing the storage, is
// never touched. It returns the paths it removed; an error removing one
// does not stop the others.
func (s *FilesystemStorage) CleanStaleStaging(olderThan time.Duration) ([]string, error) {
	projects, err := os.ReadDir(s.basePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cutoff := time.Now().Add(-olderThan)
	var removed []string
	var errs []error
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		dir := filepath.Join(s.basePath, p.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !e.IsDir() || !(strings.HasPrefix(name, ".upload-") || strings.HasPrefix(name, ".replaced-")) {
				continue
			}
			info, err := e.Info()
			if err != nil || info.ModTime().After(cutoff) {
				continue
			}
			path := filepath.Join(dir, name)
			if err := os.RemoveAll(path); err != nil {
				errs = append(errs, err)
				continue
			}
			removed = append(removed, path)
		}
	}
	return removed, errors.Join(errs...)
}
