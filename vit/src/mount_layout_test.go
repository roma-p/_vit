package vit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vit/internal/opcontext"
	testutils "vit/internal/testhelpers"
	"vit/internal/transaction"
	"vit/internal/types"
)

// An asset created on a mount has its blobs and workspaces there, and none under the repo root, through
// every command; a source and a product read across the two disks.
func TestAnAssetOnAMountKeepsItsBlobsAndWorkspacesThere(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	added, err := env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath)
	if err != nil {
		t.Fatal(err)
	}
	slow := added.Mounts[0].Mount

	isOnSlow := func(label, path string) {
		t.Helper()
		if !strings.HasPrefix(path, slowPath+string(filepath.Separator)) {
			t.Errorf("%s at %s, want under the mount %s", label, path, slowPath)
		}
	}

	ws := env.addOn(slow.UID, "seq10/fx")
	isOnSlow("the branch", ws)
	if _, err := os.Stat(filepath.Join(slowPath, ".vit-mount", "blob", "seq10", "fx")); err != nil {
		t.Errorf("no blobs on the mount: %v", err)
	}
	for _, underMaster := range []string{filepath.Join(env.repoPath, ".vit", "blob", "seq10", "fx"), env.abs("seq10/fx")} {
		if _, err := os.Stat(underMaster); !os.IsNotExist(err) {
			t.Errorf("%s exists under master: %v", underMaster, err)
		}
	}

	fx := env.branch("seq10/fx")
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Errorf("a new asset on the mount is not clean: %+v", status)
	}
	if err := os.WriteFile(filepath.Join(ws, "f.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status := must(env.client.Status(ctx(), fx)); !status.HasChange() {
		t.Error("an edit on the mount is not seen")
	}
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "edited"}))
	isOnSlow("the snapshot", snapshot.String)
	tag := must(env.client.Tag(ctx(), fx, types.TagRequest{Family: "review"}))
	isOnSlow("the tag", tag.String)
	branches := must(env.client.Branch(ctx(), fx, types.BranchRequest{Names: []string{"alt"}}))
	isOnSlow("the new branch", branches.StringList[0])
	ls := must(env.client.Ls(ctx(), fx, types.LsRequest{}))
	isOnSlow("ls", ls.Object.WorkspacePath)

	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")
	must(env.client.SourceAdd(ctx(), lgt, fx, "fx"))
	if got, err := os.ReadFile(filepath.Join(env.workspaces["seq10/lgt"], "fx", "f.txt")); err != nil || string(got) != "edited" {
		t.Errorf("the source on the mount read from master: %q (%v)", got, err)
	}

	env.addOn(slow.UID, "seq10/cache")
	must(env.client.ProductAdd(ctx(), lgt, env.branch("seq10/cache"), "cache", false))
	if err := os.WriteFile(filepath.Join(env.workspaces["seq10/lgt"], "cache", "f.txt"), []byte("baked"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "baked"}))
	commits, err := os.ReadDir(filepath.Join(slowPath, ".vit-mount", "blob", "seq10", "cache", "commits"))
	if err != nil || len(commits) < 2 {
		t.Errorf("the product on the mount has %d commit blobs (%v), want its first and the baked one", len(commits), err)
	}
}

// -- FILE LOCAL -------------------------------------------------------------

// addOn adds an asset on the mount mountUID, the way add will once it takes a mount.
func (e *locksEnv) addOn(mountUID, assetPath string) string {
	e.t.Helper()
	src := filepath.Join(e.t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte(assetPath), 0o644); err != nil {
		e.t.Fatal(err)
	}
	err := e.client.withOperation(ctx(), e.abs(assetPath), func(opctx *opcontext.OperationContext, _ string) error {
		op := newOperationAdd(opctx.Repo(), assetPath, src, nil, nil)
		op.MountUID = mountUID
		if err := e.client.runTransaction(ctx(), transaction.Request{Opctx: opctx, Operation: op, Command: types.CommandAdd}); err != nil {
			return err
		}
		e.workspaces[assetPath] = op.WorkspaceBranchPath
		return nil
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return e.workspaces[assetPath]
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
