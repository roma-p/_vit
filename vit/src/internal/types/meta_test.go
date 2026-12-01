package types

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMetaSetReplacesTheWholeValue(t *testing.T) {
	m := Meta{}
	if err := m.Set("resolution", json.RawMessage(`{"w": 4096, "h": 2160, "pixel": {"aspect": 1}}`), 10); err != nil {
		t.Fatal(err)
	}
	if err := m.Set("resolution", json.RawMessage(`{"w": 2048}`), 20); err != nil {
		t.Fatal(err)
	}
	if got := string(m.GetLive()["resolution"]); got != `{"w":2048}` {
		t.Fatalf("resolution = %s", got)
	}
	if m["resolution"].T != 20 {
		t.Fatalf("t = %d", m["resolution"].T)
	}
}

func TestMetaRemoveLeavesADatedTombstone(t *testing.T) {
	m := Meta{}
	_ = m.Set("aovs", json.RawMessage(`["beauty","diffuse"]`), 10)
	m.Remove("aovs", 30)
	if _, ok := m.GetLive()["aovs"]; ok {
		t.Fatal("a removed meta is still live")
	}
	if v := m["aovs"]; !v.Rm || v.T != 30 || v.V != nil {
		t.Fatalf("tombstone = %+v", v)
	}
	m.Remove("dcc", 40)
	if v := m["dcc"]; !v.Rm || v.T != 40 {
		t.Fatalf("a key not held is not hidden: %+v", v)
	}
}

func TestMetaOverlayLetsTheTopWinAndHide(t *testing.T) {
	base := Meta{}
	_ = base.Set("fps", json.RawMessage(`24`), 10)
	_ = base.Set("dcc", json.RawMessage(`"maya"`), 10)
	_ = base.Set("frames", json.RawMessage(`120`), 10)
	top := Meta{}
	_ = top.Set("fps", json.RawMessage(`25`), 20)
	top.Remove("dcc", 20)

	live := base.Overlay(top).GetLive()
	if len(live) != 2 || string(live["fps"]) != "25" || string(live["frames"]) != "120" {
		t.Fatalf("overlay = %v", live)
	}
	if string(base.GetLive()["dcc"]) != `"maya"` {
		t.Fatal("the overlay changed its base")
	}
}

func TestMetaRefusesAValueThatIsNotJSON(t *testing.T) {
	if err := (Meta{}).Set("dcc", json.RawMessage(`maya`), 1); !IsErrCode(err, ErrMeta) {
		t.Fatalf("want %s, got %v", ErrMeta, err)
	}
}

func TestObjectMetaRoundTripThroughTheAssetStorage(t *testing.T) {
	a := agedAsset(3)
	a.Commits["c001"].Meta = Meta{}
	_ = a.Commits["c001"].Meta.Set("scene", json.RawMessage(`{"nodes":[{"name":"cam","type":"camera"}],"fps":24}`), 1700000000000)
	_ = a.Commits["c001"].Meta.Set("dcc", json.RawMessage(`"maya"`), 1700000000001)
	a.Commits["c001"].Meta.Remove("dcc", 1700000000002)
	a.Branches["base"].MetaFile = true
	tag := a.Tags["approved"]["siteA"]["001"]
	tag.Meta = Meta{}
	_ = tag.Meta.Set("frame_range", json.RawMessage(`[1001,1240]`), 1700000000003)

	back, b := roundTrip(t, a)
	if !reflect.DeepEqual(back, a) {
		t.Fatal("meta do not round-trip")
	}
	var doc struct {
		Commits map[string]struct {
			Meta map[string]json.RawMessage `json:"meta"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got := string(doc.Commits["c001"].Meta["scene"]); got != `{"v":{"nodes":[{"name":"cam","type":"camera"}],"fps":24},"t":1700000000000}` {
		t.Fatalf("stored as %s", got)
	}
}

func TestMetaAtReadsIntoAValueByJSONPointer(t *testing.T) {
	live := map[string]json.RawMessage{
		"fileDescription": json.RawMessage(`{"settings":{"aov":["beauty","diffuse"],"a/b":1,"m~n":2}}`),
		"fps":             json.RawMessage(`24`),
	}
	cases := []struct{ pointer, want string }{
		{"/fileDescription/settings/aov", `["beauty","diffuse"]`},
		{"/fileDescription/settings/aov/1", `"diffuse"`},
		{"/fileDescription/settings/a~1b", `1`},
		{"/fileDescription/settings/m~0n", `2`},
		{"/fps", `24`},
		{"/fps/x", ``},
		{"/fileDescription/settings/aov/2", ``},
		{"/fileDescription/settings/aov/01", ``},
		{"/fileDescription/nope", ``},
		{"/nope", ``},
	}
	for _, c := range cases {
		v, ok := MetaAt(live, c.pointer)
		if got := string(v); ok != (c.want != "") || got != c.want {
			t.Errorf("%s = %q (%v), want %q", c.pointer, got, ok, c.want)
		}
	}
}
