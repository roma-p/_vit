package vit_test

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vit/internal/history"
	testutils "vit/internal/testhelpers"
	"vit/internal/types"
)

func TestMeta_setReplacesTheValueOfAKey(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String

	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `range={"in":1001,"out":1100}`)))
	res := must(env.MetaSet(ctx, branchPath, metaValues(`range={"in":1001,"out":1120}`)))

	testutils.AssertEqual(t, metaPairs(res), `fps=24 range={"in":1001,"out":1120}`)
}

func TestMeta_rmHidesTheKeyAndRefusesAnUnknownOne(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `dcc="maya"`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaRm(ctx, branchPath, []string{"dcc"}))), `fps=24`)

	_, err := env.MetaRm(ctx, branchPath, []string{"dcc"})
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_aSnapshotRefNamesItsCommit(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String
	snapshotRef := env.abs("props/table") + "@snapshot=" + strings.TrimPrefix(filepath.Base(commitPath), "snapshot-base-")

	must(env.MetaSet(ctx, snapshotRef, metaValues(`frames=120`)))
	res := must(env.MetaSet(ctx, commitPath, metaValues(`fps=24`)))

	testutils.AssertTrue(t, strings.Contains(res.Ref, "@commit="))
	testutils.AssertEqual(t, metaPairs(res), `fps=24 frames=120`)
}

func TestMeta_aTagOverridesAndHidesTheMetaOfItsCommit(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String
	must(env.MetaSet(ctx, commitPath, metaValues(`fps=24`, `dcc="maya"`, `frames=120`)))
	tagPath := must(env.Tag(ctx, commitPath, types.TagRequest{Family: "review", Message: "r1"})).String

	must(env.MetaSet(ctx, tagPath, metaValues(`fps=25`)))
	res := must(env.MetaRm(ctx, tagPath, []string{"dcc"}))

	testutils.AssertEqual(t, metaPairs(res), `fps=25 frames=120`)
}

func TestMeta_aFloatingTagIsNotWritten(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.Tag(ctx, branchPath, types.TagRequest{Family: "review", Message: "r1"}))

	_, err := env.MetaSet(ctx, env.abs("props/table")+"@tag=review", metaValues(`fps=24`))
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_bigMetaGoToTheirDocument(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	aovs := make([]string, 200)
	for i := range aovs {
		aovs[i] = `"aov_` + strings.Repeat("x", 8) + `"`
	}

	res := must(env.MetaSet(ctx, branchPath, metaValues(`aovs=[`+strings.Join(aovs, ",")+`]`, `fps=24`)))

	testutils.AssertEqual(t, string(res.Meta["fps"]), `24`)
	testutils.AssertTrue(t, len(res.Meta["aovs"]) > 2000)
	docs := must(filepath.Glob(filepath.Join(env.repoPath, ".vit", "store", "docs", "*", "meta_*.json")))
	testutils.AssertEqual(t, len(docs), 1)
}

