package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

type TreeIndex struct {
	IDToPath map[string]TreeIndexEntry `json:"id_to_path"`
	PathToID map[string]TreeIndexEntry `json:"path_to_id"`
}

type TreeIndexEntry struct {
	Data     string             `json:"data"`
	Type     types.TreeNodeType `json:"type"`
	AssetUID string             `json:"asset_uid,omitempty"` // empty for dir.
}

func NewTreeIndex() *TreeIndex {
	return &TreeIndex{
		IDToPath: make(map[string]TreeIndexEntry),
		PathToID: make(map[string]TreeIndexEntry),
	}
}

func (t *TreeIndex) AddPath(path, uid string, treeNodeType types.TreeNodeType) {
	path = fsutil.PathInternal(path)
	t.IDToPath[uid] = TreeIndexEntry{Data: path, Type: treeNodeType}
	t.PathToID[path] = TreeIndexEntry{Data: uid, Type: treeNodeType}
}

type TreeCache struct {
	AssetPaths []string `json:"asset_paths"` // does not include subdir
}

func (t *TreeCache) AddPath(path string) {
	t.AssetPaths = append(t.AssetPaths, path)
}

func getTreeIndex(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
) (*TreeIndex, error) {
	doRebuild, err := istreeCacheToRebuild(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	if doRebuild {
		treeIndex, _, err := buildTreeIndexAndCache(ctx, opctx, repoPath)
		if err != nil {
			return nil, err
		} else {
			return treeIndex, nil
		}
	} else {
		treeIndex, err := readTreeIndex(repoPath)
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
			if err := markTreeStale(repoPath); err != nil {
				return nil, newErrDBInternal(err, "failed to invalidate tree index")
			}
			treeIndex, _, err := buildTreeIndexAndCache(ctx, opctx, repoPath)
			return treeIndex, err
		}
		if err != nil {
			return nil, newErrDBInternal(err, "failed to read tree index")
		}
		return treeIndex, nil
	}
}

