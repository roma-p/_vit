package cache

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// A version kept is handed out again without reading the asset; a forgotten one is read again.
func TestAKeptAssetIsReadOnceUntilForgotten(t *testing.T) {
	assets := NewAssets()
	load, reads := countedLoad("u1", 10)

	first := mustAsset(t, assets, "repo", "u1", load)
	again := mustAsset(t, assets, "repo", "u1", load)
	if first != again || reads.Load() != 1 {
		t.Fatalf("read %d times, same version %v", reads.Load(), first == again)
	}

	assets.Forget("repo", []string{"u1"})
	mustAsset(t, assets, "repo", "u1", load)
	if reads.Load() != 2 {
		t.Fatalf("read %d times after it was forgotten", reads.Load())
	}
}

// A read that started before the asset was forgotten hands out what it read but does not keep it: the
// version read may be the former one.
func TestAReadOlderThanAForgetIsNotKept(t *testing.T) {
	assets := NewAssets()
	var reads atomic.Int32
	load := func() (*types.Asset, int64, error) {
		if reads.Add(1) == 1 {
			assets.Forget("repo", []string{"u1"})
		}
		return &types.Asset{AssetUID: "u1"}, 10, nil
	}

	mustAsset(t, assets, "repo", "u1", load)
	mustAsset(t, assets, "repo", "u1", load)

	if reads.Load() != 2 {
		t.Fatalf("the version read before the forget was kept: %d reads", reads.Load())
	}
}

// Forgetting a repo forgets its assets only.
func TestForgettingARepoForgetsItsAssetsOnly(t *testing.T) {
	assets := NewAssets()
	loadA, readsA := countedLoad("u1", 10)
	loadB, readsB := countedLoad("u1", 10)
	mustAsset(t, assets, "repoA", "u1", loadA)
	mustAsset(t, assets, "repoB", "u1", loadB)

	assets.ForgetRepo("repoA")
	mustAsset(t, assets, "repoA", "u1", loadA)
	mustAsset(t, assets, "repoB", "u1", loadB)

	if readsA.Load() != 2 || readsB.Load() != 1 {
		t.Fatalf("reads: repoA %d, repoB %d", readsA.Load(), readsB.Load())
	}
}

// Past AssetsMaxBytes, the least recently used versions are forgotten first.
func TestKeptAssetsAreBoundedByTheirSize(t *testing.T) {
	max := AssetsMaxBytes
	AssetsMaxBytes = 25
	t.Cleanup(func() { AssetsMaxBytes = max })
	assets := NewAssets()
	loads := map[string]LoadAsset{}
	reads := map[string]*atomic.Int32{}
	for _, uid := range []string{"u1", "u2", "u3"} {
		loads[uid], reads[uid] = countedLoad(uid, 10)
	}

	mustAsset(t, assets, "repo", "u1", loads["u1"])
	mustAsset(t, assets, "repo", "u2", loads["u2"])
	mustAsset(t, assets, "repo", "u1", loads["u1"])
	mustAsset(t, assets, "repo", "u3", loads["u3"])
	mustAsset(t, assets, "repo", "u1", loads["u1"])
	mustAsset(t, assets, "repo", "u2", loads["u2"])

	if reads["u1"].Load() != 1 || reads["u2"].Load() != 2 {
		t.Fatalf("reads: u1 %d (recently used, kept), u2 %d (least recently used, forgotten)", reads["u1"].Load(), reads["u2"].Load())
	}
}

// With VerifyKeptAssets, a reader changing a shared version is caught at the next use.
func TestAReaderChangingAKeptAssetIsCaught(t *testing.T) {
	VerifyKeptAssets = true
	t.Cleanup(func() { VerifyKeptAssets = false })
	assets := NewAssets()
	load, _ := countedLoad("u1", 10)
	asset := mustAsset(t, assets, "repo", "u1", load)
	asset.AssetUID = "changed by a reader"

	defer func() {
		if recover() == nil {
			t.Fatal("a kept asset changed by a reader was not caught")
		}
	}()
	mustAsset(t, assets, "repo", "u1", load)
}

// Operations get and forget assets at once.
func TestAssetsServeOperationsAtOnce(t *testing.T) {
	VerifyKeptAssets = true
	t.Cleanup(func() { VerifyKeptAssets = false })
	assets := NewAssets()
	var wg sync.WaitGroup
	for worker := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				uid := fmt.Sprintf("u%d", (worker+i)%10)
				load, _ := countedLoad(uid, 10)
				if _, err := assets.Get("repo", uid, load); err != nil {
					t.Error(err)
					return
				}
				if i%7 == 0 {
					assets.Forget("repo", []string{uid})
				}
			}
		}()
	}
	wg.Wait()
}

// Catching up the tree index forgets the assets the history says changed, and those of the tree nodes
// changed or gone.
func TestTheTreeIndexCatchUpForgetsTheAssetsChanged(t *testing.T) {
	repo := newCachedRepo(t)
	assets := NewAssets()
	indexes := NewTreeIndexes(assets)
	node := writeNode(t, repo, "n1abcdef", types.TreeNodeTypeAsset, nil)
	node.AssetID = "a1"
	writeNodeData(t, repo, node)
	other := writeNode(t, repo, "n2abcdef", types.TreeNodeTypeAsset, nil)
	other.AssetID = "a2"
	writeNodeData(t, repo, other)
	recordNodeChange(t, repo, "n1abcdef")
	recordNodeChange(t, repo, "n2abcdef")
	if _, err := indexes.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	loads := map[string]LoadAsset{}
	reads := map[string]*atomic.Int32{}
	for _, uid := range []string{"a1", "a2", "a3"} {
		loads[uid], reads[uid] = countedLoad(uid, 10)
		mustAsset(t, assets, repo, uid, loads[uid])
	}

	recordAssetChange(t, repo, "a3")
	recordNodeChange(t, repo, "n1abcdef")
	if _, err := indexes.Get(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"a1", "a2", "a3"} {
		mustAsset(t, assets, repo, uid, loads[uid])
	}

	if reads["a1"].Load() != 2 || reads["a2"].Load() != 1 || reads["a3"].Load() != 2 {
		t.Fatalf("reads: a1 %d (node changed), a2 %d (unchanged), a3 %d (asset changed)", reads["a1"].Load(), reads["a2"].Load(), reads["a3"].Load())
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func countedLoad(uid string, size int64) (LoadAsset, *atomic.Int32) {
	reads := &atomic.Int32{}
	return func() (*types.Asset, int64, error) {
		reads.Add(1)
		return &types.Asset{AssetUID: uid}, size, nil
	}, reads
}

func mustAsset(t *testing.T, assets *Assets, repo, uid string, load LoadAsset) *types.Asset {
	t.Helper()
	asset, err := assets.Get(repo, uid, load)
	if err != nil {
		t.Fatal(err)
	}
	return asset
}

// recordAssetChange records the intent of a change of asset uid, followed by its done outcome.
func recordAssetChange(t *testing.T, repo, uid string) {
	t.Helper()
	e := types.HistoryEntry{UID: fsutil.GenerateUID(8), Changes: []types.StoreChange{{Kind: types.StoreKindAsset, ID: uid}}}
	for _, entry := range []types.HistoryEntry{e, {Done: e.UID}} {
		if err := history.Record(context.Background(), repo, "", entry); err != nil {
			t.Fatal(err)
		}
	}
}
