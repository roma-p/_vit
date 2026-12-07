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
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
)

type TreeIndex struct {
	IDToPath map[string]TreeIndexEntry
	PathToID map[string]TreeIndexEntry

	Cursor history.Cursor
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

func InitTreeIndex(repoPath string) error {
	if err := writeTreeIndex(repoPath, &TreeIndex{Cursor: history.Cursor{}}); err != nil {
		return newErrDBInternal(err, "failed to write the tree index")
	}
	return nil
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
		treeIndex, err := buildTreeIndex(ctx, opctx, repoPath)
		if err != nil {
			return nil, err
		} else {
			return treeIndex, nil
		}
	} else {
		treeIndex, err := readTreeIndex(repoPath)
		var syntaxErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		isUnreadable := errors.As(err, &syntaxErr) || errors.As(err, &typeErr)
		isOtherFormat := errors.Is(err, errTreeIndexFormat)
		if isUnreadable || isOtherFormat {
			if err := markTreeStale(repoPath); err != nil {
				return nil, newErrDBInternal(err, "failed to invalidate tree index")
			}
			treeIndex, err := buildTreeIndex(ctx, opctx, repoPath)
			return treeIndex, err
		}
		if err != nil {
			return nil, newErrDBInternal(err, "failed to read tree index")
		}
		return treeIndex, nil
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

	markers, err := treeStaleMarkers(repoPath)
	if err != nil {
		return false, err
	}
	_, indexErr := os.Stat(indexPath)

	if len(markers) > 0 {
		return true, nil
	}

	if fsutil.IsNotExist(indexErr) {
		return true, nil
	}

	return false, nil
}

// buildTreeIndex rebuilds the TreeIndex and writes it on disk, as well as returning it.
// For now the rebuild mechanism is very naive: it scan the entire database.
// TODO(cache): incremental rebuild of cache?
func buildTreeIndex(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
) (*TreeIndex, error) {
	stopFunc, err := fsutil.AcquireExclusiveLockWithKeepalive(ctx, pathTreeRebuild(repoPath))
	if err != nil {
		return nil, err
	}
	defer stopFunc()

	// Double-check after acquiring lock: another process may have rebuilt while we waited.
	doRebuild, err := istreeCacheStale(repoPath)
	if err != nil {
		return nil, err
	}
	if !doRebuild {
		idx, err := readTreeIndex(repoPath)
		if err != nil {
			return nil, newErrDBInternal(err, "failed to read tree index after rebuild")
		}
		return idx, nil
	}

	markers, err := treeStaleMarkers(repoPath)
	if err != nil {
		return nil, err
	}

	cursor, err := history.Head(repoPath)
	if err != nil {
		return nil, newErrHistoryRead(err)
	}
	treeIndex := NewTreeIndex()
	treeIndex.Cursor = cursor

	// 0. listing all existing json files in pool
	preexistingSet := make(map[string]bool)
	for _, p := range opctx.JSONPool.ListJSONPath() {
		preexistingSet[p] = true
	}

	// 1. scanning all tree node files.
	treeNodePaths, err := scanAllTreeNodeFiles(repoPath)
	if err != nil {
		return nil, err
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
			return nil, err
		}
		idToTreeNode[treenode.Data.ID] = *treenode.Data
	}
	nodes, err := readTreeNodes(ctx, onDisk)
	if err != nil {
		return nil, err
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

	// 4. Write to disk.
	if err := writeTreeIndex(repoPath, treeIndex); err != nil {
		return nil, newErrDBInternal(err, "failed to write tree index")
	}

	for _, m := range markers {
		_ = os.Remove(m)
	}
	return treeIndex, nil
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
	var file treeIndexFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, err
	}
	if file.Format != treeIndexFormat {
		return nil, errTreeIndexFormat
	}
	t := &TreeIndex{
		IDToPath: make(map[string]TreeIndexEntry, len(file.Rows)),
		PathToID: make(map[string]TreeIndexEntry, len(file.Rows)),
		Cursor:   file.Cursor,
	}
	for _, r := range file.Rows {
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
	file := treeIndexFile{Format: treeIndexFormat, Cursor: t.Cursor, Rows: rows}
	return fsutil.WriteFileAtomic(pathTreeIndex(repoPath), 0o644, func(f *os.File) error {
		return json.NewEncoder(f).Encode(file)
	})
}

// treeIndexFile is tree_index.json: the index as rows [id, type, path, asset uid], sorted by path,
// with the history cursor it is up to date with.
type treeIndexFile struct {
	Format int            `json:"format"`
	Cursor history.Cursor `json:"cursor"`
	Rows   [][4]string    `json:"rows"`
}

const treeIndexFormat = 1

var errTreeIndexFormat = errors.New("tree index of another format")

func scanAllTreeNodeFiles(repoPath string) ([]string, error) {
	groupDir := fsutil.StoreGroupDir(repoPath, types.StoreKindTreeNode)
	shards, err := os.ReadDir(groupDir)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, newErrDBInternal(err, "failed to scan the tree nodes")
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
		return nil, newErrDBInternal(err, "failed to scan the tree nodes")
	}
	return slices.Concat(found...), nil
}

func pathTreeIndex(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "tree_index.json")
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
