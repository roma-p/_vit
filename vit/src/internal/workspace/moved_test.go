package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// A folder whose files are not all the commit's is not taken whole: its files that are the commit's are
// taken one by one, a file written since the commit stays on the branch, and what is not taken is left to
// be presented from the blob.
func TestAFolderWithAFileNotCommittedIsTakenFileByFile(t *testing.T) {
	root := t.TempDir()
	blobRoot, branch, snapshot := filepath.Join(root, "blob"), filepath.Join(root, "branch"), filepath.Join(root, "snapshot")
	content := &types.ContentNode{Children: []*types.ContentNode{{Name: "img", Files: []*types.ContentNodeFile{
		{Name: "a.exr", BlobTarget: "c/img/a.exr"},
		{Name: "b.exr", BlobTarget: "c/img/b.exr"},
	}}}}
	for _, name := range []string{"a.exr", "b.exr"} {
		write(t, filepath.Join(blobRoot, "c", "img", name), "committed")
	}
	if err := os.MkdirAll(filepath.Join(branch, "img"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(blobRoot, "c", "img", "a.exr"), filepath.Join(branch, "img", "a.exr")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(branch, "img", "b.exr"), "written since the commit")

	taken := takeMovedOut(context.Background(), content, blobRoot, snapshot, &MovedOut{Workspace: branch, Dirs: []string{"img"}})

	if !taken["img/a.exr"] || taken["img/b.exr"] || taken["img"] {
		t.Fatalf("taken: %v, want img/a.exr only", taken)
	}
	if !fsutil.IsSameFile(filepath.Join(snapshot, "img", "a.exr"), filepath.Join(blobRoot, "c", "img", "a.exr")) {
		t.Error("the committed file is not in the presentation")
	}
	if got, err := os.ReadFile(filepath.Join(branch, "img", "b.exr")); err != nil || string(got) != "written since the commit" {
		t.Errorf("the file written since the commit left the branch: %q (%v)", got, err)
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}
