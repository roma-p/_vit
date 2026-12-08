package vit_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"vit/internal/history"
	"vit/internal/types"
)

// intentsOf returns the intents recorded in repo for command, latest first, each followed by its done
// outcome.
func intentsOf(t *testing.T, repo string, command types.VitCommand) []types.HistoryEntry {
	t.Helper()
	entries, err := history.ReadAllSites(repo)
	if err != nil {
		t.Fatal(err)
	}
	done := map[string]bool{}
	for _, e := range entries {
		if e.Done != "" {
			done[e.Done] = true
		}
	}
	var intents []types.HistoryEntry
	for _, e := range entries {
		isIntentOfCommand := !e.IsOutcome() && e.Command == command
		if !isIntentOfCommand {
			continue
		}
		if !done[e.UID] {
			t.Fatalf("intent %s has no done outcome: %+v", e.UID, entries)
		}
		intents = append(intents, e)
	}
	return intents
}

func countChanges(e types.HistoryEntry) map[types.StoreKind]int {
	count := map[types.StoreKind]int{}
	for _, c := range e.Changes {
		count[c.Kind]++
	}
	return count
}

func TestAnAddRecordsItsAssetAndEveryNodeItCreates(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("seq/sq010/sh010"), types.AddRequest{Src: env.fileSrc("a.txt", "A")}))

	intents := intentsOf(t, env.repoPath, types.CommandAdd)
	if len(intents) != 1 {
		t.Fatalf("intents: %+v", intents)
	}
	got := countChanges(intents[0])
	if got[types.StoreKindAsset] != 1 || got[types.StoreKindTreeNode] != 3 || len(got) != 2 {
		t.Fatalf("changes of an add of seq/sq010/sh010: %v", got)
	}
}

func TestBigMetaChangedInTheirDocumentRecordOnlyTheDocument(t *testing.T) {
	env := newVitEnv(t)
	branch := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "A")})).String
	big := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"scene": json.RawMessage(`"` + strings.Repeat(v, 600) + `"`)}
	}
	must(env.MetaSet(ctx, branch, big("a")))
	must(env.MetaSet(ctx, branch, big("b")))

	intents := intentsOf(t, env.repoPath, types.CommandMetaSet)
	if len(intents) != 2 {
		t.Fatalf("intents: %+v", intents)
	}
	latest, first := intents[0], intents[1]
	if got := countChanges(first); got[types.StoreKindMeta] != 1 || got[types.StoreKindAsset] != 1 {
		t.Fatalf("changes of meta moving to their document: %v", got)
	}
	if got := countChanges(latest); got[types.StoreKindMeta] != 1 || len(got) != 1 {
		t.Fatalf("changes of big meta changed in their document: %v", got)
	}
}

func TestAProductCreatedInAnotherRepoRecordsAnIntentInBoth(t *testing.T) {
	a := newVitEnv(t)
	b := a.sibling("repoB")
	must(a.Add(ctx, a.abs("shot/anim"), types.AddRequest{Src: a.fileSrc("src", "v1")}))
	must(a.ProductAdd(ctx, a.branchRef("shot/anim"), b.abs("render/beauty"), "render", true))

	inA := intentsOf(t, a.repoPath, types.CommandProductAdd)
	inB := intentsOf(t, b.repoPath, types.CommandProductAdd)
	if len(inA) != 1 || len(inB) != 1 {
		t.Fatalf("intents: in A %+v, in B %+v", inA, inB)
	}
	if got := countChanges(inA[0]); got[types.StoreKindAsset] != 1 || got[types.StoreKindTreeNode] != 0 {
		t.Fatalf("changes in the origin's repo: %v", got)
	}
	if got := countChanges(inB[0]); got[types.StoreKindAsset] != 1 || got[types.StoreKindTreeNode] != 2 {
		t.Fatalf("changes in the product's repo: %v", got)
	}
	if inB[0].AssetPath != "render/beauty" {
		t.Fatalf("stream of the intent in B: %q", inB[0].AssetPath)
	}
}

