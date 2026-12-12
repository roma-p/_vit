package cache

import (
	"context"
	"os"
	"slices"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// ChangedTreeNodes reads again the tree nodes intents changed since cursor (history.ChangesSince):
// the nodes read, the ids of those gone, and the cursor a cache keeps along with them.
func ChangedTreeNodes(ctx context.Context, repoPath string, cursor history.Cursor) (*ChangedNodes, error) {
	changes, err := history.ChangesSince(repoPath, cursor, types.StoreKindTreeNode)
	if err != nil {
		return nil, newErrHistoryRead(err)
	}
	ids := make([]string, 0, len(changes.Objects))
	for _, c := range changes.Objects {
		ids = append(ids, c.ID)
	}
	nodes, gone, err := fsutil.ReadStoreObjects[types.TreeNode](ctx, repoPath, types.StoreKindTreeNode, ids, confirmTries)
	if err != nil {
		return nil, newErrInternal(err, "failed to read the changed tree nodes")
	}
	return &ChangedNodes{Nodes: nodes, Gone: gone, Next: changes.Next, Read: changes.Read}, nil
}

// ChangedNodes is what ChangedTreeNodes read: the nodes, the ids of those gone, the cursor to keep and
// how many history entries were read.
type ChangedNodes struct {
	Nodes map[string]*types.TreeNode
	Gone  []string
	Next  history.Cursor
	Read  int
}

func ScanTreeNodeFiles(repoPath string) ([]string, error) {
	groupDir := fsutil.StoreGroupDir(repoPath, types.StoreKindTreeNode)
	shards, err := os.ReadDir(groupDir)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, newErrInternal(err, "failed to scan the tree nodes")
	}
	var dirs []string
	for _, e := range shards {
		if e.IsDir() {
			dirs = append(dirs, fsutil.PathOS(groupDir, e.Name()))
		}
	}
	found := make([][]string, len(dirs))
	if err := fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(dirs)), func(i int) error {
		entries, err := os.ReadDir(dirs[i])
		if fsutil.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			if _, ok := fsutil.StoreIDOf(types.StoreKindTreeNode, e.Name(), ".json"); ok && !e.IsDir() {
				found[i] = append(found[i], fsutil.PathOS(dirs[i], e.Name()))
			}
		}
		return nil
	}); err != nil {
		return nil, newErrInternal(err, "failed to scan the tree nodes")
	}
	return slices.Concat(found...), nil
}

// readTreeNodes reads the tree nodes at paths in parallel: each is a small file read, bound by the
// filesystem's latency.
func ReadTreeNodes(ctx context.Context, paths []string) ([]*types.TreeNode, error) {
	nodes := make([]*types.TreeNode, len(paths))
	err := fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(paths)), func(i int) error {
		h, err := fsutil.NewJSONHandlerFromFile[types.TreeNode](paths[i])
		if err != nil {
			return newErrInternal(err, "failed to read tree node "+paths[i])
		}
		nodes[i] = h.Data
		return nil
	})
	return nodes, err
}

// confirmTries is how many reads confirm a store file missing: on a network filesystem a file just
// written may look missing to one read.
const confirmTries = 3
