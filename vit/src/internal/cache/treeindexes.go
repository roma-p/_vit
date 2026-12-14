package cache

import (
	"context"
	"errors"
	"sync"

	"vit/internal/history"
)

// TreeIndexes keeps, for a vit.Client, the tree index of every repo it used, between its operations: one
// version per repo, never changed once given out, so that operations read it without a lock. A refresh
// that finds changes in the history publishes a new version; the former one stays whole for whoever
// still holds it.
type TreeIndexes struct {
	mu    sync.Mutex // the map of the repos: held only to find or add an entry
	repos map[string]*sharedTreeIndex
}

type sharedTreeIndex struct {
	mu      sync.Mutex // one refresh of this repo at a time: the other repos are never blocked by it
	version *TreeIndex
}

func NewTreeIndexes() *TreeIndexes {
	return &TreeIndexes{repos: map[string]*sharedTreeIndex{}}
}

// Get returns the current version of the tree index of a repo, brought up to date from the history: the
// same version when the history holds nothing new.
func (c *TreeIndexes) Get(ctx context.Context, repoPath string) (*TreeIndex, error) {
	shared := c.entry(repoPath)
	shared.mu.Lock()
	defer shared.mu.Unlock()

	// 1. a repo not read yet is read like by a single command: from its file, or rebuilt.
	if shared.version == nil {
		return shared.readFromFile(ctx, repoPath)
	}

	// 2. the changes since the cursor of the version; a cursor into a history reset or lost reads the
	//    repo again, rebuilt.
	changed, err := ChangedTreeNodes(ctx, repoPath, shared.version.Cursor)
	isCursorLost := errors.Is(err, history.ErrCursorLost)
	if isCursorLost {
		if err := ForgetFile(pathTreeIndex(repoPath)); err != nil {
			return nil, err
		}
		return shared.readFromFile(ctx, repoPath)
	}
	if err != nil {
		return nil, err
	}
	isUnchanged := changed.Read == 0
	if isUnchanged {
		return shared.version, nil
	}

	// 3. a new version: a copy when rows change, else the same rows (they never change) with the new
	//    cursor; the file is kept up to date as by a single command.
	next, err := shared.version.next(repoPath, changed)
	if err != nil {
		return nil, err
	}
	shared.version = next
	return next, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func (c *TreeIndexes) entry(repoPath string) *sharedTreeIndex {
	c.mu.Lock()
	defer c.mu.Unlock()
	shared := c.repos[repoPath]
	if shared == nil {
		shared = &sharedTreeIndex{}
		c.repos[repoPath] = shared
	}
	return shared
}

func (s *sharedTreeIndex) readFromFile(ctx context.Context, repoPath string) (*TreeIndex, error) {
	version, err := loadTreeIndex(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	s.version = version
	return version, nil
}