func getTreeCache(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
) (*TreeCache, error) {
	doRebuild, err := istreeCacheToRebuild(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	if doRebuild {
		_, treeCache, err := buildTreeIndexAndCache(ctx, opctx, repoPath)
		if err != nil {
			return nil, err
		} else {
			return treeCache, nil
		}
	} else {
		handler, err := fsutil.NewJSONHandlerFromFile[TreeCache](pathAssetList(repoPath))
		if err != nil {
			return nil, newErrDBInternal(err, "failed to read tree cache")
		}
		return handler.Data, nil
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func istreeCacheToRebuild(
	ctx context.Context,
	repoPath string,
) (bool, error) {
	// 1. check no rebuild in progress: if so, wait for rebuild to finish
	if err := fsutil.WaitForLockRelease(ctx, pathTreeRebuild(repoPath)); err != nil {
		return false, err
	}

	// 2. otherwise: check for cache staleness OR missing tree index / cache
	return istreeCacheStale(repoPath)
}

func istreeCacheStale(repoPath string) (bool, error) {
	indexPath := pathTreeIndex(repoPath)
	assetListPath := pathAssetList(repoPath)

	markers, err := treeStaleMarkers(repoPath)
	if err != nil {
		return false, err
	}
	_, indexErr := os.Stat(indexPath)
	_, assetListErr := os.Stat(assetListPath)

	if len(markers) > 0 {
		return true, nil
	}

	if fsutil.IsNotExist(indexErr) || fsutil.IsNotExist(assetListErr) {
		return true, nil
	}

	return false, nil
}

// buildTreeIndexAndCache rebuild TreeIndex and treeCache and write them on disk
// as well as returning an in-memory version of them.
// For now the rebuild mechanism is very naive: it scan the entire database.
// TODO(cache): incremental rebuild of cache?
func buildTreeIndexAndCache(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
) (*TreeIndex, *TreeCache, error) {
	stopFunc, err := fsutil.AcquireExclusiveLockWithKeepalive(ctx, pathTreeRebuild(repoPath))
	if err != nil {
		return nil, nil, err
	}
	defer stopFunc()

	// Double-check after acquiring lock: another process may have rebuilt while we waited.
	doRebuild, err := istreeCacheStale(repoPath)
	if err != nil {
		return nil, nil, err
	}
	if !doRebuild {
		idx, err := readTreeIndex(repoPath)
		if err != nil {
			return nil, nil, newErrDBInternal(err, "failed to read tree index after rebuild")
		}
		cache, err := fsutil.NewJSONHandlerFromFile[TreeCache](pathAssetList(repoPath))
		if err != nil {
			return nil, nil, newErrDBInternal(err, "failed to read tree cache after rebuild")
		}
		return idx, cache.Data, nil
	}

	markers, err := treeStaleMarkers(repoPath)
	if err != nil {
		return nil, nil, err
	}

	treeIndex := NewTreeIndex()
	treeCache := &TreeCache{}

	// 0. listing all existing json files in pool
	preexistingSet := make(map[string]bool)
	for _, p := range opctx.JSONPool.ListJSONPath() {
		preexistingSet[p] = true
	}

	// 1. scanning all tree node files.
	treeNodePaths, err := scanAllTreeNodeFiles(repoPath)
	if err != nil {
		return nil, nil, err
	}

	// 2. Reading all of them and storing them in a map: the ones this command holds through the pool,
	//    the others straight from disk, in parallel.
	idToTreeNode := make(idToTreeNode)
	var onDisk []string
	for _, path := range treeNodePaths {
		if !preexistingSet[path] {
			onDisk = append(onDisk, path)
			continue
		}
		treenode, err := fsutil.ResolveHandler[types.TreeNode](ctx, opctx.JSONPool, path, false, nil)
		if err != nil {
			return nil, nil, err
		}
		idToTreeNode[treenode.Data.ID] = *treenode.Data
	}
	nodes, err := readTreeNodes(ctx, onDisk)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range nodes {
		idToTreeNode[n.ID] = *n
	}

	// 3. Building TreeIndex from idToTreeNode (path resolution)
	for id, treenode := range idToTreeNode {
		if _, ok := treeIndex.IDToPath[id]; ok {
			continue
		}
		path, err := reccBuildIDToPath(&idToTreeNode, treeIndex, treenode.Name, treenode.ParentID)
		if err != nil {
			// TODO(error): return err or log?
			continue
		}

		treeIndex.IDToPath[id] = TreeIndexEntry{
			Data:     path,
			Type:     treenode.Type,
			AssetUID: treenode.AssetID,
		}
		treeIndex.PathToID[path] = TreeIndexEntry{
			Data:     id,
			Type:     treenode.Type,
			AssetUID: treenode.AssetID,
		}
	}

	// 4. Building treeCache (asset list) from resolved paths
	for id, treenode := range idToTreeNode {
		if treenode.Type == types.TreeNodeTypeAsset {
			if entry, ok := treeIndex.IDToPath[id]; ok {
				treeCache.AssetPaths = append(treeCache.AssetPaths, entry.Data)
			}
		}
	}

	// 5. Write to disk.
	if err := writeTreeIndex(repoPath, treeIndex); err != nil {
		return nil, nil, newErrDBInternal(err, "failed to write tree index")
	}

	cachePath := pathAssetList(repoPath)
	if err := fsutil.NewJSONHandlerFromPath(cachePath, treeCache).Write(); err != nil {
		return nil, nil, newErrDBInternal(err, "failed to write tree cache")
	}

	for _, m := range markers {
		_ = os.Remove(m)
	}
	return treeIndex, treeCache, nil
}

func reccBuildIDToPath(
	idToTreeNode *idToTreeNode,
	treeIndex *TreeIndex,
	path, uid string,
) (string, error) {
	// no more parent node, returning the path that is now complete.
	if uid == "" {
		return path, nil
	}

	// checking if by any chance, the parent node has already been handled
	// to avoid too much repetitive recursion.
	if entry, ok := treeIndex.IDToPath[uid]; ok {
		return fsutil.PathInternal(entry.Data, path), nil
	}

	treeNode, ok := (*idToTreeNode)[uid]
	if !ok {
		return "", newErrDBInternal(nil, fmt.Sprintf("no parent path found for %s", path))
	}

	parentPath, err := reccBuildIDToPath(idToTreeNode, treeIndex, treeNode.Name, treeNode.ParentID)
	if err != nil {
		return "", err
	}

	treeIndex.IDToPath[uid] = TreeIndexEntry{Data: parentPath, Type: treeNode.Type, AssetUID: treeNode.AssetID}
	treeIndex.PathToID[parentPath] = TreeIndexEntry{Data: uid, Type: treeNode.Type, AssetUID: treeNode.AssetID}
	return fsutil.PathInternal(parentPath, path), nil
}

type idToTreeNode = map[string]types.TreeNode

func readTreeIndex(repoPath string) (*TreeIndex, error) {
	data, err := os.ReadFile(pathTreeIndex(repoPath))
	if err != nil {
		return nil, err
	}
	var rows [][4]string
	if err := json.Unmarshal(data, &rows); err != nil {
		return nil, err
	}
	t := &TreeIndex{
		IDToPath: make(map[string]TreeIndexEntry, len(rows)),
		PathToID: make(map[string]TreeIndexEntry, len(rows)),
	}
	for _, r := range rows {
		typ := types.TreeNodeType(r[1])
		t.IDToPath[r[0]] = TreeIndexEntry{Data: r[2], Type: typ, AssetUID: r[3]}
		t.PathToID[r[2]] = TreeIndexEntry{Data: r[0], Type: typ, AssetUID: r[3]}
	}
	return t, nil
}

func writeTreeIndex(repoPath string, t *TreeIndex) error {
	rows := make([][4]string, 0, len(t.IDToPath))
	for id, e := range t.IDToPath {
		rows = append(rows, [4]string{id, string(e.Type), e.Data, e.AssetUID})
	}
	slices.SortFunc(rows, func(a, b [4]string) int { return strings.Compare(a[2], b[2]) })
	return fsutil.WriteFileAtomic(pathTreeIndex(repoPath), 0o644, func(f *os.File) error {
		return json.NewEncoder(f).Encode(rows)
	})
}

func scanAllTreeNodeFiles(repoPath string) ([]string, error) {
	treeDir := fsutil.PathOS(repoPath, ".vit", "tree")

	if _, err := os.Stat(treeDir); fsutil.IsNotExist(err) {
		return nil, nil
	}

	shards, err := os.ReadDir(treeDir)
	if err != nil {
		return nil, newErrDBInternal(err, "failed to scan tree directory")
	}
	var dirs []string
	for _, e := range shards {
		if e.IsDir() {
			dirs = append(dirs, fsutil.PathOS(treeDir, e.Name()))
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
			if !e.IsDir() && fsutil.ExtOS(e.Name()) == ".json" {
				found[i] = append(found[i], fsutil.PathOS(dirs[i], e.Name()))
			}
		}
		return nil
	}); err != nil {
		return nil, newErrDBInternal(err, "failed to scan tree directory")
	}
	var paths []string
	for _, f := range found {
		paths = append(paths, f...)
	}

	return paths, nil
}

func pathTreeIndex(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "tree_index.json")
}

func pathAssetList(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "asset_list.json")
}

