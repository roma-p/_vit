package types

import (
	"fmt"
	"strings"
)

// VersioningPolicy is what a snapshot does with the files of a class: copy them into the commit (the
// branch keeps them), move them there (the branch is emptied of them), or ignore them (they stay on the
// branch, never in a commit).
type VersioningPolicy string

const (
	PolicyCopy   VersioningPolicy = "copy"
	PolicyMove   VersioningPolicy = "move"
	PolicyIgnore VersioningPolicy = "ignore"
)

// DefaultClass is the class of the files no rule of an asset classes: copy unless the repo says else.
const DefaultClass = "default"

// AssetClass is a class of files declared for the repo, with its versioning policy.
type AssetClass struct {
	Name   string           `json:"name"`
	Policy VersioningPolicy `json:"policy"`
}

// ClassRule puts the files of an asset its Pattern matches in a class: a glob relative to the asset's root
// (* and ? in a segment, ** for any number of segments), matching too everything under a folder it names.
type ClassRule struct {
	Pattern string `json:"pattern"`
	Class   string `json:"class"`
}

// ClassRules are an asset's rules, in order: the last one matching a file gives its class, default when
// none does.
type ClassRules []ClassRule

// ParseClassRules reads class rules written pattern=class, in their order; an item without = or a pattern
// given twice is refused. The error is plain: the caller says where the rules come from.
func ParseClassRules(items []string) (ClassRules, error) {
	var rules ClassRules
	seen := map[string]bool{}
	for _, item := range items {
		pattern, class, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("expected pattern=class, got %q", item)
		}
		if seen[pattern] {
			return nil, fmt.Errorf("%q given twice", pattern)
		}
		seen[pattern] = true
		rules = append(rules, ClassRule{Pattern: pattern, Class: class})
	}
	return rules, nil
}
