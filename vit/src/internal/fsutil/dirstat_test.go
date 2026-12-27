package fsutil

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDirStatHasEveryFileWithItsStat(t *testing.T) {
	root := t.TempDir()
	want := map[string]int64{}
	for i := range 300 {
		rel := fmt.Sprintf("d%d/e%d/f%03d", i%4, i%3, i)
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, i), 0o644); err != nil {
			t.Fatal(err)
		}
		mtime := time.Unix(int64(1000+i), 0)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		want[rel] = int64(i)
	}
	if err := os.MkdirAll(filepath.Join(root, ".src", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".src", "x", "skipped"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ds, err := NewDirStatFromDir(context.Background(), root, func(rel string, _ bool) bool { return rel == ".src" })
	if err != nil {
		t.Fatal(err)
	}
	if len(ds.Data) != len(want) {
		t.Fatalf("%d files, want %d", len(ds.Data), len(want))
	}
	for rel, size := range want {
		got, ok := ds.Data[rel]
		if !ok || got.Size != size || !got.MTime.Equal(time.Unix(1000+size, 0)) {
			t.Fatalf("%s: %+v, want size %d", rel, got, size)
		}
	}
}
