package sqlite

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestListLocalProjects(t *testing.T) {
	home := filepath.Join(t.TempDir(), "custom-home")

	// Missing directory must return empty slice and create nothing.
	projects, err := listLocalProjects(home)
	if err != nil {
		t.Fatalf("ListLocalProjects missing dir: %v", err)
	}
	if len(projects) != 0 {
		t.Fatalf("ListLocalProjects = %v, want empty", projects)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("expected %s not to exist after ListLocalProjects, stat err=%v", home, err)
	}

	// Populate valid projects, an empty dir, and an invalid dir name.
	for _, name := range []string{"beta", "alpha"} {
		dbPath, err := ProjectDB(home, name)
		if err != nil {
			t.Fatalf("ProjectDB(%q): %v", name, err)
		}
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(projectsDir(home), "empty-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projectsDir(home), ".hidden"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectsDir(home), ".hidden", "board.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll(filepath.Join(projectsDir(home), "CON"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projectsDir(home), "CON", "board.db"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got, err := listLocalProjects(home)
	if err != nil {
		t.Fatalf("ListLocalProjects: %v", err)
	}
	want := []string{"alpha", "beta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListLocalProjects = %v, want %v", got, want)
	}
}

func TestInvalidStorageHome(t *testing.T) {
	for _, home := range []string{"", "  ", "invalid\x00home"} {
		if _, err := ProjectDB(home, "atlas"); err == nil {
			t.Errorf("ProjectDB(%q, atlas) succeeded, want error", home)
		}
		if _, err := listLocalProjects(home); err == nil {
			t.Errorf("listLocalProjects(%q) succeeded, want error", home)
		}
	}
}

func TestProjectDirInvalidNames(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	invalidNames := []string{
		"",
		" ",
		"../escape",
		".hidden",
		"-leading-dash",
		"has/slash",
		"CON",
		"nul.txt",
		"bad\x00name",
		strings.Repeat("a", 65),
	}

	for _, name := range invalidNames {
		if dir, err := projectDir(home, name); err == nil {
			t.Errorf("ProjectDir(%q) = %q, want error", name, dir)
		}
		if db, err := ProjectDB(home, name); err == nil {
			t.Errorf("ProjectDB(%q) = %q, want error", name, db)
		}
	}

	dir, err := projectDir(home, "atlas")
	if err != nil {
		t.Fatalf("ProjectDir(atlas) unexpected error: %v", err)
	}
	if want := filepath.Join(home, "projects", "atlas"); dir != want {
		t.Fatalf("ProjectDir(atlas) = %q, want %q", dir, want)
	}

	// Non-directory entry in projects dir is ignored, and board.db as a directory is skipped.
	if err := os.MkdirAll(filepath.Join(projectsDir(home), "dir-as-db", "board.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectsDir(home), "stray-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := listLocalProjects(home)
	if err != nil {
		t.Fatalf("ListLocalProjects: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("ListLocalProjects = %v, want empty", got)
	}

	// Regular file where projects dir is expected triggers non-ErrNotExist ReadDir error.
	fileHome := filepath.Join(t.TempDir(), "file-home")
	if err := os.MkdirAll(fileHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fileHome, "projects"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = listLocalProjects(fileHome)
	if err == nil {
		t.Fatal("ListLocalProjects with file-as-projects-dir succeeded, want error")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ListLocalProjects with file-as-projects-dir returned ErrNotExist: %v", err)
	}
}

func TestCheckProjectNameCase(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if err := checkProjectNameCase(missingDir, "atlas"); err != nil {
		t.Fatalf("missing dir should be ok, got %v", err)
	}

	projectsDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectsDir, "atlas"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectsDir, "beta"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := checkProjectNameCase(projectsDir, "atlas"); err != nil {
		t.Fatalf("exact case match should be ok, got %v", err)
	}
	if err := checkProjectNameCase(projectsDir, "gamma"); err != nil {
		t.Fatalf("distinct project name should be ok, got %v", err)
	}
	if err := checkProjectNameCase("", "atlas"); err != nil {
		t.Fatalf("empty dir should be ok, got %v", err)
	}
	if err := checkProjectNameCase(projectsDir, ""); err != nil {
		t.Fatalf("empty name should be ok, got %v", err)
	}

	for _, candidate := range []string{"Atlas", "ATLAS", "aTlAs"} {
		err := checkProjectNameCase(projectsDir, candidate)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("checkProjectNameCase(%q) = %v, want os.ErrExist", candidate, err)
		}
		if !strings.Contains(err.Error(), "case mismatch") {
			t.Fatalf("checkProjectNameCase(%q) error %q missing 'case mismatch'", candidate, err.Error())
		}
	}

	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := checkProjectNameCase(notADir, "atlas")
	if err == nil {
		t.Fatal("checkProjectNameCase with file path succeeded, want error")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkProjectNameCase with file path returned ErrNotExist: %v", err)
	}

	// Regular file as a higher ancestor (e.g. ESPERANTO_HOME itself) is also rejected.
	fileHome := filepath.Join(t.TempDir(), "file-home")
	if err := os.WriteFile(fileHome, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := listLocalProjects(fileHome); err == nil {
		t.Fatal("ListLocalProjects with file ancestor succeeded, want error")
	} else if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ListLocalProjects with file ancestor returned ErrNotExist: %v", err)
	}
	if err := checkProjectNameCase(filepath.Join(fileHome, "projects"), "atlas"); err == nil {
		t.Fatal("checkProjectNameCase with file ancestor succeeded, want error")
	} else if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checkProjectNameCase with file ancestor returned ErrNotExist: %v", err)
	}
	if err := checkNotDirAncestor(filepath.Join(t.TempDir(), "missing-a", "missing-b")); err != nil {
		t.Fatalf("checkNotDirAncestor(missing subtree) = %v, want nil", err)
	}
}
