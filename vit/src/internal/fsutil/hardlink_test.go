package fsutil

import (
	"path/filepath"
	"testing"
)

func TestHardlinksAreCheckedInTheDirectoryGiven(t *testing.T) {
	if err := CheckHardlinkIn(t.TempDir()); err != nil {
		t.Fatalf("hard links in a temp dir: %v", err)
	}
	if err := CheckHardlinkIn(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("hard links checked in a directory that does not exist")
	}
}
