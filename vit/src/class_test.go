package vit

import (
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
