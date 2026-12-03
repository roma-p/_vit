package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CheckPathIsVitRepo checks if the given path contains a .vit directory.
func CheckPathIsVitRepo(p string) bool {
	var info os.FileInfo
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(20*attempt*attempt) * time.Millisecond)
		}
		if info, err = os.Stat(PathOS(p, ".vit")); err == nil || IsNotExist(err) {
			break
		}
	}
	return err == nil && info.IsDir()
}

// ResolveUserPath makes a path a user gave absolute: from the current directory, or, starting with ":/",
// from the root of the repo holding it.
func ResolveUserPath(p string) (string, error) {
	if len(p) < 2 || p[0] != ':' || (p[1] != '/' && p[1] != '\\') {
		return AbsOS(p)
	}
	rest := p[2:]
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	repo, _, err := FindVitRepoFromPath(cwd, false)
	if err != nil {
		return "", err
	}
	return PathOS(repo, rest), nil
}

// FindVitRepoFromPath walks up the directory tree from path to find a vit repository.
// Returns (repoPath, relativePath, error).
// If ignoreNonExisting is true, it won't check if path exists before walking up.
func FindVitRepoFromPath(path string, ignoreNonExisting bool) (string, string, error) {
	if !ignoreNonExisting {
		if err := statRetry(path); err != nil {
			return "", "", fmt.Errorf("no vit repo path found from: %s: %w", path, err)
		}
	}

	absPath, err := AbsOS(path)
	if err != nil {
		return "", "", fmt.Errorf("failed to get absolute path: %s: %w", path, err)
	}

	currpath := absPath
	for {
		if currpath == string(filepath.Separator) || currpath == "." {
			break
		}
		if CheckPathIsVitRepo(currpath) {
			return currpath, RelativeToRepo(currpath, absPath), nil
		}
		currpath = DirOS(currpath)
	}

	return "", "", fmt.Errorf("no vit repo path found from: %s", path)
}

// RelativeToRepo returns absPath relative to the repo root holding it, as an internal path.
func RelativeToRepo(repoPath, absPath string) string {
	if absPath == repoPath {
		return ""
	}
	relativePath := strings.TrimPrefix(absPath, repoPath+string(filepath.Separator))
	return PathInternal(relativePath)
}

// statRetry stats a path that should exist: on NFS a lookup can fail for a moment (a server
// hiccup, a stale handle while another client replaces an entry), so any error is retried.
func statRetry(path string) error {
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(20*attempt*attempt) * time.Millisecond)
		}
		if _, err = os.Stat(path); err == nil {
			return nil
		}
	}
	return err
}
