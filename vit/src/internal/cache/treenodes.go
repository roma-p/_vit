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
	return changedObjects(ctx, repoPath, cursor, types.StoreKindTreeNode)
}

// ChangedTreeNodesAndAssets is ChangedTreeNodes that also lists the assets intents changed, without
// reading them: one read of the history for the tree index and the assets a client keeps.
func ChangedTreeNodesAndAssets(ctx context.Context, repoPath string, cursor history.Cursor) (*ChangedNodes, error) {
	return changedObjects(ctx, repoPath, cursor, types.StoreKindTreeNode, types.StoreKindAsset)
}

// ChangedNodes is what ChangedTreeNodes read: the nodes, the ids of those gone, the uids of the assets
// changed (ChangedTreeNodesAndAssets only), the cursor to keep and how many history entries were read.
type ChangedNodes struct {
	Nodes  map[string]*types.TreeNode
	Gone   []string
	Mounts map[string]string // asset uid -> the mount of an asset new to the index (readAlong), none for master
	Assets []string
	Next   history.Cursor
	Read   int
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

func changedObjects(ctx context.Context, repoPath string, cursor history.Cursor, kinds ...types.StoreKind) (*ChangedNodes, error) {
	changes, err := history.ChangesSince(repoPath, cursor, kinds...)
	if err != nil {
		return nil, newErrHistoryRead(err)
	}
	var nodeIDs, assetUIDs []string
	for _, c := range changes.Objects {
		if c.Kind == types.StoreKindAsset {
			assetUIDs = append(assetUIDs, c.ID)
		} else {
			nodeIDs = append(nodeIDs, c.ID)
		}
	}
	nodes, gone, err := fsutil.ReadStoreObjects[types.TreeNode](ctx, repoPath, types.StoreKindTreeNode, nodeIDs, confirmTries)
	if err != nil {
		return nil, newErrInternal(err, "failed to read the changed tree nodes")
	}
	return &ChangedNodes{Nodes: nodes, Gone: gone, Assets: assetUIDs, Next: changes.Next, Read: changes.Read}, nil
}
