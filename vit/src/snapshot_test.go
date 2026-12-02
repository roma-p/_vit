package vit_test

import (
	"path/filepath"
	"slices"
	"testing"

	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

func TestCommit_roundTripCleansStatus(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String

	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	testutils.AssertTrue(t, must(env.Status(ctx, branchPath)).HasChange()) // dirty

	must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit a"}))

	assertClean(t, must(env.Status(ctx, branchPath))) // clean again
}

func TestCommit_noChange(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String

	_, err := env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "nothing"})
	assertErrCode(t, err, types.ErrNoChangeToCommit)
}

func TestCommit_presentsCommittedContent(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.dirSrc(map[string]string{
		"a.txt":     "AAA",
		"sub/b.txt": "BBB",
	})})).String

	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit a"})).String

	testutils.AssertEqual(t, env.read(filepath.Join(commitPath, "a.txt")), "WWW")        // edited → captured
	testutils.AssertEqual(t, env.read(filepath.Join(commitPath, "sub", "b.txt")), "BBB") // unchanged → inherited & present
}

func depEdges(t *testing.T, g *types.DepGraph) []string {
	t.Helper()
	if g == nil {
		return nil
	}
	var out []string
	for _, e := range g.Edges {
		out = append(out, e.Consumer.ObjectPath()+" "+e.Provider.RelativePath()+" "+e.Name+" "+string(e.Type))
	}
	slices.Sort(out)
	return out
}

// After a snapshot the branch head's closure is derived from the commit's: it must be the closure
// rebuilt from the truth.
func TestSnapshotCachesTheClosureTheTruthGives(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("lib/surf"), types.AddRequest{Src: env.fileSrc("surf.ma", "s1")}))
	must(env.Tag(ctx, env.branchRef("lib/surf"), types.TagRequest{Family: "approved", Message: "ok"}))
	must(env.Add(ctx, env.abs("shot/layout"), types.AddRequest{Src: env.fileSrc("layout.ma", "l1")}))
	ws := must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a1")})).String
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.abs("lib/surf")+"@tag=approved", ".src/surf"))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("shot/layout"), ".src/layout"))
	env.editFile(filepath.Join(ws, "anim.ma"), "anim v2")
	snapshot := must(env.Snapshot(ctx, env.branchRef("shot/anim"), types.SnapshotRequest{Message: "v2"})).String

	views := []string{env.branchRef("shot/anim"), snapshot}
	cached := make([][]string, len(views))
	for i, v := range views {
		cached[i] = depEdges(t, must(env.Ls(ctx, v, types.LsRequest{})).Object.Dependencies)
		if len(cached[i]) != 2 {
			t.Fatalf("%s: cached edges %v", v, cached[i])
		}
	}
	env.dropDepGraphCache(t)
	for i, v := range views {
		if rebuilt := depEdges(t, must(env.Ls(ctx, v, types.LsRequest{})).Object.Dependencies); !slices.Equal(rebuilt, cached[i]) {
			t.Fatalf("%s: cached %v, rebuilt from the truth %v", v, cached[i], rebuilt)
		}
	}
}
