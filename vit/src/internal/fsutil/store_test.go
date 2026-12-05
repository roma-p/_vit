package fsutil

import (
	"path/filepath"
	"testing"

	"vit/internal/types"
)

func TestStoreObjectOfReadsBackStorePath(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	for _, kind := range []types.StoreKind{types.StoreKindTreeNode, types.StoreKindAsset, types.StoreKindMeta, types.StoreKindReverseEdge} {
		id := StoreID(string(kind) + "-object")
		got, ok := StoreObjectOf(StorePath(repo, kind, id, ".json"))
		want := StoreObject{RepoPath: repo, Kind: kind, ID: id}
		if !ok || got != want {
			t.Errorf("%s: StoreObjectOf = %+v %v, want %+v", kind, got, ok, want)
		}
	}
}

func TestStoreObjectOfRefusesWhatIsNotAStoreObject(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	id := StoreID("object")
	paths := map[string]string{
		"outside a store":         filepath.Join(repo, "shot", "sh010", id+".json"),
		"a cache":                 filepath.Join(repo, ".vit", "cache", "tree_index.json"),
		"an unknown prefix":       filepath.Join(StoreShardDir(repo, types.StoreKindAsset, id), "thing_"+id+".json"),
		"a kind of another group": filepath.Join(StoreShardDir(repo, types.StoreKindAsset, id), "treenode_"+id+".json"),
		"a store outside .vit":    filepath.Join(repo, "x", "store", "docs", id[:2], "asset_"+id+".json"),
		"not under the store":     filepath.Join(repo, ".vit", "cache", "docs", id[:2], "asset_"+id+".json"),
		"the wrong shard":         filepath.Join(StoreGroupDir(repo, types.StoreKindAsset), "zz", "asset_"+id+".json"),
	}
	for name, p := range paths {
		if got, ok := StoreObjectOf(p); ok {
			t.Errorf("%s: StoreObjectOf(%s) = %+v", name, p, got)
		}
	}
}
