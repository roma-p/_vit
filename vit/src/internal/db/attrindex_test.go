package db

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

func TestAttrIndexBuildsOneShardPerKey(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u2", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	writeNode(t, repo, "u3", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})
	writeNode(t, repo, "d1", types.TreeNodeTypeDir, map[string]string{"task": "mod"})
	removed := writeNode(t, repo, "u4", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	_ = removed.RemoveAttr("task", "bob", time.Now())
	writeNodeData(t, repo, removed)

	shards := mustShards(t, repo, "task", "seq")

	if want := map[string][]string{"mod": {"u1", "u2"}, "anim": {"u3"}}; !maps.EqualFunc(shards["task"].Values, want, slices.Equal) {
		t.Fatalf("task = %v", shards["task"].Values)
	}
	if want := map[string][]string{"20": {"u2"}}; !maps.EqualFunc(shards["seq"].Values, want, slices.Equal) {
		t.Fatalf("seq = %v", shards["seq"].Values)
	}
}

func TestAttrIndexCursorIsTheHistoryHeadAtBuild(t *testing.T) {
	repo := t.TempDir()
	if err := history.Record(context.Background(), repo, "", types.HistoryEntry{UID: "e1"}); err != nil {
		t.Fatal(err)
	}
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	head, err := history.Head(repo)
	if err != nil {
		t.Fatal(err)
	}

	shards := mustShards(t, repo, "task", "never_set")

	for k, s := range shards {
		if !maps.Equal(s.Cursor, head) {
			t.Fatalf("%s cursor = %v, want %v", k, s.Cursor, head)
		}
	}
	if len(shards["never_set"].Values) != 0 {
		t.Fatalf("never_set = %v", shards["never_set"].Values)
	}
}

func TestAttrIndexLoadsAShardOnce(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	idx := NewAttrIndex(repo)
	first, err := idx.get(context.Background(), []string{"task"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pathAttrShard(repo, "task")); err != nil {
		t.Fatal(err)
	}

	again, err := idx.get(context.Background(), []string{"task", "task"})
	if err != nil {
		t.Fatal(err)
	}
	if again["task"] != first["task"] {
		t.Fatalf("task reloaded: %v", again["task"].Values)
	}
}

func TestAttrIndexIsNotRebuiltOnceBuilt(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	mustShards(t, repo, "task")
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})

	if got := mustShards(t, repo, "task")["task"].Values; got["mod"] == nil {
		t.Fatalf("rebuilt: %v", got)
	}
}

func TestAttrIndexRebuildRemovesStaleShards(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	stale := pathAttrShard(repo, "old")
	if err := fsutil.NewJSONHandlerFromPath(stale, &attrShard{}).Write(); err != nil {
		t.Fatal(err)
	}

	mustShards(t, repo, "task")

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale shard kept: %v", err)
	}
	if _, err := os.Stat(pathAttrIndexBuild(repo)); err != nil {
		t.Fatalf("build marker: %v", err)
	}
}

func TestAttrIndexRefreshSeesChangesAfterTheBuild(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	writeNode(t, repo, "u2", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	mustShards(t, repo, "task", "seq")

	writeNode(t, repo, "u3", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	recordAttr(t, repo, "u3", "task")
	writeNode(t, repo, "u2", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})
	recordAttr(t, repo, "u2", "task")
	writeNode(t, repo, "d1", types.TreeNodeTypeDir, map[string]string{"task": "mod"})
	recordAttr(t, repo, "d1", "task")
	n := writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20", "variant": "a"})
	_ = n.RemoveAttr("seq", "bob", time.Now())
	writeNodeData(t, repo, n)
	recordAttr(t, repo, "u1", "seq", "variant")

	got := mustShards(t, repo, "task", "seq", "variant")

	if want := map[string][]string{"mod": {"u1", "u3"}, "anim": {"u2"}}; !maps.EqualFunc(got["task"].Values, want, slices.Equal) {
		t.Fatalf("task = %v", got["task"].Values)
	}
	if len(got["seq"].Values) != 0 {
		t.Fatalf("seq = %v", got["seq"].Values)
	}
	if want := map[string][]string{"a": {"u1"}}; !maps.EqualFunc(got["variant"].Values, want, slices.Equal) {
		t.Fatalf("variant = %v", got["variant"].Values)
	}
	head, _ := history.Head(repo)
	disk, err := readAttrShard(repo, "task", 1)
	if err != nil || !maps.Equal(disk.Cursor, head) || !maps.EqualFunc(disk.Values, got["task"].Values, slices.Equal) {
		t.Fatalf("not stored at the head %v: %+v %v", head, disk, err)
	}
}

func TestAttrIndexRefreshOnlyAdvancesTheAskedShards(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	built := mustShards(t, repo, "seq")["seq"].Cursor
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "30"})
	recordAttr(t, repo, "u1", "seq")

	mustShards(t, repo, "task")

	disk, err := readAttrShard(repo, "seq", 1)
	if err != nil || !maps.Equal(disk.Cursor, built) || disk.Values["20"] == nil {
		t.Fatalf("seq advanced: %+v %v", disk, err)
	}
	if got := mustShards(t, repo, "seq")["seq"].Values; got["30"] == nil || got["20"] != nil {
		t.Fatalf("seq = %v", got)
	}
}

