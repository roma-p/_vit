package config

import (
	"maps"
	"slices"
	"strings"

	"vit/internal/fsutil"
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

// CheckClassRules refuses rules with a pattern that is no valid glob, or a class the repo does not declare
// (default is always declared).
func (c *RepoConfig) CheckClassRules(rules types.ClassRules) error {
	for _, r := range rules {
		if err := fsutil.CheckGlob(r.Pattern); err != nil {
			return newErrClass("a class rule has "+err.Error(), r.Class)
		}
		_, isDeclared := c.Classes[r.Class]
		if !isDeclared && r.Class != types.DefaultClass {
			var names []string
			for _, class := range c.ClassList() {
				names = append(names, class.Name)
			}
			return newErrClass("no class named "+r.Class+" in the repo, its classes: "+strings.Join(names, ", "), r.Class)
		}
	}
	return nil
}

// ClassOf returns the class of the file at path, relative to its asset's root: the one of the last rule
// matching it, default when none does.
func ClassOf(rules types.ClassRules, path string) string {
	for i := len(rules) - 1; i >= 0; i-- {
		if fsutil.MatchGlob(rules[i].Pattern, path) {
			return rules[i].Class
		}
	}
	return types.DefaultClass
}

// PolicyOf returns the versioning policy of the file at path: the one of its class (ClassOf), the one of
// default for a class the repo does not declare.
func (c *RepoConfig) PolicyOf(rules types.ClassRules, path string) types.VersioningPolicy {
	class := ClassOf(rules, path)
	if policy, isDeclared := c.Classes[class]; isDeclared {
		return policy
	}
	return c.ClassList()[0].Policy
}

// -- FILE LOCAL -------------------------------------------------------------

func newErrClass(message, name string) error {
	return types.NewVitError(types.ErrInvalidInut, []string{message}, []any{"class", name})
}
