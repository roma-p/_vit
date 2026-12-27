package config

import (
	"testing"

	"vit/internal/types"
)

// The last rule matching a file gives its class, default when none does; a rule on a folder classes
// everything under it.
func TestTheLastMatchingRuleGivesTheClassOfAFile(t *testing.T) {
	rules := types.ClassRules{
		{Pattern: "*", Class: types.DefaultClass},
		{Pattern: "cache", Class: "cache_to_keep"},
		{Pattern: "cache/junk", Class: "cache_volatile"},
		{Pattern: "img", Class: "image"},
		{Pattern: "**/*.exr", Class: "image"},
	}
	cases := map[string]string{
		"scene.hip":                 types.DefaultClass,
		"cache/sim/frame.0001.bgeo": "cache_to_keep",
		"cache/junk/tmp.bgeo":       "cache_volatile",
		"img/beauty.0001.exr":       "image",
		"cache/junk/preview.exr":    "image",
	}
	for path, want := range cases {
		if got := ClassOf(rules, path); got != want {
			t.Errorf("ClassOf(%q) = %q, want %q", path, got, want)
		}
	}

	reversed := types.ClassRules{{Pattern: "cache/junk", Class: "cache_volatile"}, {Pattern: "cache", Class: "cache_to_keep"}}
	if got := ClassOf(reversed, "cache/junk/tmp.bgeo"); got != "cache_to_keep" {
		t.Errorf("a later broader rule: %q, want cache_to_keep", got)
	}
	if got := ClassOf(nil, "scene.hip"); got != types.DefaultClass {
		t.Errorf("no rule: %q, want default", got)
	}
}

// A file's policy is its class's in the repo; a class the repo does not declare takes default's.
func TestThePolicyOfAFileIsTheOneOfItsClass(t *testing.T) {
	c := &RepoConfig{}
	for name, policy := range map[string]types.VersioningPolicy{"image": types.PolicyMove, types.DefaultClass: types.PolicyIgnore} {
		if err := SetClass(c, name, policy); err != nil {
			t.Fatal(err)
		}
	}
	rules := types.ClassRules{{Pattern: "img", Class: "image"}, {Pattern: "old", Class: "gone"}}
	cases := map[string]types.VersioningPolicy{
		"img/a.exr": types.PolicyMove,
		"scene.hip": types.PolicyIgnore,
		"old/a.exr": types.PolicyIgnore,
	}
	for path, want := range cases {
		if got := c.PolicyOf(rules, path); got != want {
			t.Errorf("PolicyOf(%q) = %q, want %q", path, got, want)
		}
	}
	if got := (&RepoConfig{}).PolicyOf(nil, "scene.hip"); got != types.PolicyCopy {
		t.Errorf("a repo with no class: %q, want copy", got)
	}
}

// Rules with an invalid pattern or a class the repo does not declare are refused.
func TestClassRulesAreRefusedABadPatternOrAnUndeclaredClass(t *testing.T) {
	c := &RepoConfig{}
	if err := SetClass(c, "image", types.PolicyMove); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckClassRules(types.ClassRules{{Pattern: "*", Class: types.DefaultClass}, {Pattern: "**/*.exr", Class: "image"}}); err != nil {
		t.Errorf("valid rules: %v", err)
	}
	for label, rules := range map[string]types.ClassRules{
		"an absolute pattern": {{Pattern: "/cache", Class: "image"}},
		"a .. pattern":        {{Pattern: "../x", Class: "image"}},
		"an empty pattern":    {{Pattern: "", Class: "image"}},
		"an undeclared class": {{Pattern: "img", Class: "cache"}},
	} {
		if err := c.CheckClassRules(rules); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
	}
}
