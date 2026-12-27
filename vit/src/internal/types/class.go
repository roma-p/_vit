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
