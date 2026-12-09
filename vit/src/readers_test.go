package vit_test

import (
	"path/filepath"
	"testing"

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
