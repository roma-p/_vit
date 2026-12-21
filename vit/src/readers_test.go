package vit_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

func readerFiles(t *testing.T, repo string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repo, ".vit", "store", "readers", "*", "readers_*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A source add across repos records its reader in the repo it reads, with an intent in each repo's
// history; re-pinning the source writes nothing more there.
func TestACrossRepoSourceAddRecordsItsReaderInTheRepoItReads(t *testing.T) {
	lib := newVitEnv(t)
	shots := lib.sibling("shots")
	rig := must(lib.Add(ctx, lib.abs("asset/rig"), types.AddRequest{Src: lib.fileSrc("rig.ma", "rig v1")})).String
	must(lib.Tag(ctx, lib.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	must(shots.Add(ctx, shots.abs("shot/anim"), types.AddRequest{Src: shots.fileSrc("anim.ma", "a")}))

	must(shots.SourceAdd(ctx, shots.branchRef("shot/anim"), lib.abs("asset/rig")+"@tag=approved", "rig"))

	if files := readerFiles(t, lib.repoPath); len(files) != 1 {
		t.Fatalf("readers in the repo read: %v", files)
	}
	inLib := intentsOf(t, lib.repoPath, types.CommandSourceAdd)
	inShots := intentsOf(t, shots.repoPath, types.CommandSourceAdd)
	if len(inLib) != 1 || countChanges(inLib[0])[types.StoreKindReader] != 1 || len(inShots) != 1 {
		t.Fatalf("intents in the repo read %+v, in the reading repo %+v", inLib, inShots)
	}

	lib.editFile(filepath.Join(rig, "rig.ma"), "rig v2")
	must(lib.Tag(ctx, lib.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v2"}))
	must(shots.SourcePull(ctx, shots.branchRef("shot/anim"), nil))
	for _, e := range intentsOf(t, lib.repoPath, types.CommandSourcePull) {
		if countChanges(e)[types.StoreKindReader] != 0 {
			t.Fatalf("a source pull wrote a reader again: %+v", e)
		}
	}
}

// source push finds its consumers through the readers.
func TestSourcePushFindsItsConsumersThroughTheReaders(t *testing.T) {
	env := newVitEnv(t)
	rig := must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")})).String
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	anim := must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a")})).String
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.abs("asset/rig")+"@tag=approved", "rig"))

	env.editFile(filepath.Join(rig, "rig.ma"), "rig v2")
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v2"}))
	res := must(env.SourcePush(ctx, env.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 1 || len(res.Unreachable) != 0 {
		t.Fatalf("consumers %+v, unreachable %+v", res.Consumers, res.Unreachable)
	}
	testutils.AssertEqual(t, env.read(filepath.Join(anim, "rig", "rig.ma")), "rig v2")
}

// The readers of a repo that is not mounted are reported, not moved, and the others are moved.
func TestSourcePushReportsTheReadersOfARepoNotMounted(t *testing.T) {
	lib := newVitEnv(t)
	shots := lib.sibling("shots")
	rig := must(lib.Add(ctx, lib.abs("asset/rig"), types.AddRequest{Src: lib.fileSrc("rig.ma", "rig v1")})).String
	must(lib.Tag(ctx, lib.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	must(lib.Add(ctx, lib.abs("shot/anim"), types.AddRequest{Src: lib.fileSrc("anim.ma", "a")}))
	must(lib.SourceAdd(ctx, lib.branchRef("shot/anim"), lib.abs("asset/rig")+"@tag=approved", "rig"))
	must(shots.Add(ctx, shots.abs("shot/anim"), types.AddRequest{Src: shots.fileSrc("anim.ma", "b")}))
	must(shots.SourceAdd(ctx, shots.branchRef("shot/anim"), lib.abs("asset/rig")+"@tag=approved", "rig"))
	if err := os.Rename(shots.repoPath, shots.repoPath+".unmounted"); err != nil {
		t.Fatal(err)
	}

	lib.editFile(filepath.Join(rig, "rig.ma"), "rig v2")
	must(lib.Tag(ctx, lib.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v2"}))
	res := must(lib.SourcePush(ctx, lib.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 1 || len(res.Unreachable) != 1 || res.Unreachable[0].Readers != 1 {
		t.Fatalf("consumers %+v, unreachable %+v", res.Consumers, res.Unreachable)
	}
}

// A reader following another spec of the same asset is not moved: only the branches following the
// pushed spec are.
func TestSourcePushMovesOnlyTheBranchesFollowingThePushedSpec(t *testing.T) {
	env := newVitEnv(t)
	rig := must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")})).String
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a")}))
	must(env.Add(ctx, env.abs("shot/lay"), types.AddRequest{Src: env.fileSrc("lay.ma", "l")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.abs("asset/rig")+"@tag=approved", "rig"))
	must(env.SourceAdd(ctx, env.branchRef("shot/lay"), env.branchRef("asset/rig"), "rig"))

	env.editFile(filepath.Join(rig, "rig.ma"), "rig v2")
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v2"}))
	res := must(env.SourcePush(ctx, env.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 1 || res.Consumers[0].Consumer.AssetPath != "shot/anim" {
		t.Fatalf("consumers %+v: want shot/anim only", res.Consumers)
	}
}

// used-by, produced-by and the lineage are found through the readers.
func TestUsedByProducedByAndLineageGoThroughTheReaders(t *testing.T) {
	env := newVitEnv(t)
	ws := env.originWithProduct(t, "shot/lgt", "v1")
	env.editFile(filepath.Join(ws, "render", "out.exr"), "frame1")
	must(env.Tag(ctx, env.branchRef("shot/lgt"), types.TagRequest{Family: "publish", Message: "render"}))
	must(env.Add(ctx, env.abs("shot/cmp"), types.AddRequest{Src: env.fileSrc("comp.nk", "c")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/cmp"), env.abs("render/beauty")+"@tag=publish", "beauty"))

	render := must(env.Ls(ctx, env.abs("render/beauty")+"@tag=publish", types.LsRequest{}))
	if !usedByHas(render, "shot/cmp") || !producedByHas(render, "shot/lgt") {
		t.Fatalf("render used by %+v, produced by %+v", render.Object.UsedBy, render.Object.ProducedBy)
	}
	if !producedByHas(must(env.Ls(ctx, env.branchRef("render/beauty"), types.LsRequest{})), "shot/lgt") {
		t.Fatal("the render branch is not produced by the lighting branch")
	}
	lineage := must(env.Ls(ctx, env.branchRef("shot/cmp"), types.LsRequest{Lineage: -1}))
	if !lineageHas(lineage, types.AssetDependencyProduct, "shot/lgt", "render/beauty") {
		t.Fatalf("comp lineage: %+v", lineage.Object.Lineage)
	}
}

// branch add writes nothing in the repo a source of its branch reads: it works with that repo not
// mounted.
func TestBranchAddWorksWithTheRepoOfASourceNotMounted(t *testing.T) {
	lib := newVitEnv(t)
	shots := lib.sibling("shots")
	must(lib.Add(ctx, lib.abs("asset/rig"), types.AddRequest{Src: lib.fileSrc("rig.ma", "rig v1")}))
	must(lib.Tag(ctx, lib.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	must(shots.Add(ctx, shots.abs("shot/anim"), types.AddRequest{Src: shots.fileSrc("anim.ma", "a")}))
	must(shots.SourceAdd(ctx, shots.branchRef("shot/anim"), lib.abs("asset/rig")+"@tag=approved", "rig"))
	if err := os.Rename(lib.repoPath, lib.repoPath+".unmounted"); err != nil {
		t.Fatal(err)
	}

	must(shots.Branch(ctx, shots.branchRef("shot/anim"), types.BranchRequest{Names: []string{"wip"}}))

	if _, err := os.Stat(lib.repoPath); err == nil {
		t.Fatal("branch add wrote in the repo that is not mounted")
	}
	if err := os.Rename(lib.repoPath+".unmounted", lib.repoPath); err != nil {
		t.Fatal(err)
	}
	wip := must(shots.Ls(ctx, shots.abs("shot/anim")+"@branch=wip", types.LsRequest{}))
	if wip.Object == nil || wip.Object.Dependencies == nil || len(wip.Object.Dependencies.Edges) == 0 {
		t.Fatalf("the new branch lost its source: %+v", wip.Object)
	}
}

// used-by walks the readers down every level: a branch reading a branch that reads the asset uses it, and a
// branch reading the asset on two paths (a diamond) is named once.
func TestUsedByWalksEveryLevelOnce(t *testing.T) {
	env := newVitEnv(t)
	for _, path := range []string{"lib/rig", "seq/sh010", "seq/sh020", "seq/sh030"} {
		must(env.Add(ctx, env.abs(path), types.AddRequest{Src: env.fileSrc("scene.ma", path)}))
	}
	must(env.SourceAdd(ctx, env.branchRef("seq/sh010"), env.branchRef("lib/rig"), "rig"))
	must(env.SourceAdd(ctx, env.branchRef("seq/sh020"), env.branchRef("seq/sh010"), "sh010"))
	must(env.SourceAdd(ctx, env.branchRef("seq/sh030"), env.branchRef("lib/rig"), "rig"))
	must(env.SourceAdd(ctx, env.branchRef("seq/sh030"), env.branchRef("seq/sh010"), "sh010"))

	rig := must(env.Ls(ctx, env.branchRef("lib/rig"), types.LsRequest{}))
	var paths []string
	for _, r := range rig.Object.UsedBy {
		paths = append(paths, r.AssetPath)
	}
	slices.Sort(paths)
	if want := []string{"seq/sh010", "seq/sh020", "seq/sh030"}; !slices.Equal(paths, want) {
		t.Fatalf("lib/rig used by %v, want %v", paths, want)
	}
}
