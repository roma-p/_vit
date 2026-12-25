package vit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

// An asset created on a mount has its blobs and workspaces there, and none under the repo root, through
// every command; a source and a product read across the two disks.
func TestAnAssetOnAMountKeepsItsBlobsAndWorkspacesThere(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	if _, err := env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath); err != nil {
		t.Fatal(err)
	}

	isOnSlow := func(label, path string) {
		t.Helper()
		if !strings.HasPrefix(path, slowPath+string(filepath.Separator)) {
			t.Errorf("%s at %s, want under the mount %s", label, path, slowPath)
		}
	}

	ws := env.addOn("slow", "seq10/fx")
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

	env.addOn("slow", "seq10/cache")
	must(env.client.ProductAdd(ctx(), lgt, env.branch("seq10/cache"), "cache", types.ProductAddRequest{}))
	if err := os.WriteFile(filepath.Join(env.workspaces["seq10/lgt"], "cache", "f.txt"), []byte("baked"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "baked"}))
	commits, err := os.ReadDir(filepath.Join(slowPath, ".vit-mount", "blob", "seq10", "cache", "commits"))
	if err != nil || len(commits) < 2 {
		t.Errorf("the product on the mount has %d commit blobs (%v), want its first and the baked one", len(commits), err)
	}
}

// add --mount master is add with no mount; a mount the repo does not declare, or that this workstation
// does not have (its path gone, or another disk there), is refused and nothing is created.
func TestAnAssetIsAddedOnlyOnAMountThisWorkstationHas(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addOn(types.MasterMount, "seq10/anim")
	if !strings.HasPrefix(ws, env.repoPath+string(filepath.Separator)) {
		t.Errorf("an asset on master presented at %s", ws)
	}

	gone, cleanupGone := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanupGone)
	unmarked, cleanupUnmarked := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanupUnmarked)
	for name, path := range map[string]string{"gone": gone, "unmarked": unmarked} {
		if _, err := env.client.MountAdd(ctx(), env.repoPath, name, path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	config.RemoveMountMarker(unmarked)

	cases := map[string]struct{ mount, code string }{
		"a mount the repo does not declare": {"fast", types.ErrInvalidInut},
		"a mount whose path is gone":        {"gone", types.ErrPathNotFound},
		"a mount with no marker":            {"unmarked", types.ErrPathNotFound},
	}
	for label, c := range cases {
		src := filepath.Join(t.TempDir(), "f.txt")
		if err := os.WriteFile(src, []byte(label), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := env.client.Add(ctx(), env.abs("seq10/"+c.mount), types.AddRequest{Src: src, Mount: c.mount})
		if !types.IsErrCode(err, c.code) {
			t.Errorf("%s: %v, want the code %s", label, err, c.code)
		}
		if _, err := os.Stat(env.abs("seq10/" + c.mount)); !os.IsNotExist(err) {
			t.Errorf("%s: the asset was created", label)
		}
	}
}

// product add --create --mount creates the product on a mount of the target's repo, even another repo
// than the origin's; --mount without --create, or naming another mount than an existing target's, is
// refused.
func TestAProductIsCreatedOnAMountOfItsRepo(t *testing.T) {
	env := newLocksEnv(t)
	other := filepath.Join(filepath.Dir(env.repoPath), "other")
	env.must(env.client.InitRepo(ctx(), other))
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	env.must(env.client.MountAdd(ctx(), other, "slow", slowPath))
	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")

	onSlow := types.ProductAddRequest{Create: true, Mount: "slow"}
	_, err := env.client.ProductAdd(ctx(), lgt, env.branch("seq10/render"), "render", onSlow)
	if !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("a product created on a mount its repo does not declare: %v, want %s", err, types.ErrInvalidInut)
	}
	_, err = env.client.ProductAdd(ctx(), lgt, filepath.Join(other, "seq10", "render")+"@branch=base", "render", types.ProductAddRequest{Mount: "slow"})
	if !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("--mount without --create: %v, want %s", err, types.ErrInvalidInut)
	}

	env.must(env.client.ProductAdd(ctx(), lgt, filepath.Join(other, "seq10", "render")+"@branch=base", "render", onSlow))
	if _, err := os.Stat(filepath.Join(slowPath, ".vit-mount", "blob", "seq10", "render")); err != nil {
		t.Errorf("the product is not on the mount of its repo: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "seq10", "render")); !os.IsNotExist(err) {
		t.Errorf("the product has a workspace under its repo root: %v", err)
	}

	env.add("seq10/cmp")
	_, err = env.client.ProductAdd(ctx(), env.branch("seq10/cmp"), lgt, "lgt", onSlow)
	if !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("a target that exists on master, created on slow: %v, want %s", err, types.ErrInvalidInut)
	}
	onMaster := types.ProductAddRequest{Create: true, Mount: types.MasterMount}
	env.must(env.client.ProductAdd(ctx(), env.branch("seq10/cmp"), lgt, "lgt", onMaster))
}

