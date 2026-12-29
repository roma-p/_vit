package blob

import (
	"slices"
	"testing"

	"vit/internal/types"
)

// The subassets of a content: an AOV per render folder with its frame range and the frames it misses, a
// primary scene, a preview thumbnail, a proxy folder; a file two rules match goes to the last one.
func TestTheSubassetsOfAContentAreDetected(t *testing.T) {
	rules := types.SubassetRules{
		{Name: "scene", Template: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
		{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"},
		{Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}},
		{Name: "proxy", Template: "proxy/"},
		{Name: "beauty_hero", Template: "render/beauty/beauty.1003.exr"},
	}
	paths := []string{
		"scene.hip", "thumb.jpg", "notes.txt", "proxy/a.mov", "proxy/1k/a.mov",
		"render/beauty/beauty.1001.exr", "render/beauty/beauty.1002.exr", "render/beauty/beauty.1003.exr",
		"render/diffuse/diffuse.1001.exr", "render/diffuse/diffuse.1004.exr",
	}
	got, err := DetectSubassets(rules, paths)
	if err != nil {
		t.Fatal(err)
	}
	want := []types.DetectedSubasset{
		{Name: "aov_beauty", Kind: types.SubassetSequence, Path: "render/beauty/beauty.####.exr", First: 1001, Last: 1002, Frames: 2},
		{Name: "aov_diffuse", Kind: types.SubassetSequence, Path: "render/diffuse/diffuse.####.exr", First: 1001, Last: 1004, Frames: 2, Missing: 2},
		{Name: "beauty_hero", Kind: types.SubassetFile, Path: "render/beauty/beauty.1003.exr"},
		{Name: "proxy", Kind: types.SubassetFolder, Path: "proxy/"},
		{Name: "scene", Kind: types.SubassetFile, Path: "scene.hip", Flags: []types.SubassetFlag{types.SubassetPrimary}},
		{Name: "thumb", Kind: types.SubassetFile, Path: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}},
	}
	if len(got) != len(want) {
		t.Fatalf("detected %+v, want %+v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		isSame := g.Name == w.Name && g.Kind == w.Kind && g.Path == w.Path && slices.Equal(g.Flags, w.Flags) &&
			g.First == w.First && g.Last == w.Last && g.Frames == w.Frames && g.Missing == w.Missing
		if !isSame {
			t.Errorf("detected %+v, want %+v", g, w)
		}
	}
}

// Rules with a bad template, a name using a variable its template has not or holding a reserved
// character, an unknown flag, or a primary that is not one file with no variable, or two, are refused;
// previews are many.
func TestSubassetRulesAreRefusedWhatTheyCannotHold(t *testing.T) {
	valid := types.SubassetRules{{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"}, {Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}}}
	if err := CheckSubassetRules(valid); err != nil {
		t.Errorf("valid rules: %v", err)
	}
	primary := []types.SubassetFlag{types.SubassetPrimary}
	cases := map[string]types.SubassetRules{
		"a bad template":       {{Name: "aov", Template: "render/{aov"}},
		"a variable not there": {{Name: "aov_{layer}", Template: "render/{aov}/{aov}.####.exr"}},
		"a reserved character": {{Name: "a,b", Template: "a.exr"}},
		"an empty name":        {{Name: "", Template: "a.exr"}},
		"an unknown flag":      {{Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{"hidden"}}},
		"a primary folder":     {{Name: "scene", Template: "scene/", Flags: primary}},
		"a primary sequence":   {{Name: "scene", Template: "scene.####.hip", Flags: primary}},
		"a primary variable":   {{Name: "scene", Template: "{name}.hip", Flags: primary}},
		"two primaries":        {{Name: "scene", Template: "scene.hip", Flags: primary}, {Name: "comp", Template: "comp.nk", Flags: primary}},
	}
	for label, rules := range cases {
		if err := CheckSubassetRules(rules); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
	}
	previews := []types.SubassetFlag{types.SubassetPreview}
	manyPreviews := types.SubassetRules{
		{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr", Flags: previews},
		{Name: "thumb", Template: "thumb.jpg", Flags: previews},
		{Name: "scene", Template: "scene.hip", Flags: primary},
	}
	if err := CheckSubassetRules(manyPreviews); err != nil {
		t.Errorf("many previews and one primary: %v", err)
	}
}