// The attribute index kept up to date from the history equals the index rebuilt from the nodes.
func TestTheAttributeIndexFromTheHistoryEqualsARebuild(t *testing.T) {
	env := newVitEnv(t)
	all := types.QueryRequest{With: []string{"task"}, Fetch: []string{"seq", "task"}, Asset: true}
	dccs := types.QueryRequest{With: []string{"dcc"}, Fetch: []string{"dcc"}, Asset: true}
	must(env.Query(ctx, env.repoPath, all))
	for i, shot := range []string{"sh010", "sh020", "sh030", "sh040"} {
		attrs := map[string]string{"seq": "sq01", "task": "anim"}
		if i%2 == 1 {
			attrs["dcc"] = "maya"
		}
		must(env.Add(ctx, env.abs("seq/sq01/"+shot), types.AddRequest{Src: env.fileSrc("a.txt", "A"), Attrs: attrs}))
	}
	must(env.Query(ctx, env.repoPath, all))
	must(env.AttrSet(ctx, env.abs("seq/sq01/sh010"), map[string]string{"task": "lgt", "dcc": "houdini"}))
	must(env.AttrRm(ctx, env.abs("seq/sq01/sh020"), []string{"dcc"}))
	must(env.AttrSet(ctx, env.abs("seq/sq01/sh030"), map[string]string{"seq": "sq02"}))
	must(env.AttrRm(ctx, env.abs("seq/sq01/sh040"), []string{"task"}))

	fromHistory := []*types.QueryResult{must(env.Query(ctx, env.repoPath, all)), must(env.Query(ctx, env.repoPath, dccs))}
	if err := os.RemoveAll(filepath.Join(env.repoPath, ".vit", "cache", "attrindex")); err != nil {
		t.Fatal(err)
	}
	rebuilt := []*types.QueryResult{must(env.Query(ctx, env.repoPath, all)), must(env.Query(ctx, env.repoPath, dccs))}

	for at := range rebuilt {
		if !reflect.DeepEqual(fromHistory[at].Rows, rebuilt[at].Rows) {
			t.Fatalf("from the history %+v\nrebuilt %+v", fromHistory[at].Rows, rebuilt[at].Rows)
		}
	}
	if len(rebuilt[0].Rows) != 3 || len(rebuilt[1].Rows) != 2 {
		t.Fatalf("rows %+v and %+v", rebuilt[0].Rows, rebuilt[1].Rows)
	}
}

func treeIndexRows(t *testing.T, repo string) []any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, ".vit", "cache", "tree_index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Rows []any `json:"data"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	return file.Rows
}

