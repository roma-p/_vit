package db

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func metaOpctx() *opcontext.OperationContext {
	return &opcontext.OperationContext{JSONPool: fsutil.NewJSONHandlerPool()}
}

func at(opctx *opcontext.OperationContext, ms int64) *opcontext.OperationContext {
	opctx.TimeStamp = time.UnixMilli(ms)
	return opctx
}

func metaAsset() (*types.Asset, *types.RepoRef) {
	repoRef := &types.RepoRef{Path: "/repo", Site: "siteA"}
	a := &types.Asset{
		AssetUID:  "0123456789abcdef0123456789abcdef",
		Commits:   map[string]*types.AssetCommit{"c1": {}},
		Branches:  map[string]*types.AssetCommit{"base": {}},
		AssetPath: "seq/sh010/lgt",
	}
	a.SetTag("approved", "siteA", "001", &types.AssetTag{Commit: "c1"})
	return a, repoRef
}

func metaRefs(repoRef *types.RepoRef, assetPath string) map[string]*types.Ref {
	return map[string]*types.Ref{
		"commit": types.NewRefCommit(repoRef, assetPath, "c1"),
		"branch": types.NewRefBranch(repoRef, assetPath, "base"),
		"tag":    types.NewRefTag(repoRef, assetPath, "approved", "001", "siteA"),
	}
}

func TestSmallMetaStayInTheObject(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	for kind, ref := range metaRefs(repoRef, a.AssetPath) {
		if err := SetObjectMeta(at(opctx, 10), repo, a, ref, map[string]json.RawMessage{"fps": json.RawMessage(`24`)}, nil); err != nil {
			t.Fatal(kind, err)
		}
		meta, inFile, _ := objectMeta(a, ref)
		if *inFile || string((*meta)["fps"].V) != "24" {
			t.Fatalf("%s: inline %v file %v", kind, *meta, *inFile)
		}
		if _, err := os.Stat(pathObjectMeta(repo, a, ref)); !os.IsNotExist(err) {
			t.Fatalf("%s: a document was written for small meta", kind)
		}
	}
}

func TestBigMetaMoveToTheirDocumentAndBack(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	big := json.RawMessage(`{"nodes":["` + strings.Repeat("n", metaInlineMax) + `"]}`)
	for kind, ref := range metaRefs(repoRef, a.AssetPath) {
		if err := SetObjectMeta(at(opctx, 10), repo, a, ref, map[string]json.RawMessage{"fps": json.RawMessage(`24`), "scene": big}, nil); err != nil {
			t.Fatal(kind, err)
		}
		meta, inFile, _ := objectMeta(a, ref)
		if !*inFile || *meta != nil {
			t.Fatalf("%s: inline %v file %v", kind, *meta, *inFile)
		}
		got, err := GetObjectMeta(opctx, repo, a, ref)
		if err != nil || string(got.GetLive()["fps"]) != "24" || len(got.GetLive()["scene"]) < metaInlineMax {
			t.Fatalf("%s: read back %v (%v)", kind, got, err)
		}

		if err := SetObjectMeta(at(opctx, 20), repo, a, ref, nil, []string{"scene"}); err != nil {
			t.Fatal(kind, err)
		}
		meta, inFile, _ = objectMeta(a, ref)
		if *inFile || string((*meta)["fps"].V) != "24" || !(*meta)["scene"].Rm {
			t.Fatalf("%s: back inline %v file %v", kind, *meta, *inFile)
		}
	}
}

func TestAMetaDocumentWithoutItsMarkerIsIgnored(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	ref := types.NewRefCommit(repoRef, a.AssetPath, "c1")
	if err := SetObjectMeta(at(opctx, 10), repo, a, ref, map[string]json.RawMessage{"dcc": json.RawMessage(`"maya"`)}, nil); err != nil {
		t.Fatal(err)
	}
	path := pathObjectMeta(repo, a, ref)
	if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"dcc":{"v":"houdini","t":20}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := GetObjectMeta(opctx, repo, a, ref)
	if err != nil || string(got.GetLive()["dcc"]) != `"maya"` {
		t.Fatalf("got %v (%v): the inline meta must stay the truth without the marker", got, err)
	}
}

