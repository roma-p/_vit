package db

import (
	"context"
	"fmt"
	"strings"
	"vit/internal/cache"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

type JSONTreeNode = fsutil.JSONHandler[types.TreeNode]

// GetTreeNode returns the tree node at treePath; forWrite holds it for the operation, written at the
// flush.
func GetTreeNode(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath, treePath string,
	forWrite bool,
) (*JSONTreeNode, error) {
	node, found, err := resolveJSONTreeNode(ctx, opctx, repoPath, treePath, forWrite)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newErrNoTreeNode(repoPath, treePath)
	}
	return node, nil
}

func ResolveAssetPath(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath, path string,
) (string, error) {
	idx, err := opctx.TreeIndex(ctx, repoPath)
	if err != nil {
		return "", err
	}
	p := fsutil.PathInternal(path)
	if e, ok := idx.PathToID[p]; ok && e.Type == types.TreeNodeTypeAsset {
		return p, nil
	}
	return "", newErrNotAnAssetPath(idx, repoPath, p)
}

func createNewJSONTreeNode(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath, treePath, parentID string,
	treeNodeType types.TreeNodeType,
) (*JSONTreeNode, error) {
	name := fsutil.BaseInternal(treePath)

	treeIndex, err := opctx.TreeIndexToEdit(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	uid := fsutil.GenerateUID(16)
	ret, err := fsutil.ResolveHandler(
		ctx,
		opctx.JSONPool,
		treeNodeJSONPath(repoPath, uid),
		true,
		&types.TreeNode{
			ID:       uid,
			Name:     name,
			ParentID: parentID,
			Type:     treeNodeType,
		},
	)
	if err != nil {
		return nil, err
	}

	treeIndex.AddPath(treePath, uid, treeNodeType)

	return ret, nil
}

func resolveJSONTreeNode(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath, treeNodePath string,
	forWrite bool,
) (*JSONTreeNode, bool, error) {
	treeIndex, err := opctx.TreeIndex(ctx, repoPath)
	if err != nil {
		return nil, false, err
	}

	entry, ok := treeIndex.PathToID[treeNodePath]
	if !ok {
		return nil, false, nil
	}

	path := treeNodeJSONPath(repoPath, entry.Data)
	ret, err := fsutil.ResolveHandler[types.TreeNode](ctx, opctx.JSONPool, path, forWrite, nil)
	if fsutil.IsNotExist(err) {
		return nil, false, newTreeNodeNotFoundError(repoPath, treeNodePath, path)
	}
	return ret, true, err
}

// -- FILE LOCAL -------------------------------------------------------------

func treeNodeJSONPath(repoPath, uid string) string {
	return fsutil.StorePath(repoPath, types.StoreKindTreeNode, uid, ".json")
}

func newTreeNodeNotFoundError(repoPath, treePath, expectedPath string) error {
	fullPath := fsutil.PathOS(repoPath, treePath)
	return types.NewVitError(
		types.ErrPathNotFound,
		[]string{fmt.Sprintf("tree node not found for: %s at %s", fullPath, expectedPath)},
		[]any{"repoPath", repoPath, "treeNode", treePath, "treeNodePath", expectedPath},
	)
}

func newErrNoTreeNode(repoPath, treePath string) error {
	fullPath := fsutil.PathOS(repoPath, treePath)
	return types.NewVitError(
		types.ErrPathNotFound,
		[]string{fmt.Sprintf("no asset or directory at: %s", fullPath)},
		[]any{"repoPath", repoPath, "treeNode", treePath},
	)
}

func newErrNotAnAssetPath(idx *cache.TreeIndex, repoPath, p string) error {
	fullPath := fsutil.PathOS(repoPath, p)
	msg := fmt.Sprintf("no asset at: %s", fullPath)
	if e, ok := idx.PathToID[p]; ok && e.Type == types.TreeNodeTypeDir {
		msg = fmt.Sprintf("%s is a directory, not an asset", fullPath)
	} else {
		cur, _, _ := strings.Cut(p, "@")
		for ; cur != "" && cur != "."; cur = fsutil.DirInternal(cur) {
			if e, ok := idx.PathToID[cur]; ok && e.Type == types.TreeNodeTypeAsset {
				msg = fmt.Sprintf("%s is not an asset path, give the asset itself: %s", fullPath, fsutil.PathOS(repoPath, cur))
				break
			}
		}
	}
	return types.NewVitError(
		types.ErrNotAnAsset,
		[]string{msg},
		[]any{"repoPath", repoPath, "path", p},
	)
}
