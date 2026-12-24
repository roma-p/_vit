package fsutil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	testutils "vit/internal/testhelpers"
)

func TestCheckPathIsVitRepoOk(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_repo_path_vit_repo_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"path/to/ok/.vit"})

	s := CheckPathIsVitRepo(filepath.Join(tempDir, "path/to/ok"))
	testutils.AssertEqual(t, s, true)
}

func TestCheckPathIsVitRepoNonExistent(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_repo_path_non_existent_*")
	defer cleanup()

	s := CheckPathIsVitRepo(filepath.Join(tempDir, "does/not/exist"))
	testutils.AssertEqual(t, s, false)
}

func TestCheckPathIsVitRepoFileNotDir(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_repo_path_file_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"path/to/repo"})

	vitFilePath := filepath.Join(tempDir, "path/to/repo/.vit")
	testutils.CreateFile(t, vitFilePath, "not a directory")

	s := CheckPathIsVitRepo(filepath.Join(tempDir, "path/to/repo"))
	testutils.AssertEqual(t, s, false)
}

func TestFindVitRootFromPathDirectRepo(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_find_repo_direct_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"repo/.vit"})

	repoPath, relativePath, err := FindVitRootFromPath(filepath.Join(tempDir, "repo"), false)

	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, repoPath, filepath.Join(tempDir, "repo"))
	testutils.AssertEqual(t, relativePath, "")
}

func TestFindVitRootFromPathNestedPath(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_find_repo_nested_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"repo/.vit", "repo/subdir/deep/path"})

	repoPath, relativePath, err := FindVitRootFromPath(
		filepath.Join(tempDir, "repo/subdir/deep/path"),
		false,
	)

	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, repoPath, filepath.Join(tempDir, "repo"))
	testutils.AssertEqual(t, relativePath, "subdir/deep/path")
}

func TestFindVitRootFromPathNotFound(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_find_repo_not_found_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"not/a/repo"})

	_, _, err := FindVitRootFromPath(filepath.Join(tempDir, "not/a/repo"), false)

	testutils.AssertError(t, err)
}

func TestFindVitRootFromPathNonExistentIgnore(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_find_repo_ignore_*")
	defer cleanup()
	testutils.CreateDirectories(t, tempDir, []string{"repo/.vit"})

	repoPath, relativePath, err := FindVitRootFromPath(
		filepath.Join(tempDir, "repo/does/not/exist"),
		true,
	)

	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, repoPath, filepath.Join(tempDir, "repo"))
	testutils.AssertEqual(t, relativePath, "does/not/exist")
}

func TestFindVitRootFromPathNonExistentNoIgnore(t *testing.T) {
	tempDir, cleanup := testutils.TempDir(t, "test_find_repo_no_ignore_*")
	defer cleanup()

	_, _, err := FindVitRootFromPath(
		filepath.Join(tempDir, "does/not/exist"),
		false,
	)

	testutils.AssertError(t, err)
}

func TestFindVitRepoSeesAPathThatShowsUpAMomentLater(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(PathOS(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	asset := PathOS(repo, "asset")
	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = os.Mkdir(asset, 0o755)
	}()

	got, rel, err := FindVitRootFromPath(asset, false)
	if err != nil || rel != "asset" {
		t.Fatalf("got %q %q %v", got, rel, err)
	}
}

func TestFindVitRepoKeepsTheCause(t *testing.T) {
	_, _, err := FindVitRootFromPath(PathOS(t.TempDir(), "missing"), false)
	if err == nil || !IsNotExist(err) || !strings.Contains(err.Error(), "no vit repo path found") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveUserPathReadsFromTheCwdOrTheRepoRoot(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(PathOS(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	shot := PathOS(repo, "shot")
	if err := os.MkdirAll(shot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(shot)
	root, err := AbsOS(repo)
	if err != nil {
		t.Fatal(err)
	}
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"render/beauty":        PathOS(here, "render", "beauty"),
		":/render/beauty":      PathOS(root, "render", "beauty"),
		":/lib@branch=base":    PathOS(root, "lib@branch=base"),
		PathOS(root, "x", "y"): PathOS(root, "x", "y"),
	}
	if os.PathSeparator == '\\' {
		cases[`:\render\beauty`] = PathOS(root, "render", "beauty")
	}
	for in, want := range cases {
		got, err := ResolveUserPath(context.Background(), in)
		if err != nil || PathInternal(got) != PathInternal(want) {
			t.Errorf("%s = %s (%v), want %s", in, got, err, want)
		}
	}
}

// The working directory given to a context is read in place of the process's: relative paths and :/
// paths are resolved from it.
func TestResolveUserPathReadsFromTheWorkDirOfTheContext(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(PathOS(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	shot := PathOS(repo, "shot")
	if err := os.MkdirAll(shot, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	ctx := WithWorkDir(context.Background(), shot)

	for in, want := range map[string]string{
		"render/beauty":   PathOS(shot, "render", "beauty"),
		":/render/beauty": PathOS(repo, "render", "beauty"),
	} {
		got, err := ResolveUserPath(ctx, in)
		if err != nil || PathInternal(got) != PathInternal(want) {
			t.Errorf("%s = %s (%v), want %s", in, got, err, want)
		}
	}
}