func TestMetaNeedAnObjectThatExists(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	set := map[string]json.RawMessage{"fps": json.RawMessage(`24`)}
	if err := SetObjectMeta(at(opctx, 1), repo, a, types.NewRefCommit(repoRef, a.AssetPath, "nope"), set, nil); !types.IsErrCode(err, types.ErrAssetObjectNotFound) {
		t.Fatalf("unknown commit: %v", err)
	}
	if err := SetObjectMeta(at(opctx, 1), repo, a, types.NewRefTagFloating(repoRef, a.AssetPath, "approved", "siteA"), set, nil); !types.IsErrCode(err, types.ErrMeta) {
		t.Fatalf("floating tag: %v", err)
	}
}

func TestInlineMetaAreDroppedWhenTheyMoveToTheirDocument(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	ref := types.NewRefBranch(repoRef, a.AssetPath, "base")
	if err := SetObjectMeta(at(opctx, 10), repo, a, ref, map[string]json.RawMessage{"fps": json.RawMessage(`24`)}, nil); err != nil {
		t.Fatal(err)
	}
	big := json.RawMessage(`"` + strings.Repeat("x", metaInlineMax) + `"`)
	if err := SetObjectMeta(at(opctx, 20), repo, a, ref, map[string]json.RawMessage{"scene": big}, nil); err != nil {
		t.Fatal(err)
	}
	if b := a.Branches["base"]; !b.MetaFile || b.Meta != nil {
		t.Fatalf("after the move: inline %v, marker %v", b.Meta, b.MetaFile)
	}
	got, err := GetObjectMeta(opctx, repo, a, ref)
	if err != nil || string(got.GetLive()["fps"]) != "24" {
		t.Fatalf("the document lost the former inline meta: %v (%v)", got, err)
	}
}

func TestTagsOfTwoSitesHaveTheirOwnMetaDocument(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	a.SetTag("approved", "siteB", "001", &types.AssetTag{Commit: "c1"})
	big := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"scene": json.RawMessage(`"` + v + strings.Repeat("x", metaInlineMax) + `"`)}
	}
	refA := types.NewRefTag(repoRef, a.AssetPath, "approved", "001", "siteA")
	refB := types.NewRefTag(repoRef, a.AssetPath, "approved", "001", "siteB")
	if err := SetObjectMeta(at(opctx, 10), repo, a, refA, big("a"), nil); err != nil {
		t.Fatal(err)
	}
	if err := SetObjectMeta(at(opctx, 10), repo, a, refB, big("b"), nil); err != nil {
		t.Fatal(err)
	}
	gotA, _ := GetObjectMeta(opctx, repo, a, refA)
	if !strings.HasPrefix(string(gotA.GetLive()["scene"]), `"a`) {
		t.Fatal("the tag of another site overwrote this one's meta")
	}
}

func TestResolveMetaRefNamesTheObject(t *testing.T) {
	a, repoRef := metaAsset()
	a.Commits["c1"].IsSnapshot, a.Commits["c1"].Author = true, "bob"
	a.SetTag("approved", "siteA", "002", &types.AssetTag{Commit: "c1"})

	snap := types.NewRefEmpty(repoRef.Path, a.AssetPath)
	snap.RefType, snap.SnapshotKey = types.RefTypeCommit, a.Commits["c1"].SnapshotKey("c1")
	got, err := ResolveMetaRef(a, snap)
	if err != nil || got.CommitID != "c1" {
		t.Fatalf("snapshot: %+v (%v)", got, err)
	}
	got, err = ResolveMetaRef(a, types.NewRefTagFloating(repoRef, a.AssetPath, "approved", "siteA"))
	if err != nil || got.TagName != "002" {
		t.Fatalf("floating tag: %+v (%v)", got, err)
	}
}

