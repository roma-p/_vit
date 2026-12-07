package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	// 1. a rebuild in progress is waited for.
	if err := fsutil.WaitForLockRelease(ctx, pathTreeRebuild(repoPath)); err != nil {
		return nil, err
	}

	// 2. an index missing, unreadable or of another format is rebuilt from the store.
	treeIndex, err := readTreeIndex(repoPath)
	if isTreeIndexToRebuild(err) {
		return buildTreeIndex(ctx, opctx, repoPath)
	}
	if err != nil {
		return nil, newErrDBInternal(err, "failed to read tree index")
	}

	// 3. otherwise it follows the history from its cursor.
	if err := refreshTreeIndex(ctx, repoPath, treeIndex); err != nil {
		return nil, err
	}
	return treeIndex, nil
}

// buildTreeIndex rebuilds the TreeIndex and writes it on disk, as well as returning it.
// It reads every tree node: it only repairs an index missing, unreadable or of another format.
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
	if idx, err := readTreeIndex(repoPath); !isTreeIndexToRebuild(err) {
		if err != nil {
			return nil, newErrDBInternal(err, "failed to read tree index after rebuild")
		}
		return idx, nil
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

	return treeIndex, nil
}

// refreshTreeIndex brings the index up to date from its cursor (changedTreeNodes): a node created or
// moved gets its path from its parent, a node moved renames every path under it, a node gone removes
// them.
func refreshTreeIndex(ctx context.Context, repoPath string, t *TreeIndex) error {
	// 1. the tree nodes intents changed since the cursor, read again: a node gone removes its path and
	//    everything under it.
	changed, err := changedTreeNodes(ctx, repoPath, t.Cursor)
	if err != nil {
		return err
	}
	read := changed.Nodes
	rowChanged := false
	for _, uid := range changed.Gone {
		entry, isIndexed := t.IDToPath[uid]
		if !isIndexed {
			continue
		}
		t.removeSubtree(entry.Data)
		rowChanged = true
	}

	// 2. the path of each node read is computed from its parent, indexed or read along; nodes are set
	//    shallowest first, so a move renames the paths under it before they are set themselves.
	paths := map[string]string{}
	for uid := range read {
		if _, err := pathOfReadNode(t, read, paths, uid); err != nil {
			return err
		}
	}
	byDepth := slices.SortedFunc(maps.Keys(read), func(a, b string) int {
		return strings.Count(paths[a], "/") - strings.Count(paths[b], "/")
	})
	for _, uid := range byDepth {
		if t.setNode(uid, paths[uid], read[uid]) {
			rowChanged = true
		}
	}

	// 3. the cursor moves; the file is written when a row changed, or when the history to read again
	//    behind it grew too long.
	t.Cursor = changed.Next
	historyBehindIsLong := changed.Read >= treeIndexRewriteLag
	if rowChanged || historyBehindIsLong {
		if err := writeTreeIndex(repoPath, t); err != nil {
			return newErrDBInternal(err, "failed to write tree index")
		}
	}
	return nil
}

// treeIndexRewriteLag is how many history entries the tree index file may lag behind before it is
// written though none of its rows changed.
var treeIndexRewriteLag = 1000

// setNode indexes node at path: a node moved renames every path under its former one. It tells whether a
// row changed.
func (t *TreeIndex) setNode(uid, path string, node *types.TreeNode) bool {
	entry := TreeIndexEntry{Data: path, Type: node.Type, AssetUID: node.AssetID}
	former, isIndexed := t.IDToPath[uid]
	if isIndexed && former == entry {
		return false
	}
	isMoved := isIndexed && former.Data != path
	if isMoved {
		t.renameSubtree(former.Data, path)
	}
	t.IDToPath[uid] = entry
	t.PathToID[path] = TreeIndexEntry{Data: uid, Type: node.Type, AssetUID: node.AssetID}
	return true
}

func (t *TreeIndex) renameSubtree(from, to string) {
	delete(t.PathToID, from)
	prefix := from + "/"
	for path, entry := range t.PathToID {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		moved := to + "/" + strings.TrimPrefix(path, prefix)
		delete(t.PathToID, path)
		t.PathToID[moved] = entry
		idEntry := t.IDToPath[entry.Data]
		idEntry.Data = moved
		t.IDToPath[entry.Data] = idEntry
	}
}

func (t *TreeIndex) removeSubtree(path string) {
	prefix := path + "/"
	for p, entry := range t.PathToID {
		isUnder := p == path || strings.HasPrefix(p, prefix)
		if !isUnder {
			continue
		}
		delete(t.PathToID, p)
		delete(t.IDToPath, entry.Data)
	}
}

// pathOfReadNode computes the path of a node read again, from its parent: read along, or already
// indexed.
func pathOfReadNode(
	t *TreeIndex,
	read map[string]*types.TreeNode,
	paths map[string]string,
	uid string,
) (string, error) {
	if path, ok := paths[uid]; ok {
		return path, nil
	}
	node := read[uid]
	parentPath := ""
	switch {
	case node.ParentID == "":
	case read[node.ParentID] != nil:
		p, err := pathOfReadNode(t, read, paths, node.ParentID)
		if err != nil {
			return "", err
		}
		parentPath = p
	default:
		parent, ok := t.IDToPath[node.ParentID]
		if !ok {
			return "", newErrDBInternal(nil, "no parent path found for tree node "+uid)
		}
		parentPath = parent.Data
	}
	path := fsutil.PathInternal(parentPath, node.Name)
	paths[uid] = path
	return path, nil
}

func isTreeIndexToRebuild(err error) bool {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	isMissing := fsutil.IsNotExist(err)
	isUnreadable := errors.As(err, &syntaxErr) || errors.As(err, &typeErr)
	isOtherFormat := errors.Is(err, errTreeIndexFormat)
	return isMissing || isUnreadable || isOtherFormat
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
