package cli

import (
	"maps"
	"slices"
	"testing"

	"vit/internal/types"
)

func TestParseAttrValues(t *testing.T) {
	got, err := parseAttrValues([]string{"task=mod", "omit=", "expr=a=b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"task": "mod", "omit": "", "expr": "a=b"}; !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	for _, args := range [][]string{{"task"}, {"task=a", "task=b"}} {
		if _, err := parseAttrValues(args); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

func TestAddParsesItsAttributes(t *testing.T) {
	p := buildAddArgParser()
	if err := p.Parse([]string{"seq/sh010/anim", "--attr", "task=anim,seq=10"}); err != nil {
		t.Fatal(err)
	}
	got, err := parseAttrValues(p.GetCommaString("attr"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"task": "anim", "seq": "10"}; !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// Class rules are read pattern=class, in their order; a pattern given twice or an item without = is
// refused.
func TestClassRulesAreReadInTheirOrder(t *testing.T) {
	got, err := parseClassRules([]string{"*=default", "cache=cache_to_keep", "cache/junk=cache_volatile", "**/*.exr=image"})
	want := types.ClassRules{
		{Pattern: "*", Class: "default"},
		{Pattern: "cache", Class: "cache_to_keep"},
		{Pattern: "cache/junk", Class: "cache_volatile"},
		{Pattern: "**/*.exr", Class: "image"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("parseClassRules = %+v, %v; want %+v", got, err, want)
	}
	for _, args := range [][]string{{"cache=a", "cache=b"}, {"cache"}} {
		if _, err := parseClassRules(args); err == nil {
			t.Errorf("parseClassRules(%q) took it", args)
		}
	}
}

// Subasset rules are read name[flags]=template, split on the commas outside brackets, in their order; an
// item without = or with a bracket unclosed is refused.
func TestSubassetRulesAreReadInTheirOrder(t *testing.T) {
	got, err := parseSubassetRules("scene[primary]=scene.hip, thumb[preview,primary]=thumb.jpg,aov_{aov}=render/{aov}/{aov}.####.exr")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"scene[primary]=scene.hip", "thumb[preview,primary]=thumb.jpg", "aov_{aov}=render/{aov}/{aov}.####.exr"}
	if len(got) != len(want) {
		t.Fatalf("parseSubassetRules = %+v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("rule %d = %q, want %q", i, got[i].String(), want[i])
		}
	}
	for _, s := range []string{"scene.hip", "thumb[preview=thumb.jpg"} {
		if _, err := parseSubassetRules(s); err == nil {
			t.Errorf("parseSubassetRules(%q) took it", s)
		}
	}
}
