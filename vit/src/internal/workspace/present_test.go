package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestManyFilesInSubdirsArePresentedAsLinks(t *testing.T) {
	blob, ws := filepath.Join(t.TempDir(), "blob"), filepath.Join(t.TempDir(), "ws")
	for i := range 500 {
		p := filepath.Join(blob, fmt.Sprintf("d%d/e%d/f%03d", i%5, i%3, i))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fmt.Sprint(i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := newHardlinkPresenter(nopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	if err := presentFromBlobDir(context.Background(), ws, blob, true, p); err != nil {
		t.Fatal(err)
	}

	n := 0
	err = filepath.WalkDir(blob, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(blob, path)
		src, _ := os.Stat(path)
		dst, err := os.Stat(filepath.Join(ws, rel))
		if err != nil || !os.SameFile(src, dst) || dst.Mode().Perm()&0o222 != 0 {
			t.Fatalf("%s: not presented as a read-only link (%v)", rel, err)
		}
		n++
		return nil
	})
	if err != nil || n != 500 {
		t.Fatalf("walked %d files: %v", n, err)
	}
}

type nopLogger struct{}

func (nopLogger) Debug(string, ...any) {}
func (nopLogger) Info(string, ...any)  {}
