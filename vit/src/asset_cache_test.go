package vit

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"
	"time"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// A client keeps the assets it read between its operations: an asset file gone behind vit's back still
// lists, from the client's cache.
func TestAClientKeepsTheAssetsItReads(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
	path := assetFile(t, env, "seq20/sh010")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
}

// What another client writes is seen by the next operation of a client that keeps the asset.
func TestAClientSeesTheAssetChangesOfAnother(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
	other, err := NewClient(ctx(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}

	env.must(other.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))

	ls, err := env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{})
	if err != nil || !slices.Contains(ls.Branches, "wip") {
		t.Fatalf("branches %v (%v), want wip", ls.Branches, err)
	}
}

// An operation in its transaction reads the asset file, never the client's cache: with the file gone, the
// asset still comes from the cache before, and is missing after.
func TestAnOperationInItsTransactionReadsTheAssetFile(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
	if err := os.Remove(assetFile(t, env, "seq20/sh010")); err != nil {
		t.Fatal(err)
	}

	withCommitContext(t, env.client, env.branch("seq20/sh010"), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		if _, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false); err != nil {
			t.Fatalf("before the transaction, from the cache: %v", err)
		}
		opctx.StartTransaction(time.Now())
		if _, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false); err == nil {
			t.Fatal("in the transaction, the asset came from the cache")
		}
		return nil
	})
}

// The readers of an asset are read through the client's cache: their files gone behind vit's back, the
// next listing of the same client still names them; an operation in its transaction no longer does.
func TestTheReadersOfAnAssetAreReadThroughTheCache(t *testing.T) {
	env := newLocksEnv(t)
	env.add("lib/rig")
	env.add("seq20/sh010")
	env.add("seq20/sh020")
	for _, shot := range []string{"seq20/sh010", "seq20/sh020"} {
		env.must(env.client.SourceAdd(ctx(), env.branch(shot), env.branch("lib/rig"), "rig"))
	}
	usedBy := func() int {
		t.Helper()
		ls, err := env.client.Ls(ctx(), env.branch("lib/rig"), types.LsRequest{})
		if err != nil || ls.Object == nil {
			t.Fatalf("ls: %v", err)
		}
		return len(ls.Object.UsedBy)
	}
	if n := usedBy(); n != 2 {
		t.Fatalf("used by %d, want 2", n)
	}
	for _, shot := range []string{"seq20/sh010", "seq20/sh020"} {
		if err := os.Remove(assetFile(t, env, shot)); err != nil {
			t.Fatal(err)
		}
	}

	if n := usedBy(); n != 2 {
		t.Fatalf("used by %d from the cache, want 2", n)
	}
	withCommitContext(t, env.client, env.branch("lib/rig"), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		opctx.StartTransaction(time.Now())
		readers, err := db.GetUsedBy(ctx, opctx, ref)
		if err != nil || len(readers) != 0 {
			t.Errorf("in a transaction, used by %d (%v), want none", len(readers), err)
		}
		return nil
	})
}

// Outside a transaction the uid of an asset comes from the tree index: its tree node file gone behind
// vit's back, the asset still lists; an operation in its transaction reads the tree node file.
func TestTheUIDOfAnAssetComesFromTheTreeIndexOutsideTransactions(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
	if err := os.Remove(treeNodeFile(t, env, "seq20/sh010")); err != nil {
		t.Fatal(err)
	}

	env.must(env.client.Ls(ctx(), env.abs("seq20/sh010"), types.LsRequest{}))
	withCommitContext(t, env.client, env.branch("seq20/sh010"), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		opctx.StartTransaction(time.Now())
		if _, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false); err == nil {
			t.Fatal("in the transaction, the asset was found without its tree node file")
		}
		return nil
	})
}

// -- FILE LOCAL -------------------------------------------------------------

// assetFile is the path of the asset file of assetPath.
func assetFile(t *testing.T, env *locksEnv, assetPath string) string {
	t.Helper()
	var path string
	withCommitContext(t, env.client, env.branch(assetPath), func(ctx context.Context, opctx *opcontext.OperationContext, _ *types.Ref) error {
		node, err := db.GetTreeNode(ctx, opctx, opctx.RepoPath(), assetPath, false)
		if err != nil {
			return err
		}
		path = fsutil.StorePath(opctx.RepoPath(), types.StoreKindAsset, node.Data.AssetID, ".json")
		return nil
	})
	return path
}

// treeNodeFile is the path of the tree node file of assetPath.
func treeNodeFile(t *testing.T, env *locksEnv, assetPath string) string {
	t.Helper()
	var path string
	withCommitContext(t, env.client, env.branch(assetPath), func(ctx context.Context, opctx *opcontext.OperationContext, _ *types.Ref) error {
		index, err := opctx.TreeIndex(ctx, opctx.RepoPath())
		if err != nil {
			return err
		}
		path = fsutil.StorePath(opctx.RepoPath(), types.StoreKindTreeNode, index.PathToID[assetPath].Data, ".json")
		return nil
	})
	return path
}
