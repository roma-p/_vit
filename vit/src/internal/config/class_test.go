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

// A folder is wholly ignored when it is ignored and no later rule may give a file under it a class with
// another policy.
func TestAFolderIsWhollyIgnoredWhenNoLaterRuleTakesAFileBack(t *testing.T) {
	c := &RepoConfig{}
	for name, policy := range map[string]types.VersioningPolicy{"volatile": types.PolicyIgnore, "scratch": types.PolicyIgnore, "image": types.PolicyMove} {
		if err := SetClass(c, name, policy); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		rules  types.ClassRules
		dir    string
		wholly bool
	}{
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}}, "cache", true},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}}, "cache/sim", true},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}}, "img", false},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}, {Pattern: "cache/keep", Class: types.DefaultClass}}, "cache", false},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}, {Pattern: "cache/keep", Class: types.DefaultClass}}, "cache/sim", true},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}, {Pattern: "**/*.exr", Class: "image"}}, "cache", false},
		{types.ClassRules{{Pattern: "cache", Class: "volatile"}, {Pattern: "**/*.tmp", Class: "scratch"}}, "cache", true},
		{types.ClassRules{{Pattern: "**/*.exr", Class: "image"}, {Pattern: "cache", Class: "volatile"}}, "cache", true},
	}
	for _, tc := range cases {
		if got := c.IsWhollyIgnored(tc.rules, tc.dir); got != tc.wholly {
			t.Errorf("IsWhollyIgnored(%+v, %q) = %v, want %v", tc.rules, tc.dir, got, tc.wholly)
		}
	}
}