func markTreeStale(repoPath string) error {
	dir := pathTreeStaleMarkers(repoPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(fsutil.PathOS(dir, fsutil.GenerateUID(16)), nil, 0o644)
}

func treeStaleMarkers(repoPath string) ([]string, error) {
	var out []string
	if _, err := os.Stat(pathLegacyTreeStale(repoPath)); err == nil {
		out = append(out, pathLegacyTreeStale(repoPath))
	}
	entries, err := os.ReadDir(pathTreeStaleMarkers(repoPath))
	if err != nil && !fsutil.IsNotExist(err) {
		return nil, newErrDBInternal(err, "failed to list tree stale markers")
	}
	for _, e := range entries {
		out = append(out, fsutil.PathOS(pathTreeStaleMarkers(repoPath), e.Name()))
	}
	return out, nil
}

func pathTreeStaleMarkers(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "tree_stale")
}

func pathLegacyTreeStale(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", ".tree_stale")
}

func pathTreeRebuild(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", ".tree_rebuild")
}

// readTreeNodes reads the tree nodes at paths in parallel: each is a small file read, bound by the
// filesystem's latency.
func readTreeNodes(ctx context.Context, paths []string) ([]*types.TreeNode, error) {
	nodes := make([]*types.TreeNode, len(paths))
	err := fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(paths)), func(i int) error {
		h, err := fsutil.NewJSONHandlerFromFile[types.TreeNode](paths[i])
		if err != nil {
			return newErrDBInternal(err, "failed to read tree node "+paths[i])
		}
		nodes[i] = h.Data
		return nil
	})
	return nodes, err
}
