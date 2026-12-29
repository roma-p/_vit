package vit

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vit/internal/db"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// An asset keeps the subasset rules it is created with, in their order, and ls shows them; an asset
// created without has none.
func TestAnAssetKeepsItsSubassetRules(t *testing.T) {
	env := newLocksEnv(t)
	rules := types.SubassetRules{
		{Name: "scene", Template: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
		{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"},
		{Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}},
	}
	src := filepath.Join(t.TempDir(), "scene.hip")
	if err := os.WriteFile(src, []byte("scene"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(env.client.Add(ctx(), env.abs("seq10/lgt"), types.AddRequest{Src: src, Subassets: rules}))
	env.add("seq10/cmp")

	asset := must(newClient(t).Ls(ctx(), env.abs("seq10/lgt"), types.LsRequest{}))
	if len(asset.Subassets) != len(rules) {
		t.Fatalf("the rules read back: %+v, want %+v", asset.Subassets, rules)
	}
	for i := range rules {
		isSame := asset.Subassets[i].Name == rules[i].Name && asset.Subassets[i].Template == rules[i].Template && slices.Equal(asset.Subassets[i].Flags, rules[i].Flags)
		if !isSame {
			t.Errorf("rule %d read back: %+v, want %+v", i, asset.Subassets[i], rules[i])
		}
	}
	wantLine := "subassets scene[primary]=scene.hip, aov_{aov}=render/{aov}/{aov}.####.exr, thumb[preview]=thumb.jpg"
	if !slices.Contains(asset.ToStringSlice(), wantLine) {
		t.Errorf("ls of the asset reads %q, want the line %q", asset.ToStringSlice(), wantLine)
	}
	if plain := must(env.client.Ls(ctx(), env.abs("seq10/cmp"), types.LsRequest{})); len(plain.Subassets) != 0 {
		t.Errorf("an asset created with no rules has %+v", plain.Subassets)
	}
}

// Subasset rules with a bad template, a name using a variable its template has not, or an unknown flag are
// refused, and the asset is not created.
func TestAnAssetIsRefusedBadSubassetRules(t *testing.T) {
	env := newLocksEnv(t)
	cases := map[string]types.SubassetRule{
		"a bad template":       {Name: "aov", Template: "render/{aov"},
		"a variable not there": {Name: "aov_{layer}", Template: "render/{aov}/{aov}.####.exr"},
		"an unknown flag":      {Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{"hidden"}},
	}
	for label, rule := range cases {
		src := filepath.Join(t.TempDir(), "scene.hip")
		if err := os.WriteFile(src, []byte(label), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := env.client.Add(ctx(), env.abs("seq10/lgt"), types.AddRequest{Src: src, Subassets: types.SubassetRules{rule}})
		if !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
		if _, err := os.Stat(env.abs("seq10/lgt")); !os.IsNotExist(err) {
			t.Errorf("%s: the asset was created", label)
		}
	}
}

// A product created with subasset rules keeps them; rules without --create, or other rules than the ones
// of a target that exists already, are refused.
func TestAProductIsCreatedWithItsSubassetRules(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")
	rules := types.SubassetRules{{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr", Flags: []types.SubassetFlag{types.SubassetPreview}}}
	target := env.branch("seq10/render")

	if _, err := env.client.ProductAdd(ctx(), lgt, target, "render", types.ProductAddRequest{Subassets: rules}); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("rules without --create: %v, want %s", err, types.ErrInvalidInut)
	}
	withRules := types.ProductAddRequest{Create: true, Subassets: rules}
	must(env.client.ProductAdd(ctx(), lgt, target, "render", withRules))
	if product := must(env.client.Ls(ctx(), env.abs("seq10/render"), types.LsRequest{})); len(product.Subassets) != 1 || product.Subassets[0].String() != rules[0].String() {
		t.Errorf("the product's rules: %+v, want %+v", product.Subassets, rules)
	}

	env.add("seq10/cmp")
	cmp := env.branch("seq10/cmp")
	other := types.ProductAddRequest{Create: true, Subassets: types.SubassetRules{{Name: "beauty", Template: "beauty.####.exr"}}}
	if _, err := env.client.ProductAdd(ctx(), cmp, target, "render", other); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("other rules for a target that exists: %v, want %s", err, types.ErrInvalidInut)
	}
	must(env.client.ProductAdd(ctx(), cmp, target, "render", withRules))
}

// Every new commit records the subassets of its whole content: the first one of an add, a snapshot (the
// unchanged scene and thumbnail kept, moved renders only while the branch had them, ignored files never),
// and the tag of a changed branch; read back by another client.
func TestACommitRecordsTheSubassetsOfItsContent(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	must(env.client.ClassAdd(ctx(), env.repoPath, "volatile", types.PolicyIgnore))
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.hip"), "scene")
	writeFile(t, filepath.Join(src, "thumb.jpg"), "thumb")
	ws := must(env.client.Add(ctx(), env.abs("seq10/lgt"), types.AddRequest{
		Src:     src,
		Classes: types.ClassRules{{Pattern: "render", Class: "image"}, {Pattern: "cache", Class: "volatile"}},
		Subassets: types.SubassetRules{
			{Name: "scene", Template: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
			{Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}},
			{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"},
			{Name: "junk", Template: "cache/junk.bin"},
		},
	})).String
	lgt := env.branch("seq10/lgt")
	isDetected := func(label string, want ...string) {
		t.Helper()
		got := env.commitSubassets(t, "seq10/lgt")
		names := make([]string, len(got))
		for i, d := range got {
			names[i] = d.Name
		}
		if !slices.Equal(names, want) {
			t.Errorf("%s: subassets %v, want %v", label, names, want)
		}
	}
	isDetected("the first commit", "scene", "thumb")

	for _, frame := range []string{"render/beauty/beauty.1001.exr", "render/beauty/beauty.1002.exr", "render/diffuse/diffuse.1001.exr", "render/diffuse/diffuse.1004.exr", "cache/junk.bin"} {
		writeFile(t, filepath.Join(ws, frame), frame)
	}
	must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "render"}))
	isDetected("a snapshot with renders", "aov_beauty", "aov_diffuse", "scene", "thumb")
	for _, d := range env.commitSubassets(t, "seq10/lgt") {
		if d.Name == "aov_diffuse" && (d.First != 1001 || d.Last != 1004 || d.Frames != 2 || d.Missing != 2) {
			t.Errorf("aov_diffuse: %+v, want 1001-1004, 2 frames, 2 missing", d)
		}
	}

	writeFile(t, filepath.Join(ws, "scene.hip"), "edited")
	must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "scene"}))
	isDetected("a snapshot without new renders", "scene", "thumb")

	writeFile(t, filepath.Join(ws, "render", "beauty", "beauty.1001.exr"), "v2")
	must(env.client.Tag(ctx(), lgt, types.TagRequest{Family: "review"}))
	isDetected("the tag of a changed branch", "aov_beauty", "scene", "thumb")
}

