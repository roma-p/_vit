package vit_test

import (
	"os"
	"path/filepath"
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

// source push finds its consumers through the readers alone: the reverse edges are not read.
func TestSourcePushFindsItsConsumersThroughTheReaders(t *testing.T) {
	env := newVitEnv(t)
	rig := must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")})).String
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "v1"}))
	anim := must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a")})).String
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.abs("asset/rig")+"@tag=approved", "rig"))
	if err := os.RemoveAll(filepath.Join(env.repoPath, ".vit", "store", "rdeps")); err != nil {
		t.Fatal(err)
	}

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
