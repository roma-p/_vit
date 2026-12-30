package types

import (
	"slices"
	"testing"
)

// Class rules are read pattern=class, in their order; a pattern given twice or an item without = is
// refused.
func TestClassRulesAreReadInTheirOrder(t *testing.T) {
	got, err := ParseClassRules([]string{"*=default", "cache=cache_to_keep", "cache/junk=cache_volatile", "**/*.exr=image"})
	want := ClassRules{
		{Pattern: "*", Class: "default"},
		{Pattern: "cache", Class: "cache_to_keep"},
		{Pattern: "cache/junk", Class: "cache_volatile"},
		{Pattern: "**/*.exr", Class: "image"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ParseClassRules = %+v, %v; want %+v", got, err, want)
	}
	for _, args := range [][]string{{"cache=a", "cache=b"}, {"cache"}} {
		if _, err := ParseClassRules(args); err == nil {
			t.Errorf("ParseClassRules(%q) took it", args)
		}
	}
}
