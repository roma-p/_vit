package vit_test

import (
	"path/filepath"
	"testing"

	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

func TestSourcePush_updatesAllLiveConsumers(t *testing.T) {
	env := newVitEnv(t)

	rigB := must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")})).String
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v1 approved"}))

	shots := []string{"shot0010", "shot0020", "shot0030"}
	animB := map[string]string{}
	for _, s := range shots {
		ap := "seq/" + s + "/anim"
		animB[s] = must(env.Add(ctx, env.abs(ap), types.AddRequest{Src: env.fileSrc("anim.ma", s)})).String
		must(env.SourceAdd(ctx, env.branchRef(ap), env.abs("asset/rig")+"@tag=approved", "rig"))
		testutils.AssertEqual(t, env.read(filepath.Join(animB[s], "rig", "rig.ma")), "rig v1")
	}

	env.editFile(filepath.Join(rigB, "rig.ma"), "rig v2")
	must(env.Snapshot(ctx, env.branchRef("asset/rig"), types.SnapshotRequest{Message: "rig v2"}))
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v2 approved"}))

	testutils.AssertEqual(t, env.read(filepath.Join(animB["shot0010"], "rig", "rig.ma")), "rig v1")
	res := must(env.SourcePush(ctx, env.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 3 {
		t.Fatalf("expected 3 consumers pushed, got %d", len(res.Consumers))
	}
	for _, s := range shots {
		testutils.AssertEqual(t, env.read(filepath.Join(animB[s], "rig", "rig.ma")), "rig v2")
	}
}

func TestSourcePush_noopWhenUpToDate(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")}))
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig approved"}))
	must(env.Add(ctx, env.abs("seq/shot0010/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a")}))
	must(env.SourceAdd(ctx, env.branchRef("seq/shot0010/anim"), env.abs("asset/rig")+"@tag=approved", "rig"))

	res := must(env.SourcePush(ctx, env.abs("asset/rig")+"@tag=approved", nil))

	for _, c := range res.Consumers {
		if len(c.Updates) != 0 {
			t.Fatalf("expected no updates, got %v", c.Updates)
		}
	}
}

// A branch made with branch add inherits the sources of its source branch: source push moves them too.
func TestSourcePush_movesTheSourcesABranchInherited(t *testing.T) {
	env := newVitEnv(t)
	rigB := must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "rig v1")})).String
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v1 approved"}))
	must(env.Add(ctx, env.abs("seq/shot0010/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "a")}))
	must(env.SourceAdd(ctx, env.branchRef("seq/shot0010/anim"), env.abs("asset/rig")+"@tag=approved", "rig"))
	must(env.Branch(ctx, env.branchRef("seq/shot0010/anim"), types.BranchRequest{Names: []string{"wip"}}))
	wip := filepath.Join(env.abs("seq/shot0010/anim"), "branches", "branch-wip")
	testutils.AssertEqual(t, env.read(filepath.Join(wip, "rig", "rig.ma")), "rig v1")

	env.editFile(filepath.Join(rigB, "rig.ma"), "rig v2")
	must(env.Snapshot(ctx, env.branchRef("asset/rig"), types.SnapshotRequest{Message: "rig v2"}))
	must(env.Tag(ctx, env.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v2 approved"}))
	res := must(env.SourcePush(ctx, env.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 2 {
		t.Fatalf("pushed %d consumers, want base and wip: %+v", len(res.Consumers), res.Consumers)
	}
	testutils.AssertEqual(t, env.read(filepath.Join(wip, "rig", "rig.ma")), "rig v2")
}

// Two repos may hold the same asset path: source push moves the consumer of each.
func TestSourcePush_movesTheConsumersOfTwoReposWithTheSamePath(t *testing.T) {
	a := newVitEnv(t)
	b := a.sibling("repoB")
	rigB := must(a.Add(ctx, a.abs("asset/rig"), types.AddRequest{Src: a.fileSrc("rig.ma", "rig v1")})).String
	must(a.Tag(ctx, a.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v1"}))
	animA := must(a.Add(ctx, a.abs("shot/anim"), types.AddRequest{Src: a.fileSrc("anim.ma", "a")})).String
	animB := must(b.Add(ctx, b.abs("shot/anim"), types.AddRequest{Src: b.fileSrc("anim.ma", "b")})).String
	must(a.SourceAdd(ctx, a.branchRef("shot/anim"), a.abs("asset/rig")+"@tag=approved", "rig"))
	must(b.SourceAdd(ctx, b.branchRef("shot/anim"), a.abs("asset/rig")+"@tag=approved", "rig"))

	a.editFile(filepath.Join(rigB, "rig.ma"), "rig v2")
	must(a.Tag(ctx, a.branchRef("asset/rig"), types.TagRequest{Family: "approved", Message: "rig v2"}))
	res := must(a.SourcePush(ctx, a.abs("asset/rig")+"@tag=approved", nil))

	if len(res.Consumers) != 2 {
		t.Fatalf("pushed %d consumers, want the anim of each repo", len(res.Consumers))
	}
	testutils.AssertEqual(t, a.read(filepath.Join(animA, "rig", "rig.ma")), "rig v2")
	testutils.AssertEqual(t, b.read(filepath.Join(animB, "rig", "rig.ma")), "rig v2")
}
