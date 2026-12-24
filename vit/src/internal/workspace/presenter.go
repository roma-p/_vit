package workspace

import (
	"context"
)

// Presenter is responsible for presenting files from blob to workspace
//
// Implementations can use different strategies (probably: hardlinks or copies)
type Presenter interface {
	// Check verifies if the presenter can operate on the current platform.
	// Returns error if the presenter's strategy is not supported.
	Check() error

	// Unpresent removes a file from the workspace.
	Unpresent(workspacePath string) error

	// Present links/creates one entry.
	Present(ctx context.Context, blobPath, workspacePath string, isDir, readOnly bool) error

	// Alias links linkWorkspacePath to targetWorkspacePath: relatively within one root (a repo, or a
	// mount of one), absolutely across two, whose relative places are not the same on every workstation.
	Alias(ctx context.Context, targetWorkspacePath, linkWorkspacePath string, isSameRoot bool) error

	// Seal finalizes an immutable presentation: make every files / dir readOnly
	Seal(ctx context.Context, root string) error
}
