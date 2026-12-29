package vit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
