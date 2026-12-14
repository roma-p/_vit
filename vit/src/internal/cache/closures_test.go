package cache

import (
	"testing"

	"vit/internal/types"
)

// A closure kept by the client is handed out as a copy: changing the graph kept, or a graph handed out,
// never changes what the next operation gets.
func TestAKeptClosureIsNeverChangedByItsReaders(t *testing.T) {
	closures := NewClosures()
	tag := &types.Ref{RepoUID: "r1", AssetPath: "shot/cmp", RefType: types.RefTypeTag, TagFamily: "publish", TagName: "001"}
	provider := &types.Ref{RepoUID: "r1", AssetPath: "shot/lgt", RefType: types.RefTypeCommit, CommitID: "c1"}
	g := types.NewDepGraph()
	g.AddNode(tag, types.DepGraphNode{Author: "a"})
	if err := g.Connect(tag, provider, provider, "lgt", types.AssetDependencySource); err != nil {
		t.Fatal(err)
	}
	closures.Keep(tag, g)
	g.Edges[0].Provider.CommitID = "changed by the keeper"

	got, isKept := closures.Get(tag)
	if !isKept {
		t.Fatal("closure not kept")
	}
	got.Edges[0].Provider.CommitID = "changed by a reader"
	got.AddNode(provider, types.DepGraphNode{Author: "b"})
	again, _ := closures.Get(tag)

	if again.Edges[0].Provider.CommitID != "c1" || len(again.Nodes["r1"]) != 1 {
		t.Fatalf("kept closure changed: %+v", again)
	}
	other := &types.Ref{RepoUID: "r2", AssetPath: "shot/cmp", RefType: types.RefTypeTag, TagFamily: "publish", TagName: "001"}
	if _, isKept := closures.Get(other); isKept {
		t.Fatal("closure of another repo handed out")
	}
}

// Past KeptClosuresMax closures, the ones kept are forgotten: a long-lived client stays bounded.
func TestKeptClosuresAreBounded(t *testing.T) {
	max := KeptClosuresMax
	KeptClosuresMax = 2
	t.Cleanup(func() { KeptClosuresMax = max })
	closures := NewClosures()
	tags := make([]*types.Ref, 3)
	for i := range tags {
		tags[i] = &types.Ref{RepoUID: "r1", AssetPath: "shot/cmp", RefType: types.RefTypeCommit, CommitID: string(rune('a' + i))}
		closures.Keep(tags[i], types.NewDepGraph())
	}

	if _, isKept := closures.Get(tags[0]); isKept {
		t.Fatal("the first closure is still kept past the bound")
	}
	if _, isKept := closures.Get(tags[2]); !isKept {
		t.Fatal("the last closure kept is gone")
	}
}
