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
// character, or an unknown flag are refused.
func TestSubassetRulesAreRefusedWhatTheyCannotHold(t *testing.T) {
	valid := types.SubassetRules{{Name: "aov_{aov}", Template: "render/{aov}/{aov}.####.exr"}, {Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{types.SubassetPreview}}}
	if err := CheckSubassetRules(valid); err != nil {
		t.Errorf("valid rules: %v", err)
	}
	cases := map[string]types.SubassetRule{
		"a bad template":       {Name: "aov", Template: "render/{aov"},
		"a variable not there": {Name: "aov_{layer}", Template: "render/{aov}/{aov}.####.exr"},
		"a reserved character": {Name: "a,b", Template: "a.exr"},
		"an empty name":        {Name: "", Template: "a.exr"},
		"an unknown flag":      {Name: "thumb", Template: "thumb.jpg", Flags: []types.SubassetFlag{"hidden"}},
	}
	for label, rule := range cases {
		if err := CheckSubassetRules(types.SubassetRules{rule}); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
	}
}