// vit runs from a workspace on a mount: a path on the mount is held by the repo, relative to the mount
// root, and :/ there is the mount root. A repo or a mount is not made inside a mount, and a marker the
// repo does not declare at its path holds no repo.
func TestVitRunsFromAWorkspaceOnAMount(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	env.must(env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath))
	ws := env.addOn("slow", "seq10/fx")

	if status := must(env.client.Status(ctx(), ws)); status.HasChange() {
		t.Errorf("the workspace on the mount is not clean: %+v", status)
	}
	if err := os.WriteFile(filepath.Join(ws, "f.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status := must(env.client.Status(ctx(), filepath.Join(ws, "f.txt"))); !status.HasChange() {
		t.Error("an edit is not seen from a file of the workspace on the mount")
	}
	must(env.client.Snapshot(ctx(), ws, types.SnapshotRequest{Message: "from the mount"}))

	onMount := fsutil.WithWorkDir(ctx(), slowPath)
	if ls := must(env.client.Ls(onMount, "seq10/fx", types.LsRequest{})); ls.Kind != "asset" {
		t.Errorf("ls of a relative path from the mount: %s, want the asset", ls.Kind)
	}
	if ls := must(env.client.Ls(onMount, ":/seq10/fx@branch=base", types.LsRequest{})); ls.Kind != "object" || ls.Object.WorkspacePath != ws {
		t.Errorf("ls of :/ from the mount: %s at %s, want the branch at %s", ls.Kind, ls.Object.WorkspacePath, ws)
	}

	if _, err := env.client.InitRepo(ctx(), filepath.Join(slowPath, "nested")); !types.IsErrCode(err, types.ErrNestedRepo) {
		t.Errorf("a repo made in a mount: %v, want %s", err, types.ErrNestedRepo)
	}
	if _, err := env.client.MountAdd(ctx(), env.repoPath, "inner", filepath.Join(slowPath, "seq10")); !types.IsErrCode(err, types.ErrNestedRepo) {
		t.Errorf("a mount made in a mount: %v, want %s", err, types.ErrNestedRepo)
	}

	stray := t.TempDir()
	marker, err := config.ReadMountMarker(slowPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteMountMarker(stray, marker); err != nil {
		t.Fatal(err)
	}
	if _, err := env.client.Ls(ctx(), stray, types.LsRequest{}); !types.IsErrCode(err, types.ErrNoRepo) {
		t.Errorf("a marker copied where the repo does not declare it: %v, want %s", err, types.ErrNoRepo)
	}
}

// A source or a product is linked relatively within one root, absolutely across two (a mount, another
// repo): a workspace and the ones it reads keep their links, in a branch and in a snapshot.
func TestALinkIsRelativeWithinARootAndAbsoluteAcrossTwo(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	env.must(env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath))
	other := filepath.Join(filepath.Dir(env.repoPath), "other")
	env.must(env.client.InitRepo(ctx(), other))
	src := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte("lib"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.must(env.client.Add(ctx(), filepath.Join(other, "lib", "chr"), types.AddRequest{Src: src}))

	env.add("seq10/lgt")
	env.add("seq10/anim")
	env.addOn("slow", "seq10/fx")
	env.addOn("slow", "seq10/cache")
	lgt := env.branch("seq10/lgt")
	must(env.client.SourceAdd(ctx(), lgt, env.branch("seq10/anim"), "anim"))
	must(env.client.SourceAdd(ctx(), lgt, env.branch("seq10/fx"), "fx"))
	must(env.client.SourceAdd(ctx(), lgt, filepath.Join(other, "lib", "chr")+"@branch=base", "chr"))
	must(env.client.ProductAdd(ctx(), lgt, env.branch("seq10/cache"), "cache", types.ProductAddRequest{}))
	if err := os.WriteFile(filepath.Join(env.workspaces["seq10/lgt"], "cache", "f.txt"), []byte("baked"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapshot := must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "linked"})).String

	isAbsolute := map[string]bool{"anim": false, "fx": true, "chr": true, "cache": true}
	for _, ws := range []string{env.workspaces["seq10/lgt"], snapshot} {
		for name, wantAbsolute := range isAbsolute {
			link := filepath.Join(ws, name)
			target, err := os.Readlink(link)
			if err != nil {
				t.Errorf("%s: %v", link, err)
				continue
			}
			if filepath.IsAbs(target) != wantAbsolute {
				t.Errorf("%s links to %s, want absolute %v", link, target, wantAbsolute)
			}
			if _, err := os.Stat(filepath.Join(link, "f.txt")); err != nil {
				t.Errorf("%s does not read through: %v", link, err)
			}
		}
	}
}