// A product's commit records the subassets of the product's rules, found in what the origin captured.
func TestAProductCommitRecordsItsSubassets(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")
	rules := types.SubassetRules{{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr", Flags: []types.SubassetFlag{types.SubassetPreview}}}
	must(env.client.ProductAdd(ctx(), lgt, env.branch("seq10/render"), "render", types.ProductAddRequest{Create: true, Subassets: rules}))
	writeFile(t, filepath.Join(env.workspaces["seq10/lgt"], "render", "render", "beauty", "beauty.1001.exr"), "frame")
	must(env.client.Snapshot(ctx(), lgt, types.SnapshotRequest{Message: "render"}))

	got := env.commitSubassets(t, "seq10/render")
	if len(got) != 1 || got[0].Name != "aov_beauty" || got[0].Frames != 1 || !slices.Equal(got[0].Flags, rules[0].Flags) {
		t.Errorf("the product commit's subassets: %+v, want aov_beauty, 1 frame, preview", got)
	}
}

// commitSubassets reads, with a new client, the subassets of the head commit of assetPath's base branch.
func (e *locksEnv) commitSubassets(t *testing.T, assetPath string) []types.DetectedSubasset {
	t.Helper()
	var subassets []types.DetectedSubasset
	head := e.headCommitID(assetPath)
	withCommitContext(t, newClient(t), e.branch(assetPath), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return err
		}
		subassets = asset.Data.Commits[head].Subassets
		return nil
	})
	return subassets
}

// ls of a snapshot or a tag lists the subassets its commit recorded; ls of a branch lists none unless asked,
// then those its workspace holds now, ignored files left out.
func TestLsListsTheSubassetsOfAnObject(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "volatile", types.PolicyIgnore))
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.hip"), "scene")
	ws := must(env.client.Add(ctx(), env.abs("seq10/lgt"), types.AddRequest{
		Src:     src,
		Classes: types.ClassRules{{Pattern: "cache", Class: "volatile"}},
		Subassets: types.SubassetRules{
			{Name: "scene", Template: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
			{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"},
			{Name: "junk", Template: "cache/junk.bin"},
		},
	})).String
	lgt := env.branch("seq10/lgt")
	for _, frame := range []string{"render/beauty/beauty.1001.exr", "render/beauty/beauty.1003.exr", "cache/junk.bin"} {
		writeFile(t, filepath.Join(ws, frame), frame)
	}
	names := func(r *types.LsResult) []string {
		var out []string
		for _, s := range r.Object.Subassets {
			out = append(out, s.Name)
		}
		return out
	}

	if branch := must(env.client.Ls(ctx(), lgt, types.LsRequest{})); len(branch.Object.Subassets) != 0 {
		t.Errorf("a branch lists subassets unasked: %v", names(branch))
	}
	if branch := must(env.client.Ls(ctx(), lgt, types.LsRequest{Subassets: true})); !slices.Equal(names(branch), []string{"aov_beauty", "scene"}) {
		t.Errorf("a branch's subassets now: %v, want aov_beauty and scene", names(branch))
	}

	must(env.client.Tag(ctx(), lgt, types.TagRequest{Family: "review"}))
	tag := must(env.client.Ls(ctx(), env.abs("seq10/lgt")+"@tag=review", types.LsRequest{}))
	if !slices.Equal(names(tag), []string{"aov_beauty", "scene"}) {
		t.Errorf("the tag's subassets: %v, want aov_beauty and scene", names(tag))
	}
	lines := tag.ToStringSlice()
	for _, want := range []string{
		"    aov_beauty     sequence render/beauty/beauty.####.exr  1001-1003, 2 frames, 1 missing",
		"    scene          file     scene.hip  [primary]",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("ls of the tag reads %q, want the line %q", lines, want)
		}
	}
}