// After an add, the next command reads the new nodes from the history: it never builds the index
// whole. A node written outside vit, which only a rebuild would find, stays unknown.
func TestTheTreeIndexIsNotRebuiltAfterAnAdd(t *testing.T) {
	env := newVitEnv(t)
	rogue := filepath.Join(env.repoPath, ".vit", "store", "tree", "ff", "treenode_ff0000000000000000000000000000ff.json")
	if err := os.MkdirAll(filepath.Dir(rogue), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rogue, []byte(`{"id":"ff0000000000000000000000000000ff","name":"rogue","parent_id":"","type":"dir"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	must(env.Add(ctx, env.abs("seq/sq010/sh010"), types.AddRequest{Src: env.fileSrc("a.txt", "A")}))
	must(env.Ls(ctx, env.abs("seq/sq010/sh010"), types.LsRequest{}))

	rows := treeIndexRows(t, env.repoPath)
	if len(rows) != 3 {
		t.Fatalf("rows %v: want the 3 nodes of the add, not the rogue one", rows)
	}
}

// The tree index followed through the history equals the index rebuilt from the nodes, in every repo.
func TestTheTreeIndexFromTheHistoryEqualsARebuild(t *testing.T) {
	a := newVitEnv(t)
	b := a.sibling("repoB")
	must(a.Add(ctx, a.abs("seq/sq010/sh010/anim"), types.AddRequest{Src: a.fileSrc("a.txt", "A")}))
	must(a.Add(ctx, a.abs("seq/sq010/sh020/anim"), types.AddRequest{Src: a.fileSrc("a.txt", "A"), Attrs: map[string]string{"task": "anim"}}))
	must(a.Add(ctx, a.abs("lib/char/hero"), types.AddRequest{Src: a.fileSrc("a.txt", "A")}))
	must(a.ProductAdd(ctx, a.branchRef("seq/sq010/sh010/anim"), b.abs("render/sq010/beauty"), "render", true))
	must(a.AttrSet(ctx, a.abs("lib/char/hero"), map[string]string{"type": "char"}))

	for _, env := range []*vitEnv{a, b} {
		must(env.Ls(ctx, env.repoPath, types.LsRequest{}))
		fromHistory := treeIndexRows(t, env.repoPath)
		if err := os.Remove(filepath.Join(env.repoPath, ".vit", "cache", "tree_index.json")); err != nil {
			t.Fatal(err)
		}
		must(env.Ls(ctx, env.repoPath, types.LsRequest{}))
		rebuilt := treeIndexRows(t, env.repoPath)
		if !reflect.DeepEqual(fromHistory, rebuilt) || len(rebuilt) == 0 {
			t.Fatalf("%s: from the history %v\nrebuilt %v", env.repoPath, fromHistory, rebuilt)
		}
	}
}

// After the history is reset, the caches whose cursor pointed into it are rebuilt: a change recorded in a
// stream that starts again shorter than the cursor's position is not missed.
func TestTheCachesAreRebuiltAfterTheHistoryIsReset(t *testing.T) {
	env := newVitEnv(t)
	anim := types.QueryRequest{Eq: map[string]string{"task": "anim"}, Asset: true}
	for _, shot := range []string{"sh010", "sh020", "sh030"} {
		must(env.Add(ctx, env.abs("seq/sq010/"+shot+"/anim"), types.AddRequest{Src: env.fileSrc("a.txt", "A"), Attrs: map[string]string{"task": "anim"}}))
	}
	must(env.Query(ctx, env.repoPath, anim))
	if err := os.RemoveAll(filepath.Join(env.repoPath, ".vit", "history")); err != nil {
		t.Fatal(err)
	}

	must(env.AttrSet(ctx, env.abs("seq/sq010/sh010/anim"), map[string]string{"task": "lgt"}))
	if rows := must(env.Query(ctx, env.repoPath, anim)).Rows; len(rows) != 2 {
		t.Fatalf("query found %d assets, want sh020 and sh030: %v", len(rows), rows)
	}
	must(env.Ls(ctx, env.abs("seq/sq010/sh010/anim"), types.LsRequest{}))
}

// A source add records its reverse edge in the same intent as the source itself.
func TestASourceAddRecordsItsReverseEdgeInItsIntent(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("lib/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("lib/rig"), "rig"))

	intents := intentsOf(t, env.repoPath, types.CommandSourceAdd)
	if len(intents) != 1 {
		t.Fatalf("intents: %+v", intents)
	}
	got := countChanges(intents[0])
	if got[types.StoreKindReverseEdge] == 0 || got[types.StoreKindAsset] != 1 {
		t.Fatalf("changes of a source add: %v", got)
	}
}

// A reverse edge that cannot be written fails the source add before anything is written: the source is
// never recorded without the edge source push follows.
func TestASourceAddWhoseReverseEdgeCannotBeWrittenChangesNothing(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("lib/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	shards, err := filepath.Glob(filepath.Join(env.repoPath, ".vit", "store", "rdeps", "*"))
	if err != nil || len(shards) == 0 {
		t.Fatalf("reverse edge shards %v (%v)", shards, err)
	}
	setMode := func(mode os.FileMode) {
		for _, shard := range shards {
			if err := os.Chmod(shard, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	setMode(0o555)
	t.Cleanup(func() { setMode(0o755) })

	if _, err := env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("lib/rig"), "rig"); err == nil {
		t.Fatal("a source add whose reverse edge cannot be written succeeded")
	}
	setMode(0o755)
	deps := must(env.Ls(ctx, env.branchRef("shot/anim"), types.LsRequest{})).Object.Dependencies
	if deps != nil && len(deps.Edges) != 0 {
		t.Fatalf("the source was recorded without its reverse edge: %+v", deps.Edges)
	}
}

func reverseEdgeFiles(t *testing.T, repo string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repo, ".vit", "store", "rdeps", "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A source pull moves the reverse edge from the former version to the new one: the former one no longer
// lists the consumer.
func TestASourcePullMovesTheReverseEdge(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("lib/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("lib/rig"), "rig"))
	before := reverseEdgeFiles(t, env.repoPath)

	env.editFile(filepath.Join(env.baseWs("lib/rig"), "rig.ma"), "R2")
	must(env.Snapshot(ctx, env.branchRef("lib/rig"), types.SnapshotRequest{Message: "v2"}))
	must(env.SourcePull(ctx, env.branchRef("shot/anim"), nil))

	after := reverseEdgeFiles(t, env.repoPath)
	if len(after) != len(before) || reflect.DeepEqual(after, before) {
		t.Fatalf("reverse edges before %v\nafter %v: want the same count, moved", before, after)
	}
}
