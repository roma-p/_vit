package cache

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/types"
)

func newCachedRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	return repo
}

// Nothing new in the history: every operation gets the same version, without reading the index file.
func TestTreeIndexesGiveTheSameVersionWhenNothingChanged(t *testing.T) {
	repo := newCachedRepo(t)
	c := NewTreeIndexes()
	first, err := c.Get(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pathTreeIndex(repo)); err != nil {
		t.Fatal(err)
	}

	again, err := c.Get(context.Background(), repo)
	if err != nil || again != first {
		t.Fatalf("got another version (%v)", err)
	}
	if _, err := os.Stat(pathTreeIndex(repo)); !os.IsNotExist(err) {
		t.Fatal("the index file was read or rebuilt")
	}
}

// A node changed in the history publishes a new version with it; the version held before stays whole.
func TestTreeIndexesPublishANewVersionAndKeepTheFormerWhole(t *testing.T) {
	repo := newCachedRepo(t)
	c := NewTreeIndexes()
	former, err := c.Get(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u1abcdef")
	next, err := c.Get(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	if next == former || len(next.PathToID) != 1 || len(former.PathToID) != 0 {
		t.Fatalf("former %v, next %v: want the node in a new version only", former.PathToID, next.PathToID)
	}
}

// A version whose cursor points into a history reset is read again, rebuilt from the store: here the
// new history of the same stream is longer than the one the cursor followed, and the node it adds sits
// before the place the cursor was at.
func TestTreeIndexesRebuildAVersionWhoseHistoryWasReset(t *testing.T) {
	repo := newCachedRepo(t)
	c := NewTreeIndexes()
	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u1abcdef")
	if _, err := c.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(repo, ".vit", "history")); err != nil {
		t.Fatal(err)
	}
	writeNode(t, repo, "u2abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u2abcdef")
	recordNodeChange(t, repo, "u1abcdef")

	got, err := c.Get(context.Background(), repo)
	if err != nil || len(got.PathToID) != 2 {
		t.Fatalf("after the history reset: %v (%v)", got, err)
	}
}
