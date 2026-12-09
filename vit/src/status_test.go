package vit_test

import (
	"path/filepath"
	"testing"

	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

// --- success cases ---------------------------------------------------------

func TestStatus_newlyAddedAsset(t *testing.T) {
	env := newVitEnv(t)
	src := env.dirSrc(map[string]string{
		"a.txt":       "AAA",
		"sub/b.txt":   "BBB",
		"sub/c/d.txt": "DDD",
	})
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: src})).String

	sr1 := must(env.Status(ctx, branchPath))
	testutils.AssertFalse(t, sr1.HasChange())

	sr2 := must(env.Status(ctx, env.abs("props/table@branch=base")))
	testutils.AssertFalse(t, sr2.HasChange())
}

func TestStatus_uncommittedChange(t *testing.T) {
	env := newVitEnv(t)
	src := env.dirSrc(map[string]string{
		"a.txt":       "AAA",
		"sub/b.txt":   "BBB",
		"sub/c/d.txt": "DDD",
	})
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: src})).String

	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	env.editFile(filepath.Join(branchPath, "sub", "c", "d.txt"), "WWW")
	env.editFile(filepath.Join(branchPath, "sub", "c", "NEW", "e.txt"), "WWW")
	env.removeFile(filepath.Join(branchPath, "sub", "b.txt"))

	sr1 := must(env.Status(ctx, branchPath))
	assertChanges(t, sr1, map[string]types.FileChangeType{
		"a.txt":           types.FileChangeEdited,
		"sub/c/d.txt":     types.FileChangeEdited,
		"sub/c/NEW/e.txt": types.FileChangeAdded,
		"sub/b.txt":       types.FileChangeRemoved,
	})
}

// --- error cases -----------------------------------------------------------

func TestStatus_missingAsset_refString(t *testing.T) {
	env := newVitEnv(t)
	_, err := env.Status(ctx, env.abs("ghost")+"@branch=base")
	assertErrCode(t, err, types.ErrPointerNotFound)
}

func TestStatus_missingAsset_workspacePath(t *testing.T) {
	env := newVitEnv(t)
	_, err := env.Status(ctx, env.abs("ghost"))
	assertErrCode(t, err, types.ErrPointerNotFound)
}

func assertChanges(t *testing.T, res *types.StatusResult, want map[string]types.FileChangeType) {
	t.Helper()
	got := make(map[string]types.FileChangeType, len(res.Files))
	for _, f := range res.Files {
		got[f.Path] = f.Type
	}
	if len(got) != len(want) {
		t.Fatalf("status: got %d change(s) %v, want %d %v", len(got), got, len(want), want)
	}
	for path, typ := range want {
		if got[path] != typ {
			t.Fatalf("status: change for %q = %q, want %q (full: %v)", path, got[path], typ, got)
		}
	}
}

// A source added since the last snapshot is a change of the branch: status lists it, and a snapshot
// commits it though no file changed.
func TestStatus_aSourceAddedIsADependencyChange(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("asset/rig"), "rig"))

	status := must(env.Status(ctx, env.branchRef("shot/anim")))
	if len(status.Files) != 0 || len(status.Dependencies) != 1 {
		t.Fatalf("status %+v: want the source added, no file", status)
	}
	d := status.Dependencies[0]
	if d.Name != "rig" || d.Type != types.AssetDependencySource || d.Change != types.DependencyChangeAdded || d.To == nil {
		t.Fatalf("dependency change %+v", d)
	}

	must(env.Snapshot(ctx, env.branchRef("shot/anim"), types.SnapshotRequest{Message: "reads the rig"}))
	assertClean(t, must(env.Status(ctx, env.branchRef("shot/anim"))))
}

// A product captured by a snapshot is no change: the branch follows the product, the commit holds the
// version it captured.
func TestStatus_aCapturedProductIsNoChange(t *testing.T) {
	env := newVitEnv(t)
	ws := env.originWithProduct(t, "shot/lgt", "v1")
	if status := must(env.Status(ctx, env.branchRef("shot/lgt"))); len(status.Dependencies) != 1 {
		t.Fatalf("the product added is not a change: %+v", status)
	}
	env.editFile(filepath.Join(ws, "render", "out.exr"), "frame1")
	must(env.Snapshot(ctx, env.branchRef("shot/lgt"), types.SnapshotRequest{Message: "render"}))

	assertClean(t, must(env.Status(ctx, env.branchRef("shot/lgt"))))
}

// branch add takes a branch whose dependencies changed since its last snapshot: the new branch inherits
// them; only changed files refuse it.
func TestBranchAdd_inheritsDependenciesNotSnapshotted(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("asset/rig"), "rig"))

	must(env.Branch(ctx, env.branchRef("shot/anim"), types.BranchRequest{Names: []string{"wip"}}))

	deps := must(env.Ls(ctx, env.abs("shot/anim")+"@branch=wip", types.LsRequest{})).Object.Dependencies
	if deps == nil || len(deps.Edges) != 1 {
		t.Fatalf("the new branch did not inherit the source: %+v", deps)
	}
}
