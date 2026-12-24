package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

func TestTreeIndexRoundTripsAsSortedRows(t *testing.T) {
	idx := NewTreeIndex()
	idx.AddPath("s20/sh010", "u2", types.TreeNodeTypeAsset)
	idx.AddPath("s20", "u1", types.TreeNodeTypeDir)
	asset := idx.IDToPath["u2"]
	asset.AssetUID, asset.Mount = "a1", "m1"
	idx.IDToPath["u2"] = asset
	idx.Cursor = history.Cursor{"local/03": {Segment: "seg-000001.jsonl", Line: 2}}

	repo := t.TempDir()
	if err := writeTreeIndex(repo, idx); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pathTreeIndex(repo))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"format":1,"cursor":{"local/03":{"segment":"seg-000001.jsonl","line":2}},` +
		`"data":[["u1","dir","s20","",""],["u2","asset","s20/sh010","a1","m1"]]}` + "\n"
	if string(data) != want {
		t.Fatalf("encoded = %s", data)
	}
	got, err := readTreeIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got.IDToPath, idx.IDToPath) || got.PathToID["s20/sh010"] != (TreeIndexEntry{Data: "u2", Type: types.TreeNodeTypeAsset, AssetUID: "a1", Mount: "m1"}) || !maps.Equal(got.Cursor, idx.Cursor) {
		t.Fatalf("decoded = %+v", got)
	}
}

// A row written before mounts, with 4 columns, reads as an entry on master.
func TestATreeIndexRowWithoutAMountIsOnMaster(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(fsutil.DirOS(pathTreeIndex(repo)), 0o755); err != nil {
		t.Fatal(err)
	}
	rows := `{"format":1,"cursor":{},"data":[["u2","asset","s20/sh010","a1"]]}`
	if err := os.WriteFile(pathTreeIndex(repo), []byte(rows), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := readTreeIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.PathToID["s20/sh010"] != (TreeIndexEntry{Data: "u2", Type: types.TreeNodeTypeAsset, AssetUID: "a1"}) {
		t.Fatalf("decoded = %+v", got.PathToID)
	}
}

func TestTreeIndexInTheOldFormatIsRebuilt(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)
	for path, content := range map[string]string{pathTreeIndex(repo): `{"id_to_path":{},"path_to_id":{}}`} {
		if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	idx, err := loadTreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if idx.IDToPath["u1abcdef"].Data != "u1abcdef" {
		t.Fatalf("index = %+v", idx.IDToPath)
	}
	if data, _ := os.ReadFile(pathTreeIndex(repo)); !strings.HasPrefix(string(data), `{"format":1,`) {
		t.Fatalf("rewritten as %s", data)
	}
}

func TestTreeScanSurvivesLocksComingAndGoing(t *testing.T) {
	repo := t.TempDir()
	for _, id := range []string{"u1abcdef", "u2abcdef", "u3abcdef"} {
		writeNode(t, repo, id, types.TreeNodeTypeAsset, nil)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		lock := fsutil.PathOS(fsutil.StoreShardDir(repo, types.StoreKindTreeNode, "u1abcdef"), "."+fsutil.BaseOS(fsutil.StorePath(repo, types.StoreKindTreeNode, "u1abcdef", ".json"))+".lock")
		for {
			select {
			case <-stop:
				return
			default:
				_ = os.Mkdir(lock, 0o755)
				_ = os.WriteFile(fsutil.PathOS(lock, "owner"), nil, 0o644)
				_ = os.RemoveAll(lock)
			}
		}
	}()
	defer func() { close(stop); <-done }()

	for range 2000 {
		paths, err := ScanTreeNodeFiles(repo)
		if err != nil {
			t.Fatal(err)
		}
		if len(paths) != 3 {
			t.Fatalf("paths = %v", paths)
		}
	}
}

// Nodes created while other processes read the index, each with its intent and outcome, are all in it.
func TestTreeIndexFollowsNodesCreatedWhileItIsRead(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	const n = 200
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for i := range n {
			id := fmt.Sprintf("u%03dabcdef", i)
			intent := types.HistoryEntry{UID: fsutil.GenerateUID(8), NodeID: id, Changes: []types.StoreChange{{Kind: types.StoreKindTreeNode, ID: id}}}
			if err := history.Record(context.Background(), repo, "", intent); err != nil {
				t.Error(err)
				return
			}
			data, _ := json.Marshal(types.TreeNode{ID: id, Name: id, Type: types.TreeNodeTypeAsset})
			path := fsutil.StorePath(repo, types.StoreKindTreeNode, id, ".json")
			if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
				t.Error(err)
				return
			}
			if err := os.WriteFile(path, data, 0o644); err != nil {
				t.Error(err)
				return
			}
			if err := history.Record(context.Background(), repo, "", types.HistoryEntry{Done: intent.UID}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	readIndex := func() *TreeIndex {
		idx, err := loadTreeIndex(context.Background(), repo)
		if err != nil {
			t.Error(err)
		}
		return idx
	}
	var readers sync.WaitGroup
	for range 3 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-writerDone:
					return
				default:
					readIndex()
				}
			}
		}()
	}
	readers.Wait()

	if idx := readIndex(); idx == nil || len(idx.IDToPath) != n {
		t.Fatalf("index has %d of %d nodes", len(idx.IDToPath), n)
	}
}

// A new repo has an empty tree index up to date with its empty history: it is never built whole.
func TestAnInitialisedTreeIndexIsNotRebuilt(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)

	idx, err := loadTreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.IDToPath) != 0 || idx.Cursor == nil {
		t.Fatalf("an initialised index was built whole: %+v", idx)
	}
}

// A rebuild keeps the head of the history, taken before the nodes are read.
func TestATreeIndexRebuildKeepsTheHistoryHead(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, nil)
	recordNodeChange(t, repo, "u1abcdef")
	head, err := history.Head(repo)
	if err != nil {
		t.Fatal(err)
	}

	idx, err := loadTreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := readTreeIndex(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.IDToPath) != 1 || !maps.Equal(idx.Cursor, head) || !maps.Equal(stored.Cursor, head) {
		t.Fatalf("rebuilt %+v, stored cursor %v, want the head %v", idx, stored.Cursor, head)
	}
}

// treeNodeUnder writes a node named name under parent (empty: at the root) and records its intent and
// done outcome, as a transaction would.
func treeNodeUnder(t *testing.T, repo, id, name, parent string, typ types.TreeNodeType) {
	t.Helper()
	writeNodeData(t, repo, &types.TreeNode{ID: id, Name: name, ParentID: parent, Type: typ})
	recordNodeChange(t, repo, id)
}

func refreshedTreeIndex(t *testing.T, repo string) *TreeIndex {
	t.Helper()
	idx, err := loadTreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

func indexedPaths(idx *TreeIndex) map[string]string {
	paths := map[string]string{}
	for id, e := range idx.IDToPath {
		paths[id] = e.Data
	}
	return paths
}

func TestTreeIndexFollowsCreatedNodesUnderNewParents(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "sh10aaaa", "sh010", "seqaaaaa", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "animaaaa", "anim", "sh10aaaa", types.TreeNodeTypeAsset)

	idx := refreshedTreeIndex(t, repo)
	want := map[string]string{"seqaaaaa": "seq", "sh10aaaa": "seq/sh010", "animaaaa": "seq/sh010/anim"}
	if got := indexedPaths(idx); !maps.Equal(got, want) || idx.PathToID["seq/sh010/anim"].Data != "animaaaa" {
		t.Fatalf("paths %v, want %v", got, want)
	}
}

// A node whose parents no intent names (an intent missing, or their files not visible yet when the
// intents were read) gets its path from the parents read up the tree.
func TestTreeIndexReadsTheParentsNoIntentNames(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	writeNodeData(t, repo, &types.TreeNode{ID: "seqaaaaa", Name: "seq", Type: types.TreeNodeTypeDir})
	writeNodeData(t, repo, &types.TreeNode{ID: "sh10aaaa", Name: "sh010", ParentID: "seqaaaaa", Type: types.TreeNodeTypeDir})
	treeNodeUnder(t, repo, "animaaaa", "anim", "sh10aaaa", types.TreeNodeTypeAsset)

	idx := refreshedTreeIndex(t, repo)
	want := map[string]string{"seqaaaaa": "seq", "sh10aaaa": "seq/sh010", "animaaaa": "seq/sh010/anim"}
	if got := indexedPaths(idx); !maps.Equal(got, want) {
		t.Fatalf("paths %v, want %v", got, want)
	}
}

// A node whose parent stays missing fails the catch-up rather than index it without a path; the next
// catch-up, the parent visible, indexes both.
func TestTreeIndexWaitsForAParentStillMissing(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "animaaaa", "anim", "seqaaaaa", types.TreeNodeTypeAsset)
	parentFile := fsutil.StorePath(repo, types.StoreKindTreeNode, "seqaaaaa", ".json")
	if err := os.Rename(parentFile, parentFile+".hidden"); err != nil {
		t.Fatal(err)
	}

	if _, err := loadTreeIndex(context.Background(), repo); err == nil {
		t.Fatal("a node indexed without its parent")
	}
	if err := os.Rename(parentFile+".hidden", parentFile); err != nil {
		t.Fatal(err)
	}
	idx := refreshedTreeIndex(t, repo)
	want := map[string]string{"seqaaaaa": "seq", "animaaaa": "seq/anim"}
	if got := indexedPaths(idx); !maps.Equal(got, want) {
		t.Fatalf("paths %v, want %v", got, want)
	}
}

func TestTreeIndexFollowsAMovedNodeAndEverythingUnderIt(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "libaaaaa", "lib", "", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "sh10aaaa", "sh010", "seqaaaaa", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "animaaaa", "anim", "sh10aaaa", types.TreeNodeTypeAsset)
	refreshedTreeIndex(t, repo)

	treeNodeUnder(t, repo, "sh10aaaa", "sh010", "libaaaaa", types.TreeNodeTypeDir)

	idx := refreshedTreeIndex(t, repo)
	if got := indexedPaths(idx); got["sh10aaaa"] != "lib/sh010" || got["animaaaa"] != "lib/sh010/anim" {
		t.Fatalf("paths after the move: %v", got)
	}
	if _, stale := idx.PathToID["seq/sh010/anim"]; stale {
		t.Fatalf("the former path is still indexed: %v", idx.PathToID)
	}
}

func TestTreeIndexForgetsARemovedNodeAndEverythingUnderIt(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "sh10aaaa", "sh010", "seqaaaaa", types.TreeNodeTypeDir)
	treeNodeUnder(t, repo, "animaaaa", "anim", "sh10aaaa", types.TreeNodeTypeAsset)
	refreshedTreeIndex(t, repo)

	if err := os.Remove(fsutil.StorePath(repo, types.StoreKindTreeNode, "sh10aaaa", ".json")); err != nil {
		t.Fatal(err)
	}
	recordNodeChange(t, repo, "sh10aaaa")

	idx := refreshedTreeIndex(t, repo)
	if got := indexedPaths(idx); !maps.Equal(got, map[string]string{"seqaaaaa": "seq"}) || len(idx.PathToID) != 1 {
		t.Fatalf("paths after the removal: %v, %v", got, idx.PathToID)
	}
}

// A refresh that changes no row does not write the file again.
func TestTreeIndexUnchangedIsNotWrittenAgain(t *testing.T) {
	repo := t.TempDir()
	if err := InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	refreshedTreeIndex(t, repo)
	before, _ := os.Stat(pathTreeIndex(repo))

	treeNodeUnder(t, repo, "seqaaaaa", "seq", "", types.TreeNodeTypeDir)
	refreshedTreeIndex(t, repo)

	after, _ := os.Stat(pathTreeIndex(repo))
	if !os.SameFile(before, after) {
		t.Fatal("a refresh changing no row wrote the index again")
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func writeNode(t *testing.T, repo, id string, typ types.TreeNodeType, attrs map[string]string) *types.TreeNode {
	t.Helper()
	n := &types.TreeNode{ID: id, Name: id, Type: typ}
	for k, v := range attrs {
		n.SetAttr(k, v, "alice", time.Now())
	}
	writeNodeData(t, repo, n)
	return n
}

func writeNodeData(t *testing.T, repo string, n *types.TreeNode) {
	t.Helper()
	b, err := json.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	path := fsutil.StorePath(repo, types.StoreKindTreeNode, n.ID, ".json")
	if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// recordNodeChange records the intent of a change of node uid, followed by its done outcome.
func recordNodeChange(t *testing.T, repo, uid string) {
	t.Helper()
	e := types.HistoryEntry{UID: fsutil.GenerateUID(8), NodeID: uid, Changes: []types.StoreChange{{Kind: types.StoreKindTreeNode, ID: uid}}}
	for _, entry := range []types.HistoryEntry{e, {Done: e.UID}} {
		if err := history.Record(context.Background(), repo, "", entry); err != nil {
			t.Fatal(err)
		}
	}
}
