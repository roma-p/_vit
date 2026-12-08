package db

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vit/internal/history"
)

func TestACacheFileIsReadBackWithItsCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.json")
	cursor := history.Cursor{"local/03": {Segment: "seg-000001.jsonl", Line: 2, Offset: 40}}
	if err := writeCacheFile(path, &cacheFile[[]string]{Format: 1, Cursor: cursor, Data: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}

	got, err := readCacheFile[[]string](path, 1, 1)
	if err != nil || !maps.Equal(got.Cursor, cursor) || !slices.Equal(got.Data, []string{"a", "b"}) {
		t.Fatalf("read %+v (%v)", got, err)
	}
}

func TestACacheFileMissingUnreadableOrOfAnotherFormatIsToRebuild(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other.json")
	if err := writeCacheFile(other, &cacheFile[[]string]{Format: 2}); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(dir, "unreadable.json")
	if err := os.WriteFile(unreadable, []byte(`{"format":1,`), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{"missing": filepath.Join(dir, "missing.json"), "other format": other, "unreadable": unreadable} {
		if _, err := readCacheFile[[]string](path, 1, 1); !errors.Is(err, errCacheToRebuild) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestACacheRebuiltWhileWaitingForTheLockIsNotBuiltAgain(t *testing.T) {
	repo := t.TempDir()
	lock := filepath.Join(repo, "rebuild.lock")
	built := 0
	build := func(history.Cursor) (string, error) {
		built++
		return "built", nil
	}

	got, err := rebuildCache(context.Background(), repo, lock, func() (string, error) { return "", errCacheToRebuild }, build)
	if err != nil || got != "built" || built != 1 {
		t.Fatalf("to rebuild: got %q, built %d times (%v)", got, built, err)
	}
	got, err = rebuildCache(context.Background(), repo, lock, func() (string, error) { return "rebuilt by another", nil }, build)
	if err != nil || got != "rebuilt by another" || built != 1 {
		t.Fatalf("rebuilt meanwhile: got %q, built %d times (%v)", got, built, err)
	}
}