func TestAttrIndexRefreshInMemoryForTheSameIndex(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	idx := NewAttrIndex(repo)
	if _, err := idx.get(context.Background(), []string{"task"}); err != nil {
		t.Fatal(err)
	}
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})
	recordAttr(t, repo, "u1", "task")

	got, err := idx.get(context.Background(), []string{"task"})
	if err != nil || got["task"].Values["anim"] == nil {
		t.Fatalf("task = %v %v", got["task"].Values, err)
	}
}

func TestAttrIndexRefreshShardsAtDifferentCursors(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	mustShards(t, repo, "task", "seq")
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "30"})
	recordAttr(t, repo, "u1", "seq")
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim", "seq": "30"})
	recordAttr(t, repo, "u1", "task")
	mustShards(t, repo, "task")

	got := mustShards(t, repo, "task", "seq")

	if got["task"].Values["anim"] == nil || got["seq"].Values["30"] == nil || got["seq"].Values["20"] != nil {
		t.Fatalf("task = %v, seq = %v", got["task"].Values, got["seq"].Values)
	}
	if !maps.Equal(got["task"].Cursor, got["seq"].Cursor) {
		t.Fatalf("cursors differ: %v %v", got["task"].Cursor, got["seq"].Cursor)
	}
}

func TestAttrIndexRefreshIsIdempotent(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	recordAttr(t, repo, "u1", "task")
	recordAttr(t, repo, "u1", "task")
	idx := &AttrIndex{repoPath: repo}
	s := &attrShard{Values: map[string][]string{"anim": {"u1"}}}

	for range 2 {
		s.Cursor = nil
		if err := idx.refreshShardsFromHistory(map[string]*attrShard{"task": s}); err != nil {
			t.Fatal(err)
		}
	}
	if want := map[string][]string{"mod": {"u1"}}; !maps.EqualFunc(s.Values, want, slices.Equal) {
		t.Fatalf("task = %v", s.Values)
	}
}

