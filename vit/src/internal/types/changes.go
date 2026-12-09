package types

type ChangeRecord struct {
	Files        []FileChange       `json:"files"`
	Dependencies []DependencyChange `json:"dependencies"`
}

// DependencyChange is a source or a product of a branch added, removed or changed since its last commit.
// From and To are the version read before and after (for a source), or the product followed.
type DependencyChange struct {
	Name   string               `json:"name"`
	Type   AssetDependencyType  `json:"type"`
	Change DependencyChangeType `json:"change"`
	From   *Ref                 `json:"from,omitempty"`
	To     *Ref                 `json:"to,omitempty"`
}

type DependencyChangeType string

const (
	DependencyChangeAdded   DependencyChangeType = "added"
	DependencyChangeRemoved DependencyChangeType = "removed"
	DependencyChangeChanged DependencyChangeType = "changed"
)

type FileChange struct {
	Path string         `json:"path"`
	Type FileChangeType `json:"type"`

	Size int64 `json:"size"` // not filled when ChangeType == Removed
}

type FileChangeType string

const (
	FileChangeAdded   FileChangeType = "added"
	FileChangeRemoved FileChangeType = "removed"
	FileChangeEdited  FileChangeType = "edited"
)

func (c *ChangeRecord) AddChange(path string, changeType FileChangeType, size int64) {
	c.Files = append(c.Files, FileChange{
		Path: path,
		Type: changeType,
		Size: size,
	})
}

func (c *ChangeRecord) HasChange() bool {
	return c.HasFileChange() || len(c.Dependencies) != 0
}

// HasFileChange tells whether a file of the branch changed: its dependencies may change or not.
func (c *ChangeRecord) HasFileChange() bool {
	return len(c.Files) != 0
}
