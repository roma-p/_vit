package cache

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/history"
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
	Mount    string             `json:"mount,omitempty"`     // UID of the asset's mount, read from the asset: empty for master and dir.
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

// Clone copies the index: the copy can change without changing the index.
func (t *TreeIndex) Clone() *TreeIndex {
	return &TreeIndex{
		IDToPath: maps.Clone(t.IDToPath),
		PathToID: maps.Clone(t.PathToID),
		Cursor:   maps.Clone(t.Cursor),
	}
}

func InitTreeIndex(repoPath string) error {
	if err := writeTreeIndex(repoPath, &TreeIndex{Cursor: history.Cursor{}}); err != nil {
		return newErrInternal(err, "failed to write the tree index")
	}
	return nil
}

// loadTreeIndex returns the tree index of a repo: read from its file and brought up to date from the
// history, or rebuilt from the store when missing, unreadable, of another format or following a lost
// history. A path holding no repo has none.
func loadTreeIndex(ctx context.Context, repoPath string) (*TreeIndex, error) {
	// 1. a path holding no repo (a repo not mounted, moved) has no index: nothing is written there.
	if !fsutil.CheckPathIsVitRepo(repoPath) {
		return nil, newErrRepoNotMounted(repoPath)
	}

	// 2. a rebuild in progress is waited for.
	if err := fsutil.WaitForLockRelease(ctx, pathTreeRebuild(repoPath)); err != nil {
		return nil, err
	}

	// 3. an index missing, unreadable or of another format is rebuilt from the store.
	treeIndex, err := readTreeIndex(repoPath)
	if errors.Is(err, ErrToRebuild) {
		return buildTreeIndex(ctx, repoPath)
	}
	if err != nil {
		return nil, newErrInternal(err, "failed to read tree index")
	}

	// 4. otherwise it follows the history from its cursor; an index whose cursor points into a history
	//    reset or lost is rebuilt too.
	err = refreshTreeIndex(ctx, repoPath, treeIndex)
	isCursorLost := errors.Is(err, history.ErrCursorLost)
	if isCursorLost {
		if err := ForgetFile(pathTreeIndex(repoPath)); err != nil {
			return nil, err
		}
		return buildTreeIndex(ctx, repoPath)
	}
	if err != nil {
		return nil, err
	}
	return treeIndex, nil
}

// buildTreeIndex rebuilds the TreeIndex and writes it on disk, as well as returning it.
// It reads every tree node: it only repairs an index missing, unreadable or of another format.
func buildTreeIndex(ctx context.Context, repoPath string) (*TreeIndex, error) {
	return Rebuild(ctx, repoPath, pathTreeRebuild(repoPath),
		func() (*TreeIndex, error) { return readTreeIndex(repoPath) },
		func(head history.Cursor) (*TreeIndex, error) { return scanTreeIndex(ctx, repoPath, head) },
	)
}

// scanTreeIndex builds the TreeIndex from every tree node of the store, up to date with cursor. It reads
// the nodes on disk only: the nodes an operation holds and has not written yet are no part of it.
func scanTreeIndex(ctx context.Context, repoPath string, cursor history.Cursor) (*TreeIndex, error) {
	treeIndex := NewTreeIndex()
	treeIndex.Cursor = cursor

	// 1. every tree node of the store, read in parallel.
	treeNodePaths, err := ScanTreeNodeFiles(repoPath)
	if err != nil {
		return nil, err
	}
	nodes, err := ReadTreeNodes(ctx, treeNodePaths)
	if err != nil {
		return nil, err
	}
	idToTreeNode := make(idToTreeNode, len(nodes))
	for _, n := range nodes {
		idToTreeNode[n.ID] = *n
	}

	// 2. Building TreeIndex from idToTreeNode (path resolution)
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

	// 3. the mount of every asset, read from the assets.
	if err := treeIndex.readMounts(ctx, repoPath, assetUIDsOf(treeIndex.IDToPath)); err != nil {
		return nil, err
	}

	// 4. Write to disk.
	if err := writeTreeIndex(repoPath, treeIndex); err != nil {
		return nil, newErrInternal(err, "failed to write tree index")
	}

	return treeIndex, nil
}

