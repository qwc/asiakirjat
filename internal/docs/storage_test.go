package docs

import (
	"errors"
	"os"
	"path/filepath"
	"time"
	"testing"
)

func TestFilesystemStorage(t *testing.T) {
	base := t.TempDir()
	storage := NewFilesystemStorage(base)

	if storage.BasePath() != base {
		t.Errorf("expected base path %s, got %s", base, storage.BasePath())
	}

	// ProjectPath
	pp := storage.ProjectPath("my-project")
	if pp != filepath.Join(base, "my-project") {
		t.Errorf("unexpected project path: %s", pp)
	}

	// VersionPath
	vp := storage.VersionPath("my-project", "v1.0")
	if vp != filepath.Join(base, "my-project", "v1.0") {
		t.Errorf("unexpected version path: %s", vp)
	}

	// VersionExists (doesn't exist yet)
	if storage.VersionExists("my-project", "v1.0") {
		t.Error("version should not exist yet")
	}

	// EnsureProjectDir
	if err := storage.EnsureProjectDir("my-project"); err != nil {
		t.Fatal(err)
	}

	// EnsureVersionDir
	if err := storage.EnsureVersionDir("my-project", "v1.0"); err != nil {
		t.Fatal(err)
	}

	if !storage.VersionExists("my-project", "v1.0") {
		t.Error("version should exist now")
	}

	// DeleteVersion
	if err := storage.DeleteVersion("my-project", "v1.0"); err != nil {
		t.Fatal(err)
	}

	if storage.VersionExists("my-project", "v1.0") {
		t.Error("version should be deleted")
	}
}

func TestMoveProject(t *testing.T) {
	base := t.TempDir()
	storage := NewFilesystemStorage(base)

	// Deploy a version under the old slug.
	if err := storage.EnsureVersionDir("old-slug", "v1.0"); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(storage.VersionPath("old-slug", "v1.0"), "index.html")
	if err := os.WriteFile(marker, []byte("<html>doc</html>"), 0644); err != nil {
		t.Fatal(err)
	}

	if err := storage.MoveProject("old-slug", "new-slug"); err != nil {
		t.Fatalf("MoveProject: %v", err)
	}

	// Files must now live under the new slug and be gone from the old one.
	if _, err := os.Stat(storage.ProjectPath("old-slug")); !os.IsNotExist(err) {
		t.Errorf("old project dir should be gone, stat err = %v", err)
	}
	moved := filepath.Join(storage.VersionPath("new-slug", "v1.0"), "index.html")
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("moved doc should exist at new path: %v", err)
	}
}

func TestMoveProjectNoSourceReportsErrNoSourceDir(t *testing.T) {
	storage := NewFilesystemStorage(t.TempDir())
	// A missing source directory must be reported, not swallowed: callers
	// decide whether it is benign. Reporting success here let a rename
	// commit in the database while the files stayed behind (issue #129).
	err := storage.MoveProject("never-deployed", "renamed")
	if !errors.Is(err, ErrNoSourceDir) {
		t.Errorf("expected ErrNoSourceDir, got %v", err)
	}
	if _, err := os.Stat(storage.ProjectPath("renamed")); !os.IsNotExist(err) {
		t.Error("no directory should have been created")
	}
}

func TestMoveProjectRefusesExistingDestination(t *testing.T) {
	storage := NewFilesystemStorage(t.TempDir())
	if err := storage.EnsureProjectDir("source"); err != nil {
		t.Fatal(err)
	}
	if err := storage.EnsureProjectDir("taken"); err != nil {
		t.Fatal(err)
	}
	if err := storage.MoveProject("source", "taken"); err == nil {
		t.Error("expected error when destination already exists")
	}
	// Source must be left untouched so nothing is lost.
	if _, err := os.Stat(storage.ProjectPath("source")); err != nil {
		t.Errorf("source dir should be preserved on refusal: %v", err)
	}
}

func TestServeDoc(t *testing.T) {
	base := t.TempDir()

	// Create test files
	os.MkdirAll(filepath.Join(base, "sub"), 0755)
	os.WriteFile(filepath.Join(base, "index.html"), []byte("<html>root</html>"), 0644)
	os.WriteFile(filepath.Join(base, "sub", "page.html"), []byte("<html>sub</html>"), 0644)

	// Test isPathSafe
	if !isPathSafe(base, filepath.Join(base, "index.html")) {
		t.Error("path within base should be safe")
	}

	if isPathSafe(base, filepath.Join(base, "..", "etc", "passwd")) {
		t.Error("path outside base should not be safe")
	}
}

