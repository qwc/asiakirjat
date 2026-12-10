package docs

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// projectEntries lists the project directory, so a test can see that no
// staging or set-aside directory was left behind.
func projectEntries(t *testing.T, s *FilesystemStorage, slug string) []string {
	t.Helper()
	entries, err := os.ReadDir(s.ProjectPath(slug))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestCommitVersionReplacesPreviousContent(t *testing.T) {
	s := NewFilesystemStorage(t.TempDir())
	vp := s.VersionPath("p", "main")
	writeFile(t, filepath.Join(vp, "index.html"), "old")
	writeFile(t, filepath.Join(vp, "search", "index.json"), "old search")

	staged, err := s.StageVersion("p", "main")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(staged, "index.html"), "new")

	if err := s.CommitVersion("p", "main", staged); err != nil {
		t.Fatalf("CommitVersion: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(vp, "index.html"))
	if err != nil || string(got) != "new" {
		t.Errorf("index.html = %q, %v; want the new upload", got, err)
	}
	if _, err := os.Stat(filepath.Join(vp, "search")); !os.IsNotExist(err) {
		t.Errorf("a directory only the previous upload had is still there (stat err %v)", err)
	}
	if names := projectEntries(t, s, "p"); len(names) != 1 || names[0] != "main" {
		t.Errorf("project directory holds %v, want only the version", names)
	}
}

func TestCommitVersionCreatesNewVersion(t *testing.T) {
	s := NewFilesystemStorage(t.TempDir())

	staged, err := s.StageVersion("p", "v1")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(staged, "index.html"), "first")

	if err := s.CommitVersion("p", "v1", staged); err != nil {
		t.Fatalf("CommitVersion: %v", err)
	}
	if !s.VersionExists("p", "v1") {
		t.Fatal("version directory was not created")
	}
	if names := projectEntries(t, s, "p"); len(names) != 1 {
		t.Errorf("project directory holds %v, want only the version", names)
	}
}

func TestStagedVersionIsNotAVersion(t *testing.T) {
	s := NewFilesystemStorage(t.TempDir())
	staged, err := s.StageVersion("p", "main")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(staged) != s.ProjectPath("p") {
		t.Errorf("staged in %s, want inside the project directory so the swap is a rename", staged)
	}
	if filepath.Base(staged)[0] != '.' {
		t.Errorf("staging directory %q must start with a dot so no version tag can name it", filepath.Base(staged))
	}
	if s.VersionExists("p", "main") {
		t.Error("staging must not create the version directory")
	}
}

func TestCommitVersionFailureKeepsPreviousContent(t *testing.T) {
	s := NewFilesystemStorage(t.TempDir())
	vp := s.VersionPath("p", "main")
	writeFile(t, filepath.Join(vp, "index.html"), "old")

	// A staged directory that no longer exists makes the rename into place
	// fail after the previous content has been moved aside.
	missing := filepath.Join(s.ProjectPath("p"), ".upload-main-gone")
	if err := s.CommitVersion("p", "main", missing); err == nil {
		t.Fatal("CommitVersion succeeded without anything to commit")
	}

	got, err := os.ReadFile(filepath.Join(vp, "index.html"))
	if err != nil || string(got) != "old" {
		t.Errorf("index.html = %q, %v; the previous upload must be put back", got, err)
	}
	if names := projectEntries(t, s, "p"); len(names) != 1 || names[0] != "main" {
		t.Errorf("project directory holds %v, want only the version", names)
	}
}