func TestMeta_refusesNoKeyAndAValueThatIsNotJSON(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String

	_, err := env.MetaSet(ctx, branchPath, nil)
	assertErrCode(t, err, types.ErrMeta)
	_, err = env.MetaSet(ctx, branchPath, map[string]json.RawMessage{"fps": json.RawMessage(`{`)})
	assertErrCode(t, err, types.ErrMeta)
	_, err = env.MetaRm(ctx, branchPath, nil)
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_isRecordedInTheHistory(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`)))
	must(env.MetaRm(ctx, branchPath, []string{"fps"}))

	var details []string
	for _, e := range history.DropOutcomes(must(history.ReadAllSites(env.repoPath))) {
		if e.Command == types.CommandMetaSet || e.Command == types.CommandMetaRm {
			details = append(details, string(e.Command)+" "+e.Details)
		}
	}
	slices.Sort(details)
	testutils.AssertEqual(t, strings.Join(details, ", "), "meta-rm -fps, meta-set fps=24")
}

func TestMeta_lsReadsBackTheMetaOfABranch(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `range={"in":1001,"out":1120}`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, branchPath))), `fps=24 range={"in":1001,"out":1120}`)
}

func TestMeta_lsOfASnapshotIsItsCommitNotItsBranch(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String
	snapshotRef := env.abs("props/table") + "@snapshot=" + strings.TrimPrefix(filepath.Base(commitPath), "snapshot-base-")
	must(env.MetaSet(ctx, commitPath, metaValues(`frames=120`)))

	res := must(env.MetaLs(ctx, snapshotRef))

	testutils.AssertTrue(t, strings.Contains(res.Ref, "@commit="))
	testutils.AssertEqual(t, metaPairs(res), `frames=120`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, branchPath))), ``)
}

func TestMeta_lsOfATagShowsItsCommitMetaUnderItsOwn(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String
	must(env.MetaSet(ctx, commitPath, metaValues(`fps=24`, `dcc="maya"`, `frames=120`)))
	tagPath := must(env.Tag(ctx, commitPath, types.TagRequest{Family: "review", Message: "r1"})).String
	must(env.MetaSet(ctx, tagPath, metaValues(`fps=25`)))
	must(env.MetaRm(ctx, tagPath, []string{"dcc"}))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, tagPath))), `fps=25 frames=120`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath))), `dcc="maya" fps=24 frames=120`)
}

func TestMeta_lsOfAFloatingTagReadsItsLatestVersion(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, must(env.Tag(ctx, branchPath, types.TagRequest{Family: "review", Message: "r1"})).String, metaValues(`note="v1"`)))
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	must(env.MetaSet(ctx, must(env.Tag(ctx, branchPath, types.TagRequest{Family: "review", Message: "r2"})).String, metaValues(`note="v2"`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, env.abs("props/table")+"@tag=review"))), `note="v2"`)
}

func TestMeta_lsReadsBigMetaBackFromTheirDocument(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	aovs := make([]string, 200)
	for i := range aovs {
		aovs[i] = `"aov_` + strings.Repeat("x", 8) + `"`
	}
	must(env.MetaSet(ctx, branchPath, metaValues(`aovs=[`+strings.Join(aovs, ",")+`]`, `fps=24`)))

	got := must(env.MetaLs(ctx, branchPath))

	testutils.AssertEqual(t, string(got.Meta["fps"]), `24`)
	testutils.AssertTrue(t, len(got.Meta["aovs"]) > 2000)
}

func TestMeta_lsKeepsOnlyTheKeysAsked(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String
	must(env.MetaSet(ctx, commitPath, metaValues(`fps=24`, `dcc="maya"`, `frames=120`)))
	tagPath := must(env.Tag(ctx, commitPath, types.TagRequest{Family: "review", Message: "r1"})).String
	must(env.MetaSet(ctx, tagPath, metaValues(`fps=25`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath, "fps", "frames"))), `fps=24 frames=120`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath, "fps", "colorspace"))), `fps=24`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, tagPath, "fps", "frames"))), `fps=25 frames=120`)
}

func TestMeta_lsReadsIntoANestedValue(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fileDescription={"settings":{"aov":["beauty","diffuse"]}}`, `version.major=2`)))

	res := must(env.MetaLs(ctx, branchPath, "/fileDescription/settings/aov", "/fileDescription/settings/aov/0", "version.major", "/nope"))

	testutils.AssertEqual(t, metaPairs(res), `/fileDescription/settings/aov=["beauty","diffuse"] /fileDescription/settings/aov/0="beauty" version.major=2`)
}

func TestMeta_aSnapshotKeepsACopyOfItsBranchMeta(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `dcc="maya"`)))
	must(env.MetaRm(ctx, branchPath, []string{"dcc"}))
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String

	must(env.MetaSet(ctx, branchPath, metaValues(`fps=25`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath))), `fps=24`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, branchPath))), `fps=25`)
}