// The tree index knows the mount of each asset, read from the asset: when it catches up with an asset
// created by another client, and when it is rebuilt. None for an asset on master.
func TestTheTreeIndexKnowsTheMountOfAnAsset(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	slow := must(env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath)).Mounts[0].UID
	env.add("seq10/lgt")

	isIndexedOn := func(label string, client *Client, assetPath, want string) {
		t.Helper()
		err := client.withOperation(ctx(), env.repoPath, func(opctx *opcontext.OperationContext, _ string) error {
			index, err := opctx.TreeIndex(ctx(), env.repoPath)
			if err != nil {
				return err
			}
			if got := index.PathToID[assetPath].Mount; got != want {
				t.Errorf("%s: %s is indexed on %q, want %q", label, assetPath, got, want)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	following := newClient(t)
	isIndexedOn("before", following, "seq10/lgt", "")
	env.addOn("slow", "seq10/fx")
	isIndexedOn("caught up", following, "seq10/fx", slow)
	isIndexedOn("caught up", following, "seq10/lgt", "")

	if err := os.Remove(filepath.Join(env.repoPath, ".vit", "cache", "tree_index.json")); err != nil {
		t.Fatal(err)
	}
	isIndexedOn("rebuilt", newClient(t), "seq10/fx", slow)
	isIndexedOn("rebuilt", newClient(t), "seq10/lgt", "")
}

// ls tells the mount of an asset not on master: in the listing of its directory, of the asset, and of its
// objects; nothing for an asset on master.
func TestLsTellsTheMountOfAnAsset(t *testing.T) {
	env := newLocksEnv(t)
	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	env.must(env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath))
	env.add("seq10/lgt")
	env.addOn("slow", "seq10/fx")

	dir := must(env.client.Ls(ctx(), env.abs("seq10"), types.LsRequest{}))
	mounts := map[string]string{}
	for _, c := range dir.Children {
		mounts[c.Name] = c.Mount
	}
	if mounts["fx"] != "slow" || mounts["lgt"] != "" {
		t.Errorf("the mounts of the directory's assets: %v, want fx on slow, lgt on master", mounts)
	}
	if got := dir.ToStringSlice(); !slices.Equal(got, []string{"fx  [slow]", "lgt"}) {
		t.Errorf("the directory reads %q", got)
	}

	if asset := must(env.client.Ls(ctx(), env.abs("seq10/fx"), types.LsRequest{})); asset.Mount != "slow" || asset.ToStringSlice()[0] != "mount   slow" {
		t.Errorf("the asset on slow lists %q (mount %q)", asset.ToStringSlice(), asset.Mount)
	}
	if asset := must(env.client.Ls(ctx(), env.abs("seq10/lgt"), types.LsRequest{})); asset.Mount != "" {
		t.Errorf("the asset on master tells the mount %q", asset.Mount)
	}
	object := must(env.client.Ls(ctx(), env.branch("seq10/fx"), types.LsRequest{}))
	if object.Object.Mount != "slow" || !slices.Contains(object.ToStringSlice(), "  mount  : slow") {
		t.Errorf("the branch on slow lists %q (mount %q)", object.ToStringSlice(), object.Object.Mount)
	}
}

// A repo that declares no mount has every asset on master: rebuilding its tree index reads no asset (an
// unreadable one does not fail it), where a repo with a mount reads them all.
func TestTheTreeIndexOfARepoWithNoMountReadsNoAsset(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/lgt")
	assets, err := filepath.Glob(filepath.Join(env.repoPath, ".vit", "store", "docs", "*", "asset_*.json"))
	if err != nil || len(assets) != 1 {
		t.Fatalf("the asset files: %v (%v)", assets, err)
	}
	if err := os.WriteFile(assets[0], []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	cacheFile := filepath.Join(env.repoPath, ".vit", "cache", "tree_index.json")
	if err := os.Remove(cacheFile); err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(t).Ls(ctx(), env.abs("seq10"), types.LsRequest{}); err != nil {
		t.Fatalf("the index of a repo with no mount read an asset: %v", err)
	}

	slowPath, cleanup := testutils.TempDir(t, "vit-mount-*")
	t.Cleanup(cleanup)
	env.must(env.client.MountAdd(ctx(), env.repoPath, "slow", slowPath))
	if err := os.Remove(cacheFile); err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(t).Ls(ctx(), env.abs("seq10"), types.LsRequest{}); err == nil {
		t.Fatal("the index of a repo with a mount did not read its assets")
	}
}

// -- FILE LOCAL -------------------------------------------------------------

// addOn adds an asset on the mount named mount.
func (e *locksEnv) addOn(mount, assetPath string) string {
	e.t.Helper()
	src := filepath.Join(e.t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte(assetPath), 0o644); err != nil {
		e.t.Fatal(err)
	}
	added, err := e.client.Add(ctx(), e.abs(assetPath), types.AddRequest{Src: src, Mount: mount})
	if err != nil {
		e.t.Fatal(err)
	}
	e.workspaces[assetPath] = added.String
	return added.String
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