// refreshTreeIndex brings the index up to date from its cursor (ChangedTreeNodes), in place: for an
// index no one else holds yet.
func refreshTreeIndex(ctx context.Context, repoPath string, t *TreeIndex) error {
	changed, err := ChangedTreeNodes(ctx, repoPath, t.Cursor)
	if err != nil {
		return err
	}
	if err := t.readAlong(ctx, repoPath, changed); err != nil {
		return err
	}
	rowChanged, err := t.apply(changed)
	if err != nil {
		return err
	}
	mustWrite := rowChanged || changed.Read >= RewriteLag
	if !mustWrite {
		return nil
	}
	return keepTreeIndex(repoPath, t)
}

// apply sets the nodes changed in the index and removes those gone: a node created or moved gets its path
// from its parent, a node moved renames every path under it, a node gone removes them. The cursor moves
// to the one read along. It tells whether a row changed.
func (t *TreeIndex) apply(changed *ChangedNodes) (bool, error) {
	// 1. a node gone removes its path and everything under it.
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
			return false, err
		}
	}
	byDepth := slices.SortedFunc(maps.Keys(read), func(a, b string) int {
		return strings.Count(paths[a], "/") - strings.Count(paths[b], "/")
	})
	for _, uid := range byDepth {
		if t.setNode(uid, paths[uid], read[uid], changed.Mounts[read[uid].AssetID]) {
			rowChanged = true
		}
	}
	t.Cursor = changed.Next
	return rowChanged, nil
}

// readAlong reads what the changes need besides their nodes: the parents missing, and the mounts of the
// assets new to the index.
func (t *TreeIndex) readAlong(ctx context.Context, repoPath string, changed *ChangedNodes) error {
	if err := t.readMissingParents(ctx, repoPath, changed); err != nil {
		return err
	}
	var newAssets []string
	for uid, node := range changed.Nodes {
		_, isIndexed := t.IDToPath[uid]
		isNewAsset := !isIndexed && node.AssetID != ""
		if isNewAsset {
			newAssets = append(newAssets, node.AssetID)
		}
	}
	mounts, err := readAssetMounts(ctx, repoPath, newAssets)
	if err != nil {
		return err
	}
	changed.Mounts = mounts
	return nil
}

// readMissingParents reads the parents of the nodes changed that neither the changes nor the index hold,
// up to a known one: a node is only written once its parent exists, but the parent's file may not be
// visible yet to this client when its intent is read (NFS), or its intent may be missing. A parent read
// is no longer gone. A parent still missing is left to apply, which reports it.
func (t *TreeIndex) readMissingParents(ctx context.Context, repoPath string, changed *ChangedNodes) error {
	for {
		missing := map[string]bool{}
		for _, node := range changed.Nodes {
			_, isChanged := changed.Nodes[node.ParentID]
			_, isIndexed := t.IDToPath[node.ParentID]
			isKnown := node.ParentID == "" || isChanged || isIndexed
			if !isKnown {
				missing[node.ParentID] = true
			}
		}
		if len(missing) == 0 {
			return nil
		}
		parents, _, err := fsutil.ReadStoreObjects[types.TreeNode](ctx, repoPath, types.StoreKindTreeNode, slices.Collect(maps.Keys(missing)), confirmTries)
		if err != nil {
			return newErrInternal(err, "failed to read the parents of the changed tree nodes")
		}
		if len(parents) == 0 {
			return nil
		}
		for id, parent := range parents {
			changed.Nodes[id] = parent
		}
		changed.Gone = slices.DeleteFunc(changed.Gone, func(id string) bool { return parents[id] != nil })
	}
}

// next is the version of a shared index after changes, leaving it whole: a copy with the changes applied
// when rows change, else the same rows with the new cursor.
func (t *TreeIndex) next(changed *ChangedNodes) (*TreeIndex, error) {
	hasRowChanges := len(changed.Nodes) > 0 || len(changed.Gone) > 0
	next := &TreeIndex{IDToPath: t.IDToPath, PathToID: t.PathToID}
	if hasRowChanges {
		next = t.Clone()
	}
	if _, err := next.apply(changed); err != nil {
		return nil, err
	}
	return next, nil
}

// keepTreeIndex writes the index file.
func keepTreeIndex(repoPath string, t *TreeIndex) error {
	if err := writeTreeIndex(repoPath, t); err != nil {
		return newErrInternal(err, "failed to write tree index")
	}
	return nil
}

