package config

import (
	"maps"
	"slices"

	"vit/internal/types"
)

// ClassList returns the classes of the repo: default first, copy when the repo gives it no policy, then
// the others by name.
func (c *RepoConfig) ClassList() []types.AssetClass {
	classes := []types.AssetClass{{Name: types.DefaultClass, Policy: types.PolicyCopy}}
	if policy, isDeclared := c.Classes[types.DefaultClass]; isDeclared {
		classes[0].Policy = policy
	}
	for _, name := range slices.Sorted(maps.Keys(c.Classes)) {
		if name != types.DefaultClass {
			classes = append(classes, types.AssetClass{Name: name, Policy: c.Classes[name]})
		}
	}
	return classes
}

// SetClass declares the class name of the repo with policy, or gives an existing one that policy.
func SetClass(c *RepoConfig, name string, policy types.VersioningPolicy) error {
	if !namePattern.MatchString(name) {
		return newErrClass("a class name is made of a-z, 0-9, _ and -: "+name, name)
	}
	isKnownPolicy := slices.Contains([]types.VersioningPolicy{types.PolicyCopy, types.PolicyMove, types.PolicyIgnore}, policy)
	if !isKnownPolicy {
		return newErrClass("a versioning policy is copy, move or ignore: "+string(policy), name)
	}
	if c.Classes == nil {
		c.Classes = map[string]types.VersioningPolicy{}
	}
	c.Classes[name] = policy
	return nil
}

// -- FILE LOCAL -------------------------------------------------------------

func newErrClass(message, name string) error {
	return types.NewVitError(types.ErrInvalidInut, []string{message}, []any{"class", name})
}
