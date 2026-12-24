package fsutil

import (
	"path/filepath"
	"testing"

	"vit/internal/types"
)

func TestHardlinksAreCheckedInTheDirectoryGiven(t *testing.T) {
	if err := CheckHardlinkIn(t.TempDir()); err != nil {
		t.Fatalf("hard links in a temp dir: %v", err)
	}
	err := CheckHardlinkIn(filepath.Join(t.TempDir(), "none"))
	if !types.IsErrCode(err, types.ErrHardlinkNotSupported) {
		t.Fatalf("hard links in a directory that does not exist: %v, want %s", err, types.ErrHardlinkNotSupported)
	}
}