func TestOldestCursor(t *testing.T) {
	pos := func(seg string, line int) history.Position { return history.Position{Segment: seg, Line: line} }
	shards := map[string]*attrShard{
		"a": {Cursor: history.Cursor{"paris": pos("seg-000002.jsonl", 1), "tokyo": pos("seg-000001.jsonl", 9)}},
		"b": {Cursor: history.Cursor{"paris": pos("seg-000001.jsonl", 7)}},
		"c": {Cursor: history.Cursor{"paris": pos("seg-000001.jsonl", 3)}},
	}
	want := history.Cursor{"paris": pos("seg-000001.jsonl", 3), "tokyo": {}}
	if got := oldestCursor(shards); !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestAttrShardIsStoredAsSortedRows(t *testing.T) {
	repo := t.TempDir()
	s := &attrShard{Cursor: history.Cursor{"paris": {Segment: "seg-000001.jsonl", Line: 2}}, Values: map[string][]string{"mod": {"u1", "u3"}, "rig": {"u4"}, "anim": {"u2"}, "lay": {"u5"}, "cfx": {"u6"}}}
	if err := writeAttrShard(repo, "task", s); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pathAttrShard(repo, "task"))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"cursor":{"paris":{"segment":"seg-000001.jsonl","line":2}},"values":[["anim","u2"],["cfx","u6"],["lay","u5"],["mod","u1","u3"],["rig","u4"]]}` + "\n"; string(data) != want {
		t.Fatalf("stored = %s", data)
	}
	got, err := readAttrShard(repo, "task", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(got.Cursor, s.Cursor) || !maps.EqualFunc(got.Values, s.Values, slices.Equal) {
		t.Fatalf("read back = %+v", got)
	}
}

func TestAttrIndexInTheOldFormatIsRebuilt(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1abcdef", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	for path, content := range map[string]string{
		pathAttrIndexBuild(repo):    `{"cursor":{}}`,
		pathAttrShard(repo, "task"): `{"cursor":{},"values":{"anim":["u1abcdef"]}}`,
	} {
		if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if got := mustShards(t, repo, "task")["task"].Values; !maps.EqualFunc(got, map[string][]string{"mod": {"u1abcdef"}}, slices.Equal) {
		t.Fatalf("values = %v", got)
	}
}

func TestAttrIndexRebuildsALostShardInsteadOfEmptyingIt(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	mustShards(t, repo, "task", "seq")
	if err := os.Remove(pathAttrShard(repo, "task")); err != nil {
		t.Fatal(err)
	}

	if got := mustShards(t, repo, "task")["task"].Values; !maps.EqualFunc(got, map[string][]string{"mod": {"u1"}}, slices.Equal) {
		t.Fatalf("values = %v", got)
	}
	disk, err := readAttrShard(repo, "task", 1)
	if err != nil || disk == nil || !slices.Equal(disk.Values["mod"], []string{"u1"}) {
		t.Fatalf("disk = %+v (%v)", disk, err)
	}
}

func TestAttrIndexUnknownKeyStartsEmptyWithoutRebuilding(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	mustShards(t, repo, "task")
	before, err := os.ReadFile(pathAttrIndexBuild(repo))
	if err != nil {
		t.Fatal(err)
	}

	if got := mustShards(t, repo, "variant")["variant"].Values; len(got) != 0 {
		t.Fatalf("variant = %v", got)
	}
	if after, _ := os.ReadFile(pathAttrIndexBuild(repo)); string(after) != string(before) {
		t.Fatalf("index rebuilt for an unknown key:\n%s\n%s", before, after)
	}
}

func TestAttrIndexRefreshKeepsANodeBeingReplaced(t *testing.T) {
	repo := t.TempDir()
	n := writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	mustShards(t, repo, "task")
	recordAttr(t, repo, "u1", "task")
	if err := os.Remove(treeNodeJSONPath(repo, "u1")); err != nil {
		t.Fatal(err)
	}
	back := make(chan struct{})
	go func() {
		defer close(back)
		time.Sleep(10 * time.Millisecond)
		data, _ := json.Marshal(n)
		_ = os.WriteFile(treeNodeJSONPath(repo, "u1"), data, 0o644)
	}()

	got := mustShards(t, repo, "task")["task"].Values
	<-back
	if !maps.EqualFunc(got, map[string][]string{"mod": {"u1"}}, slices.Equal) {
		t.Fatalf("values = %v", got)
	}
}

func TestReadConfirmedSeesAFileBackMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.json")
	if v, err := readAttrIndexFileTries[map[string]string](path, 1); v != nil || err != nil {
		t.Fatalf("single read = %v %v", v, err)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = os.WriteFile(path, []byte(`{"a":"b"}`), 0o644)
	}()
	v, err := readAttrIndexFileTries[map[string]string](path, 3)
	if err != nil || v == nil || (*v)["a"] != "b" {
		t.Fatalf("confirmed read = %v %v", v, err)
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
	path := treeNodeJSONPath(repo, n.ID)
	if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustShards(t *testing.T, repo string, keys ...string) map[string]*attrShard {
	t.Helper()
	shards, err := NewAttrIndex(repo).get(context.Background(), keys)
	if err != nil {
		t.Fatal(err)
	}
	return shards
}

// recordAttr records the intent of an attribute change on node uid, followed by its done outcome.
func recordAttr(t *testing.T, repo, uid string, keys ...string) {
	t.Helper()
	e := attrIntent(uid, keys...)
	recordEntry(t, repo, e)
	recordEntry(t, repo, types.HistoryEntry{Done: e.UID})
}

func attrIntent(uid string, keys ...string) types.HistoryEntry {
	e := types.HistoryEntry{
		UID:     fsutil.GenerateUID(8),
		NodeID:  uid,
		Changes: []types.StoreChange{{Kind: types.StoreKindTreeNode, ID: uid}},
	}
	for _, k := range keys {
		e.Attrs = append(e.Attrs, types.AttrChange{Key: k})
	}
	return e
}

func recordEntry(t *testing.T, repo string, e types.HistoryEntry) {
	t.Helper()
	if err := history.Record(context.Background(), repo, "", e); err != nil {
		t.Fatal(err)
	}
}

func taskValues(t *testing.T, repo string) map[string][]string {
	t.Helper()
	return mustShards(t, repo, "task")["task"].Values
}

// A shard whose values did not change keeps its file and its older cursor: rewriting ~2 MB at 50k assets
// to move a cursor costs more than replaying the entries next time.
func TestAttrIndexRefreshKeepsTheFileOfAnUnchangedShard(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	built := mustShards(t, repo, "task")["task"].Cursor

	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "30"})
	recordAttr(t, repo, "u1", "seq", "task")
	if err := history.Record(context.Background(), repo, "", types.HistoryEntry{UID: "meta"}); err != nil {
		t.Fatal(err)
	}

	if got := mustShards(t, repo, "task")["task"].Values; got["mod"] == nil {
		t.Fatalf("task = %v", got)
	}
	disk, err := readAttrShard(repo, "task", 1)
	if err != nil || !maps.Equal(disk.Cursor, built) {
		t.Fatalf("an unchanged shard was rewritten: %+v %v", disk, err)
	}
}

// Past attrShardRewriteLag entries behind, the file is rewritten anyway, so the replay stays short.
func TestAttrIndexRefreshRewritesAShardLaggingTooFar(t *testing.T) {
	repo := t.TempDir()
	lag := attrShardRewriteLag
	attrShardRewriteLag = 3
	t.Cleanup(func() { attrShardRewriteLag = lag })
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	built := mustShards(t, repo, "task")["task"].Cursor
	for range 3 {
		if err := history.Record(context.Background(), repo, "", types.HistoryEntry{UID: "meta"}); err != nil {
			t.Fatal(err)
		}
	}

	mustShards(t, repo, "task")

	head, _ := history.Head(repo)
	disk, err := readAttrShard(repo, "task", 1)
	if err != nil || maps.Equal(disk.Cursor, built) || !maps.Equal(disk.Cursor, head) {
		t.Fatalf("a shard lagging too far was not rewritten: %+v %v", disk, err)
	}
}

// An intent without outcome may still be writing: its node is read anyway, and the cursor stays before
// it until its outcome comes.
func TestAttrIndexRefreshHoldsAnIntentUntilItsOutcome(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})
	mustShards(t, repo, "task")
	e := attrIntent("u1", "task")
	recordEntry(t, repo, e)
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})

	held := mustShards(t, repo, "task")["task"]
	heldHead, _ := history.Head(repo)
	if held.Values["mod"] == nil || !maps.Equal(held.Cursor, heldHead) {
		t.Fatalf("an intent without outcome: values %v, cursor %v, want held at %v", held.Values, held.Cursor, heldHead)
	}

	recordEntry(t, repo, types.HistoryEntry{Done: e.UID})
	released := mustShards(t, repo, "task")["task"]
	head, _ := history.Head(repo)
	if released.Values["mod"] == nil || !maps.Equal(released.Cursor, head) {
		t.Fatalf("after its outcome: values %v, cursor %v, head %v", released.Values, released.Cursor, head)
	}
}

// Every asked key of a changed node is read again, not only the keys its intent names.
func TestAttrIndexRefreshReadsEveryAskedKeyOfAChangedNode(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim", "seq": "10"})
	mustShards(t, repo, "task", "seq")
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod", "seq": "20"})
	recordAttr(t, repo, "u1")

	got := mustShards(t, repo, "task", "seq")
	if got["task"].Values["mod"] == nil || got["seq"].Values["20"] == nil {
		t.Fatalf("task %v seq %v", got["task"].Values, got["seq"].Values)
	}
}

// A rebuild reads the nodes as they are: an intent without outcome at that moment may write its node
// after, so the rebuilt index keeps its cursor before it and sees the change once written.
func TestAttrIndexRebuildSeesAWriteLandingAfterIt(t *testing.T) {
	repo := t.TempDir()
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "anim"})
	e := attrIntent("u1", "task")
	recordEntry(t, repo, e)

	if got := taskValues(t, repo); got["anim"] == nil {
		t.Fatalf("rebuilt: %v", got)
	}
	writeNode(t, repo, "u1", types.TreeNodeTypeAsset, map[string]string{"task": "mod"})
	recordEntry(t, repo, types.HistoryEntry{Done: e.UID})

	if got := taskValues(t, repo); got["mod"] == nil || got["anim"] != nil {
		t.Fatalf("a write landing after the rebuild was missed: %v", got)
	}
}
