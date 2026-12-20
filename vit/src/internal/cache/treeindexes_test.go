package cache

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/history"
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
	c := NewTreeIndexes(NewAssets())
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
	c := NewTreeIndexes(NewAssets())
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
	c := NewTreeIndexes(NewAssets())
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

// A client following the history in memory does not write the file again after each change, as every
// client following the repo would: only once it lags RewriteLag entries behind.
func TestTreeIndexesWriteTheFileOnlyOnceItLagsTooFar(t *testing.T) {
	lag := RewriteLag
	RewriteLag = 4
	t.Cleanup(func() { RewriteLag = lag })
	repo := newCachedRepo(t)
	c := NewTreeIndexes(NewAssets())
	if _, err := c.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	fileCursor := func() history.Cursor {
		t.Helper()
		idx, err := readTreeIndex(repo)
		if err != nil {
			t.Fatal(err)
		}
		return idx.Cursor
	}
	written := fileCursor()

	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u1abcdef")
	got, err := c.Get(context.Background(), repo)
	if err != nil || len(got.PathToID) != 1 {
		t.Fatalf("followed: %v (%v)", got, err)
	}
	if !maps.Equal(fileCursor(), written) {
		t.Fatal("the file was written after one change followed in memory")
	}

	writeNode(t, repo, "u2abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u2abcdef")
	if _, err := c.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if maps.Equal(fileCursor(), written) {
		t.Fatal("the file was not written once RewriteLag entries behind")
	}
}

// A client following the repo reads the parents of a node that no intent names: its version gets the
// node at its path.
func TestTreeIndexesReadTheParentsNoIntentNames(t *testing.T) {
	repo := newCachedRepo(t)
	c := NewTreeIndexes(NewAssets())
	if _, err := c.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	writeNodeData(t, repo, &types.TreeNode{ID: "seqaaaaa", Name: "seq", Type: types.TreeNodeTypeDir})
	treeNodeUnder(t, repo, "animaaaa", "anim", "seqaaaaa", types.TreeNodeTypeAsset)

	index, err := c.Get(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"seqaaaaa": "seq", "animaaaa": "seq/anim"}
	if got := indexedPaths(index); !maps.Equal(got, want) {
		t.Fatalf("paths %v, want %v", got, want)
	}
}
