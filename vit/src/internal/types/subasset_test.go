package types

import "testing"

// Subasset rules are read name[flags]=template, split on the commas outside brackets, in their order; an
// item without = or with a bracket unclosed is refused.
func TestSubassetRulesAreReadInTheirOrder(t *testing.T) {
	got, err := ParseSubassetRules("scene[primary]=scene.hip, thumb[preview,primary]=thumb.jpg,aov_{aov}=render/{aov}/{aov}.####.exr")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"scene[primary]=scene.hip", "thumb[preview,primary]=thumb.jpg", "aov_{aov}=render/{aov}/{aov}.####.exr"}
	if len(got) != len(want) {
		t.Fatalf("ParseSubassetRules = %+v, want %v", got, want)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("rule %d = %q, want %q", i, got[i].String(), want[i])
		}
	}
	for _, s := range []string{"scene.hip", "thumb[preview=thumb.jpg"} {
		if _, err := ParseSubassetRules(s); err == nil {
			t.Errorf("ParseSubassetRules(%q) took it", s)
		}
	}
}
