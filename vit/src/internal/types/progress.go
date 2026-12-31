package types

type ProgressWriter interface {
	InitProgress(manifest ProgressManifest)
	UpdateProgress(updatedItem ProgressItem)
	CloseProgress(progressFinish ProgressFinish)
}

type ProgressWriterEmpty struct{}

func (p *ProgressWriterEmpty) InitProgress(manifest ProgressManifest)      {}
func (p *ProgressWriterEmpty) UpdateProgress(updatedItem ProgressItem)     {}
func (p *ProgressWriterEmpty) CloseProgress(progressFinish ProgressFinish) {}

type ProgressItem struct {
	Name  string        `json:"name"`
	Size  int64         `json:"size"`
	Done  int64         `json:"done"`
	Scope ProgressScope `json:"scope,omitempty"`
}

type ProgressManifest struct {
	Operation  string        `json:"operation"`
	TotalItems int           `json:"total_items"`
	TotalBytes int64         `json:"total_bytes"`
	Scope      ProgressScope `json:"scope,omitempty"`
}

type ProgressFinish struct {
	Status bool          `json:"status"`
	Scope  ProgressScope `json:"scope,omitempty"`
}

// ProgressScope tells the two progresses apart: the copy of an operation (none), and a plan of several
// operations, whose items are its operations (an item started, Done 0, then done, Done 1), the copies of
// each going on during it.
type ProgressScope string

const ProgressScopePlan ProgressScope = "plan"
