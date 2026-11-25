package fsutil

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func replayRename(t *testing.T, done bool) {
	t.Helper()
	renameFn = func(oldpath, newpath string) error {
		if done {
			if err := os.Rename(oldpath, newpath); err != nil {
				return err
			}
		}
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.ENOENT}
	}
	t.Cleanup(func() { renameFn = os.Rename })
}

func writeAtomic(path, data string) error {
	return WriteFileAtomic(path, 0o644, func(f *os.File) error {
		_, err := f.WriteString(data)
		return err
	})
}

func TestWriteFileAtomicSurvivesAReplayedRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	if err := writeAtomic(path, "v1"); err != nil {
		t.Fatal(err)
	}
	replayRename(t, true)

	if err := writeAtomic(path, "v2"); err != nil {
		t.Fatalf("replayed rename reported as a failure: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "v2" {
		t.Fatalf("content = %q", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("left: %v", names(entries))
	}
}

func TestWriteFileAtomicStillFailsWhenTheRenameDidNotHappen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	if err := writeAtomic(path, "v1"); err != nil {
		t.Fatal(err)
	}
	replayRename(t, false)

	if err := writeAtomic(path, "v2"); err == nil {
		t.Fatal("a rename that did not happen reported as a success")
	}
	if data, _ := os.ReadFile(path); string(data) != "v1" {
		t.Fatalf("content = %q", data)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("left: %v", names(entries))
	}
}

func TestRemoveFileAtomicSurvivesAReplayedRename(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	if err := os.WriteFile(path, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	replayRename(t, true)

	if err := RemoveFileAtomic(path); err != nil {
		t.Fatalf("replayed rename reported as a failure: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 0 {
		t.Fatalf("left: %v", names(entries))
	}
}
