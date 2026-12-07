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