func TestDeleteProject(t *testing.T) {
	base := t.TempDir()
	storage := NewFilesystemStorage(base)

	// Two deployed versions, so the whole tree has to go, not just one.
	for _, tag := range []string{"v1.0", "v2.0"} {
		if err := storage.EnsureVersionDir("doomed", tag); err != nil {
			t.Fatal(err)
		}
		doc := filepath.Join(storage.VersionPath("doomed", tag), "index.html")
		if err := os.WriteFile(doc, []byte("<html>doc</html>"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// A neighbour that must survive.
	if err := storage.EnsureVersionDir("bystander", "v1.0"); err != nil {
		t.Fatal(err)
	}

	if err := storage.DeleteProject("doomed"); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}

	if _, err := os.Stat(storage.ProjectPath("doomed")); !os.IsNotExist(err) {
		t.Errorf("project dir should be gone, stat err = %v", err)
	}
	if _, err := os.Stat(storage.ProjectPath("bystander")); err != nil {
		t.Errorf("neighbouring project should be untouched: %v", err)
	}
}

func TestDeleteProjectMissingDirIsSuccess(t *testing.T) {
	// Unlike MoveProject, nothing is lost by deleting a project that was never
	// deployed to, and reporting an error would fail a delete that has already
	// happened in the database.
	storage := NewFilesystemStorage(t.TempDir())
	if err := storage.DeleteProject("never-deployed"); err != nil {
		t.Errorf("deleting a project with no directory should succeed, got %v", err)
	}
}

// TestDeleteProjectRefusesToEscapeStorage guards the RemoveAll. ProjectPath
// joins the base path with the slug and filepath.Join cleans the result, so a
// slug that is empty or climbs upwards resolves to the base path or above it —
// and the delete would take every other project with it.
func TestDeleteProjectRefusesToEscapeStorage(t *testing.T) {
	for _, slug := range []string{"", ".", "..", "../..", "other/nested", "/"} {
		t.Run("slug="+slug, func(t *testing.T) {
			base := t.TempDir()
			storage := NewFilesystemStorage(base)

			if err := storage.EnsureVersionDir("keep", "v1.0"); err != nil {
				t.Fatal(err)
			}

			if err := storage.DeleteProject(slug); err == nil {
				t.Errorf("DeleteProject(%q) should have been refused", slug)
			}

			if _, err := os.Stat(storage.ProjectPath("keep")); err != nil {
				t.Errorf("unrelated project was destroyed by slug %q: %v", slug, err)
			}
			if _, err := os.Stat(base); err != nil {
				t.Errorf("storage base path was destroyed by slug %q: %v", slug, err)
			}
		})
	}
}

// Leftovers of interrupted uploads are removed once stale; fresh ones (an
// upload in progress) and real versions stay (#162).
func TestCleanStaleStaging(t *testing.T) {
	base := t.TempDir()
	s := NewFilesystemStorage(base)
	old := time.Now().Add(-2 * time.Hour)
	mk := func(rel string, stale bool) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(p, "index.html"), []byte("x"), 0644)
		if stale {
			os.Chtimes(p, old, old)
		}
		return p
	}
	staleUpload := mk("proj/.upload-v1-123", true)
	staleReplaced := mk("proj/.replaced-v1-456", true)
	freshUpload := mk("proj/.upload-v2-789", false)
	version := mk("proj/v1", true)

	removed, err := s.CleanStaleStaging(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 2 {
		t.Errorf("removed %v, want the two stale leftovers", removed)
	}
	for _, p := range []string{staleUpload, staleReplaced} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s still there", p)
		}
	}
	for _, p := range []string{freshUpload, version} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
}

func TestCleanStaleStagingWithoutStorage(t *testing.T) {
	s := NewFilesystemStorage(filepath.Join(t.TempDir(), "missing"))
	if removed, err := s.CleanStaleStaging(time.Hour); err != nil || len(removed) != 0 {
		t.Errorf("got %v, %v", removed, err)
	}
}