func TestMeta_aTagOfADirtyBranchShowsTheBranchMeta(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`)))
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")

	tagPath := must(env.Tag(ctx, branchPath, types.TagRequest{Family: "review", Message: "r1"})).String

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, tagPath))), `fps=24`)
}

func TestMeta_bigBranchMetaAreCopiedToTheirOwnDocument(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	aovs := make([]string, 200)
	for i := range aovs {
		aovs[i] = `"aov_` + strings.Repeat("x", 8) + `"`
	}
	must(env.MetaSet(ctx, branchPath, metaValues(`aovs=[`+strings.Join(aovs, ",")+`]`)))
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit"})).String

	testutils.AssertTrue(t, len(must(env.MetaLs(ctx, commitPath)).Meta["aovs"]) > 2000)
	docs := must(filepath.Glob(filepath.Join(env.repoPath, ".vit", "store", "docs", "*", "meta_*.json")))
	testutils.AssertEqual(t, len(docs), 2)
}

func TestMeta_aSnapshotSetsItsOwnMetaOverItsBranchCopy(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `dcc="maya"`)))
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")

	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{
		Message: "edit", Meta: metaValues(`fps=25`, `frames_rendered=240`),
	})).String

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath))), `dcc="maya" fps=25 frames_rendered=240`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, branchPath))), `dcc="maya" fps=24`)

	env.editFile(filepath.Join(branchPath, "a.txt"), "XXX")
	_, err := env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "bad", Meta: metaValues(`fps={`)})
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_aTagSetsItsOwnMetaOverItsCommit(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit", Meta: metaValues(`fps=24`, `frames=120`)})).String

	tagPath := must(env.Tag(ctx, commitPath, types.TagRequest{Family: "review", Message: "r1", Meta: metaValues(`fps=25`, `note="ok"`)})).String

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, tagPath))), `fps=25 frames=120 note="ok"`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, commitPath))), `fps=24 frames=120`)

	_, err := env.Tag(ctx, commitPath, types.TagRequest{Family: "final", Meta: metaValues(`fps={`)})
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_aNewBranchCopiesItsSourceMetaThenSetsItsOwn(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	must(env.MetaSet(ctx, branchPath, metaValues(`fps=24`, `dcc="maya"`)))

	wip := must(env.Branch(ctx, branchPath, types.BranchRequest{Names: []string{"wip"}, Meta: metaValues(`fps=25`)})).StringList[0]
	must(env.MetaSet(ctx, branchPath, metaValues(`dcc="houdini"`)))

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, wip))), `dcc="maya" fps=25`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, branchPath))), `dcc="houdini" fps=24`)

	_, err := env.Branch(ctx, branchPath, types.BranchRequest{Names: []string{"bad"}, Meta: metaValues(`fps={`)})
	assertErrCode(t, err, types.ErrMeta)
}

func TestMeta_aBranchFromATagCopiesTheMetaTheTagShows(t *testing.T) {
	env := newVitEnv(t)
	branchPath := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{Src: env.fileSrc("a.txt", "AAA")})).String
	env.editFile(filepath.Join(branchPath, "a.txt"), "WWW")
	commitPath := must(env.Snapshot(ctx, branchPath, types.SnapshotRequest{Message: "edit", Meta: metaValues(`fps=24`, `frames=120`)})).String
	tagPath := must(env.Tag(ctx, commitPath, types.TagRequest{Family: "review", Meta: metaValues(`fps=25`)})).String

	fix := must(env.Branch(ctx, tagPath, types.BranchRequest{Names: []string{"fix"}})).StringList[0]

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, fix))), `fps=25 frames=120`)
	latest := must(env.Branch(ctx, env.abs("props/table")+"@tag=review", types.BranchRequest{Names: []string{"latest"}})).StringList[0]
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, latest))), `fps=25 frames=120`)
}

func TestMeta_addSetsItsMetaOnEveryBranchItCreates(t *testing.T) {
	env := newVitEnv(t)
	base := must(env.Add(ctx, env.abs("props/table"), types.AddRequest{
		Src: env.fileSrc("a.txt", "AAA"), Branches: []string{"wip"}, Meta: metaValues(`fps=24`),
	})).String

	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, base))), `fps=24`)
	testutils.AssertEqual(t, metaPairs(must(env.MetaLs(ctx, env.abs("props/table")+"@branch=wip"))), `fps=24`)

	_, err := env.Add(ctx, env.abs("props/chair"), types.AddRequest{Meta: metaValues(`fps={`)})
	assertErrCode(t, err, types.ErrMeta)
}

func metaValues(pairs ...string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(pairs))
	for _, p := range pairs {
		k, v, _ := strings.Cut(p, "=")
		out[k] = json.RawMessage(v)
	}
	return out
}

func metaPairs(r *types.MetaResult) string {
	return strings.Join(r.ToStringSlice(), " ")
}