// setNode indexes node at path, on mount when it is new to the index (an asset's mount never changes): a
// node moved renames every path under its former one. It tells whether a row changed.
func (t *TreeIndex) setNode(uid, path string, node *types.TreeNode, mount string) bool {
	former, isIndexed := t.IDToPath[uid]
	if isIndexed {
		mount = former.Mount
	}
	entry := TreeIndexEntry{Data: path, Type: node.Type, AssetUID: node.AssetID, Mount: mount}
	if isIndexed && former == entry {
		return false
	}
	isMoved := isIndexed && former.Data != path
	if isMoved {
		t.renameSubtree(former.Data, path)
	}
	t.IDToPath[uid] = entry
	t.PathToID[path] = TreeIndexEntry{Data: uid, Type: node.Type, AssetUID: node.AssetID, Mount: mount}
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
			return "", newErrInternal(nil, "no parent path found for tree node "+uid)
		}
		parentPath = parent.Data
	}
	path := fsutil.PathInternal(parentPath, node.Name)
	paths[uid] = path
	return path, nil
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
		return "", newErrInternal(nil, fmt.Sprintf("no parent path found for %s", path))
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

// readMounts sets the mount of the assets of uids, read from them, on their entries.
func (t *TreeIndex) readMounts(ctx context.Context, repoPath string, uids []string) error {
	mounts, err := readAssetMounts(ctx, repoPath, uids)
	if err != nil {
		return err
	}
	for id, entry := range t.IDToPath {
		mount, isOnAMount := mounts[entry.AssetUID]
		if !isOnAMount {
			continue
		}
		entry.Mount = mount
		t.IDToPath[id] = entry
		pathEntry := t.PathToID[entry.Data]
		pathEntry.Mount = mount
		t.PathToID[entry.Data] = pathEntry
	}
	return nil
}

// readAssetMounts reads the mount of the assets of uids, in parallel: the assets on a mount other than
// master, by uid. An asset not found is left on master. A repo that declares no mount has every asset on
// master: none is read.
func readAssetMounts(ctx context.Context, repoPath string, uids []string) (map[string]string, error) {
	mounts := map[string]string{}
	if len(uids) == 0 || !hasMultiPoints(repoPath) {
		return mounts, nil
	}
	read, _, err := fsutil.ReadStoreObjects[types.Asset](ctx, repoPath, types.StoreKindAsset, uids, confirmTries)
	if err != nil {
		return nil, newErrInternal(err, "failed to read the mounts of the assets")
	}
	for uid, a := range read {
		if a.Mount != "" {
			mounts[uid] = a.Mount
		}
	}
	return mounts, nil
}

func hasMultiPoints(repoPath string) bool {
	cfg, err := config.LoadRepoConfig(repoPath)
	if err != nil {
		return true
	}
	return len(cfg.Mounts) > 0
}

func assetUIDsOf(entries map[string]TreeIndexEntry) []string {
	var uids []string
	for _, e := range entries {
		if e.AssetUID != "" {
			uids = append(uids, e.AssetUID)
		}
	}
	return uids
}

func readTreeIndex(repoPath string) (*TreeIndex, error) {
	file, err := ReadFile[[][5]string](pathTreeIndex(repoPath), treeIndexFormat, 1)
	if err != nil {
		return nil, err
	}
	t := &TreeIndex{
		IDToPath: make(map[string]TreeIndexEntry, len(file.Data)),
		PathToID: make(map[string]TreeIndexEntry, len(file.Data)),
		Cursor:   file.Cursor,
	}
	for _, r := range file.Data {
		typ := types.TreeNodeType(r[1])
		t.IDToPath[r[0]] = TreeIndexEntry{Data: r[2], Type: typ, AssetUID: r[3], Mount: r[4]}
		t.PathToID[r[2]] = TreeIndexEntry{Data: r[0], Type: typ, AssetUID: r[3], Mount: r[4]}
	}
	return t, nil
}

// writeTreeIndex writes tree_index.json: the index as rows [id, type, path, asset uid, mount uid], sorted by
// path; a row written before mounts has 4 columns, read with no mount.
func writeTreeIndex(repoPath string, t *TreeIndex) error {
	rows := make([][5]string, 0, len(t.IDToPath))
	for id, e := range t.IDToPath {
		rows = append(rows, [5]string{id, string(e.Type), e.Data, e.AssetUID, e.Mount})
	}
	slices.SortFunc(rows, func(a, b [5]string) int { return strings.Compare(a[2], b[2]) })
	return WriteFile(pathTreeIndex(repoPath), &File[[][5]string]{
		Format: treeIndexFormat,
		Cursor: t.Cursor,
		Data:   rows,
	})
}

const treeIndexFormat = 1

func pathTreeIndex(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "tree_index.json")
}

func pathTreeRebuild(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", ".tree_rebuild")
}
