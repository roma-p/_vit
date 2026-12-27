package types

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
