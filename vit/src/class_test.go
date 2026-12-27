package vit

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"vit/internal/types"
)

// A repo has the class default, copy, until it declares others: a class added is listed after default,
// by name, and adding it again gives it its new policy; default can take another policy too.
func TestClassesAreListedDefaultFirstAndAddedAgainToChangeTheirPolicy(t *testing.T) {
	env := newLocksEnv(t)
	isListed := func(label string, want []types.AssetClass) {
		t.Helper()
		got := must(env.client.ClassLs(ctx(), env.repoPath))
		if !slices.Equal(got.Classes, want) {
			t.Errorf("%s: %+v, want %+v", label, got.Classes, want)
		}
	}
	isListed("a new repo", []types.AssetClass{{Name: types.DefaultClass, Policy: types.PolicyCopy}})

	must(env.client.ClassAdd(ctx(), env.repoPath, "scene", types.PolicyCopy))
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	must(env.client.ClassAdd(ctx(), env.repoPath, "cache_volatile", types.PolicyIgnore))
	must(env.client.ClassAdd(ctx(), env.repoPath, "scene", types.PolicyMove))
	must(env.client.ClassAdd(ctx(), env.repoPath, types.DefaultClass, types.PolicyIgnore))
	isListed("after the adds", []types.AssetClass{
		{Name: types.DefaultClass, Policy: types.PolicyIgnore},
		{Name: "cache_volatile", Policy: types.PolicyIgnore},
		{Name: "image", Policy: types.PolicyMove},
		{Name: "scene", Policy: types.PolicyMove},
	})
}

// A class name not made of a-z, 0-9, _ and -, or a policy other than copy, move and ignore, is refused.
func TestAClassIsRefusedABadNameOrAnUnknownPolicy(t *testing.T) {
	env := newLocksEnv(t)
	cases := map[string]struct {
		name   string
		policy types.VersioningPolicy
	}{
		"a name with capitals": {"Image", types.PolicyMove},
		"a name with a slash":  {"img/exr", types.PolicyMove},
		"an empty name":        {"", types.PolicyMove},
		"an unknown policy":    {"image", "keep"},
	}
	for label, c := range cases {
		if _, err := env.client.ClassAdd(ctx(), env.repoPath, c.name, c.policy); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
	}
	if got := must(env.client.ClassLs(ctx(), env.repoPath)); len(got.Classes) != 1 {
		t.Errorf("classes after the refusals: %+v, want default only", got.Classes)
	}
}

// A class added is in the activity log.
func TestAClassAddIsInTheLog(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	log := must(env.client.Log(ctx(), env.repoPath))
	for _, e := range log.Entries {
		if e.Command == types.CommandClassAdd {
			return
		}
	}
	t.Fatalf("no class add in the log: %+v", log.Entries)
}

// An asset keeps the class rules it is created with, in their order, and ls shows them; an asset created
// without has none.
func TestAnAssetKeepsItsClassRules(t *testing.T) {
	env := newLocksEnv(t)
	for name, policy := range map[string]types.VersioningPolicy{"cache_to_keep": types.PolicyCopy, "cache_volatile": types.PolicyIgnore, "image": types.PolicyMove} {
		must(env.client.ClassAdd(ctx(), env.repoPath, name, policy))
	}
	rules := types.ClassRules{
		{Pattern: "*", Class: types.DefaultClass},
		{Pattern: "cache", Class: "cache_to_keep"},
		{Pattern: "cache/junk", Class: "cache_volatile"},
		{Pattern: "**/*.exr", Class: "image"},
	}
	src := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte("fx"), 0o644); err != nil {
		t.Fatal(err)
	}
	must(env.client.Add(ctx(), env.abs("seq10/fx"), types.AddRequest{Src: src, Classes: rules}))
	env.add("seq10/lgt")

	asset := must(newClient(t).Ls(ctx(), env.abs("seq10/fx"), types.LsRequest{}))
	if !slices.Equal(asset.Classes, rules) {
		t.Errorf("the rules read back: %+v, want %+v", asset.Classes, rules)
	}
	wantLine := "classes *=default, cache=cache_to_keep, cache/junk=cache_volatile, **/*.exr=image"
	if !slices.Contains(asset.ToStringSlice(), wantLine) {
		t.Errorf("ls of the asset reads %q, want the line %q", asset.ToStringSlice(), wantLine)
	}
	if plain := must(env.client.Ls(ctx(), env.abs("seq10/lgt"), types.LsRequest{})); len(plain.Classes) != 0 {
		t.Errorf("an asset created with no rules has %+v", plain.Classes)
	}
}

// Rules with a class the repo does not declare, or a pattern that is no valid glob, are refused and the
// asset is not created.
func TestAnAssetIsRefusedRulesWithAnUndeclaredClassOrABadPattern(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	cases := map[string]types.ClassRules{
		"an undeclared class": {{Pattern: "cache", Class: "cache_volatile"}},
		"an absolute pattern": {{Pattern: "/img", Class: "image"}},
		"a .. pattern":        {{Pattern: "../img", Class: "image"}},
	}
	for label, rules := range cases {
		src := filepath.Join(t.TempDir(), "f.txt")
		if err := os.WriteFile(src, []byte(label), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := env.client.Add(ctx(), env.abs("seq10/fx"), types.AddRequest{Src: src, Classes: rules})
		if !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
		if _, err := os.Stat(env.abs("seq10/fx")); !os.IsNotExist(err) {
			t.Errorf("%s: the asset was created", label)
		}
	}
}

// A product created with class rules takes the classes of its own repo; rules without --create, or other
// rules than the ones of a target that exists already, are refused.
func TestAProductTakesTheClassesOfItsRepo(t *testing.T) {
	env := newLocksEnv(t)
	other := filepath.Join(filepath.Dir(env.repoPath), "other")
	env.must(env.client.InitRepo(ctx(), other))
	must(env.client.ClassAdd(ctx(), other, "render", types.PolicyMove))
	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")
	rules := types.ClassRules{{Pattern: "**/*.exr", Class: "render"}}
	withRules := types.ProductAddRequest{Create: true, Classes: rules}
	target := filepath.Join(other, "seq10", "render") + "@branch=base"

	if _, err := env.client.ProductAdd(ctx(), lgt, env.branch("seq10/render"), "render", withRules); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("a product in a repo that does not declare the class: %v, want %s", err, types.ErrInvalidInut)
	}
	if _, err := env.client.ProductAdd(ctx(), lgt, target, "render", types.ProductAddRequest{Classes: rules}); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("rules without --create: %v, want %s", err, types.ErrInvalidInut)
	}

	must(env.client.ProductAdd(ctx(), lgt, target, "render", withRules))
	if product := must(env.client.Ls(ctx(), filepath.Join(other, "seq10", "render"), types.LsRequest{})); !slices.Equal(product.Classes, rules) {
		t.Errorf("the product's rules: %+v, want %+v", product.Classes, rules)
	}

	env.add("seq10/cmp")
	cmp := env.branch("seq10/cmp")
	otherRules := types.ProductAddRequest{Create: true, Classes: types.ClassRules{{Pattern: "img", Class: "render"}}}
	if _, err := env.client.ProductAdd(ctx(), cmp, target, "render", otherRules); !types.IsErrCode(err, types.ErrInvalidInut) {
		t.Errorf("other rules for a target that exists: %v, want %s", err, types.ErrInvalidInut)
	}
	must(env.client.ProductAdd(ctx(), cmp, target, "render", withRules))
}
