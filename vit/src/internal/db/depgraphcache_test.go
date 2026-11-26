package db

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"vit/internal/types"
)

func closureOf(root *types.Ref, providers ...*types.Ref) *types.DepGraph {
	g := types.NewDepGraph()
	g.AddNode(root, types.DepGraphNode{PayloadFile: "content-" + root.ObjectPath(), Timestamp: time.Unix(1, 0).UTC()})
	for _, p := range providers {
		g.AddNode(p, types.DepGraphNode{PayloadFile: "content-" + p.AssetPath, Timestamp: time.Unix(2, 0).UTC()})
		spec := types.NewRefTagFloating(p.RepoRef(), p.AssetPath, "approved", "site")
		_ = g.Connect(root, p, spec, ".src/"+p.AssetPath, types.AssetDependencySource)
	}
	return g
}

func edgeSet(g *types.DepGraph) []string {
	var out []string
	for _, e := range g.Edges {
		out = append(out, closureEdgeKey(e))
	}
	slices.Sort(out)
	return out
}

func sameGraph(t *testing.T, got, want *types.DepGraph) {
	t.Helper()
	if !slices.Equal(edgeSet(got), edgeSet(want)) {
		t.Fatalf("edges = %v, want %v", edgeSet(got), edgeSet(want))
	}
	if !reflect.DeepEqual(got.Nodes, want.Nodes) {
		t.Fatalf("nodes = %v, want %v", got.Nodes, want.Nodes)
	}
}

func testRepo() *types.RepoRef { return &types.RepoRef{UID: "repo"} }

func TestObjectsWithTheSameDependenciesShareOneClosure(t *testing.T) {
	providers := []*types.Ref{
		types.NewRefTag(testRepo(), "lib/c01/surf", "approved", "001", "site"),
		types.NewRefTag(testRepo(), "lib/c02/surf", "approved", "003", "site"),
	}
	a := types.NewRefCommit(testRepo(), "sh010/layout", "aaaa")
	b := types.NewRefCommit(testRepo(), "sh010/layout", "bbbb")
	ga, gb := closureOf(a, providers...), closureOf(b, providers[1], providers[0])

	c := newGraphCache()
	if err := c.setForward(a, ga); err != nil {
		t.Fatal(err)
	}
	if err := c.setForward(b, gb); err != nil {
		t.Fatal(err)
	}
	if len(c.Closures) != 1 {
		t.Fatalf("closures = %d, want 1", len(c.Closures))
	}
	got, ok := c.forward(a)
	if !ok {
		t.Fatal("a not cached")
	}
	sameGraph(t, got, ga)
	got, _ = c.forward(b)
	sameGraph(t, got, gb)
}

func TestUnreferencedClosuresAreDropped(t *testing.T) {
	head := types.NewRefBranch(testRepo(), "sh010/anim", "base")
	c := newGraphCache()
	_ = c.setForward(head, closureOf(head, types.NewRefCommit(testRepo(), "sh010/layout", "aaaa")))
	_ = c.setForward(head, closureOf(head, types.NewRefCommit(testRepo(), "sh010/layout", "bbbb")))
	c.dropUnreferencedClosures()
	if len(c.Closures) != 1 {
		t.Fatalf("closures = %d, want 1", len(c.Closures))
	}
}

func TestAFormerLayoutCacheIsConverted(t *testing.T) {
	root := types.NewRefCommit(testRepo(), "sh010/layout", "aaaa")
	former := closureOf(root, types.NewRefTag(testRepo(), "lib/c01/surf", "approved", "001", "site"))
	b, err := json.Marshal(map[string]any{
		"forward": map[string]*types.DepGraph{root.ObjectPath(): former},
		"reverse": map[string]*types.DepGraph{root.ObjectPath(): types.NewDepGraph()},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cache.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	c, err := readGraphCache(path, root)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := c.forward(root)
	if !ok {
		t.Fatal("former closure lost")
	}
	sameGraph(t, got, former)
	if len(c.Closures) != 1 || len(c.Reverse) != 1 {
		t.Fatalf("closures %d, reverse %d", len(c.Closures), len(c.Reverse))
	}
}