func TestATagShowsTheMetaOfItsCommitUnderItsOwn(t *testing.T) {
	opctx := metaOpctx()
	repo := t.TempDir()
	a, repoRef := metaAsset()
	commit := types.NewRefCommit(repoRef, a.AssetPath, "c1")
	tag := types.NewRefTag(repoRef, a.AssetPath, "approved", "001", "siteA")
	set := map[string]json.RawMessage{
		"fps": json.RawMessage(`24`), "dcc": json.RawMessage(`"maya"`), "frames": json.RawMessage(`120`),
	}
	if err := SetObjectMeta(at(opctx, 10), repo, a, commit, set, nil); err != nil {
		t.Fatal(err)
	}
	if err := SetObjectMeta(at(opctx, 20), repo, a, tag, map[string]json.RawMessage{"fps": json.RawMessage(`25`)}, []string{"dcc"}); err != nil {
		t.Fatal(err)
	}

	got, err := GetVisibleMeta(opctx, repo, a, tag)
	if live := got.GetLive(); err != nil || len(live) != 2 || string(live["fps"]) != "25" || string(live["frames"]) != "120" {
		t.Fatalf("tag: %v (%v)", live, err)
	}
	got, _ = GetVisibleMeta(opctx, repo, a, commit)
	if live := got.GetLive(); len(live) != 3 || string(live["fps"]) != "24" {
		t.Fatalf("commit: %v", live)
	}
}

// A big meta document is written by the flush, with the asset: an operation that fails before it
// leaves the former document as it was.
func TestABigMetaDocumentIsWrittenOnlyByTheFlush(t *testing.T) {
	repo := t.TempDir()
	a, repoRef := metaAsset()
	ref := types.NewRefBranch(repoRef, a.AssetPath, "base")
	big := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"scene": json.RawMessage(`"` + strings.Repeat(v, metaInlineMax) + `"`)}
	}
	first := metaOpctx()
	if err := SetObjectMeta(at(first, 10), repo, a, ref, big("a"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pathObjectMeta(repo, a, ref)); !os.IsNotExist(err) {
		t.Fatal("the document was written before the flush")
	}
	if err := first.JSONPool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}

	aborted := metaOpctx()
	if err := SetObjectMeta(at(aborted, 20), repo, a, ref, big("b"), nil); err != nil {
		t.Fatal(err)
	}
	aborted.JSONPool.ReleaseAll()

	got, err := GetObjectMeta(metaOpctx(), repo, a, ref)
	if err != nil || !strings.HasPrefix(string(got.GetLive()["scene"]), `"aaa`) {
		t.Fatalf("an aborted change reached the document: %.20s (%v)", got.GetLive()["scene"], err)
	}
}

// Big meta changed in their document leave the asset JSON as it was: it is not written again.
func TestChangingBigMetaDoesNotRewriteTheAsset(t *testing.T) {
	repo := t.TempDir()
	a, repoRef := metaAsset()
	ref := types.NewRefBranch(repoRef, a.AssetPath, "base")
	big := func(v string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"scene": json.RawMessage(`"` + strings.Repeat(v, metaInlineMax) + `"`)}
	}
	assetPath := pathJSONAsset(repo, a.AssetUID)
	opctx := metaOpctx()
	h, err := fsutil.ResolveHandler(context.Background(), opctx.JSONPool, assetPath, true, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetObjectMeta(at(opctx, 10), repo, h.Data, ref, big("a"), nil); err != nil {
		t.Fatal(err)
	}
	if err := opctx.JSONPool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}
	opctx.JSONPool.ReleaseAll()
	before, _ := os.Stat(assetPath)

	opctx = metaOpctx()
	defer opctx.JSONPool.ReleaseAll()
	h, err = fsutil.ResolveHandler[types.Asset](context.Background(), opctx.JSONPool, assetPath, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := SetObjectMeta(at(opctx, 20), repo, h.Data, ref, big("b"), nil); err != nil {
		t.Fatal(err)
	}
	if err := opctx.JSONPool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}

	after, _ := os.Stat(assetPath)
	if !os.SameFile(before, after) {
		t.Fatal("the asset JSON was written again")
	}
	got, err := GetObjectMeta(metaOpctx(), repo, h.Data, ref)
	if err != nil || !strings.HasPrefix(string(got.GetLive()["scene"]), `"bbb`) {
		t.Fatalf("the document did not get the change: %.20s (%v)", got.GetLive()["scene"], err)
	}
}
