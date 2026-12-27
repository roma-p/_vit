package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"vit/internal/types"
)

// /!\ WARNING: vibe coded! probably to rewrite at some point (especially the windows part)

// IsSameFile tells whether the paths a and b name the same file (one inode); false when one cannot be read.
func IsSameFile(a, b string) bool {
	aInfo, err := os.Lstat(a)
	if err != nil {
		return false
	}
	bInfo, err := os.Lstat(b)
	if err != nil {
		return false
	}
	return os.SameFile(aInfo, bInfo)
}

// CheckHardlinkIn reports whether hard links work in dir: the presentation of workspaces needs them on
// every disk a repo stores blobs on.
func CheckHardlinkIn(dir string) error {
	isHardlink, err := testHardlinkCreation(dir)
	if err == nil && !isHardlink {
		err = errors.New("a hard link made there is not the same file as its source")
	}
	if err != nil {
		return types.NewVitError(types.ErrHardlinkNotSupported, []string{"hard links do not work in " + dir + ": " + err.Error()}, []any{"path", dir})
	}
	return nil
}

// testHardlinkCreation tests if we can actually create a hardlink in dir
// by doing a quick test with temporary files.
func testHardlinkCreation(dir string) (bool, error) {
	srcPath := filepath.Join(dir, ".vit-hardlink-test-src")
	dstPath := filepath.Join(dir, ".vit-hardlink-test-dst")

	// Clean up in case previous test files exist
	os.Remove(srcPath)
	os.Remove(dstPath)
	defer os.Remove(srcPath)
	defer os.Remove(dstPath)

	// Create a source file
	if err := os.WriteFile(srcPath, []byte("test"), 0o644); err != nil {
		return false, fmt.Errorf("failed to create test file: %w", err)
	}

	// Try to create a hardlink
	err := os.Link(srcPath, dstPath)
	if err != nil {
		return false, err
	}

	// Verify it's actually a hardlink (same inode)
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return false, err
	}

	dstInfo, err := os.Stat(dstPath)
	if err != nil {
		return false, err
	}

	return os.SameFile(srcInfo, dstInfo), nil
}
