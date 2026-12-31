package db

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func GetJSONAssetFromRef(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
	forWrite bool,
) (*JSONAsset, error) {
	uid, err := assetUIDOf(ctx, opctx, ref, forWrite)
	if err != nil {
		return nil, err
	}
	assetNode, found, err := resolveJSONAsset(
		ctx, opctx,
		ref.RepoRef(),
		ref.AssetPath,
		uid,
		forWrite,
	)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, newErrTreeNodeAssetNotFound(ref.RepoPath, ref.AssetPath)
	}
	return assetNode, nil
}

type AddAssetToTreeRequest struct {
	RepoRef              *types.RepoRef
	TreePath             string
	BlobBranch           string
	ContentRootHash      string
	BaselineTimeStamp    time.Time
	Message              string // of the first commit, "Asset creation" for none
	Attrs                map[string]string
	Mount                string                   // UID of the mount the asset is created on, none for master
	Classes              types.ClassRules         // the rules giving its files their class
	Subassets            types.SubassetRules      // the rules naming the parts of its content
	FirstCommitSubassets []types.DetectedSubasset // the subassets found in the first commit's content
}

func AddAssetToTree(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	request AddAssetToTreeRequest,
) (*JSONAsset, *JSONTreeNode, error) {
	treePath := fsutil.PathInternal(request.TreePath)
	closestPath, err := IsAssetPathAvailable(ctx, opctx, request.RepoRef.Path, request.TreePath)
	if err != nil {
		return nil, nil, err
	}

	// TODO(db): look for orphan node tree (and then authorize rewrite for them)
	asset, err := createNewJSONAsset(ctx, opctx, request.RepoRef, request.TreePath)
	if err != nil {
		return nil, nil, err
	}

	if err := initAsset(
		opctx,
		asset.Data,
		request.BlobBranch,
		request.ContentRootHash,
		request.BaselineTimeStamp,
		request.FirstCommitSubassets,
		request.Message,
	); err != nil {
		return nil, nil, err
	}

	opctx.MarkCreated(types.NewRefEmpty(request.RepoRef.Path, treePath))
	asset.Data.Mount = request.Mount
	asset.Data.Classes = request.Classes
	asset.Data.Subassets = request.Subassets
	node, err := createAssetTreeNode(
		ctx, opctx,
		request.RepoRef,
		treePath,
		closestPath,
		asset.Data.AssetUID)
	if err != nil {
		return nil, nil, err
	}
	keys := make([]string, 0, len(request.Attrs))
	for k := range request.Attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		node.Data.SetAttr(k, request.Attrs[k], opctx.User, opctx.TimeStamp)
	}

	return asset, node, nil
}

func IsAssetPathAvailable(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
	treePath string,
) (string, error) {
	treePath = fsutil.PathInternal(treePath)
	treeIndex, err := opctx.TreeIndex(ctx, repoPath)
	if err != nil {
		return "", err
	}

	_, ok := treeIndex.PathToID[treePath]
	if ok {
		return "", newErrTreePathNotAvailable(repoPath, treePath)
	}

	closer := ""
	for p, e := range treeIndex.PathToID {
		if strings.HasPrefix(treePath, p+"/") {
			if e.Type == types.TreeNodeTypeAsset {
				return "", newErrTreePathNotAvailableWithinAsset(repoPath, treePath, p)
			}
			if len(p) > len(closer) {
				closer = p
			}
		}
	}

	return closer, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// assetUIDOf returns the uid of the asset at the path of ref: from the tree index, like the asset it
// names is read from the client's cache; from its tree node file in a transaction, for a write, or when
// the index entry has none.
func assetUIDOf(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
	forWrite bool,
) (string, error) {
	isFromIndex := !forWrite && !opctx.InTransaction()
	if isFromIndex {
		treeIndex, err := opctx.TreeIndex(ctx, ref.RepoPath)
		if err != nil {
			return "", err
		}
		entry, isIndexed := treeIndex.PathToID[ref.AssetPath]
		if !isIndexed {
			return "", newErrTreeNodeAssetNotFound(ref.RepoPath, ref.AssetPath)
		}
		if entry.Type == types.TreeNodeTypeDir {
			return "", newErrTreeNodeIsDir(ref.RepoPath, ref.AssetPath)
		}
		if entry.AssetUID != "" {
			return entry.AssetUID, nil
		}
	}

	jsonTreeNode, found, err := resolveJSONTreeNode(ctx, opctx, ref.RepoPath, ref.AssetPath, false)
	if err != nil {
		return "", err
	}
	if !found {
		return "", newErrTreeNodeAssetNotFound(ref.RepoPath, ref.AssetPath)
	}
	if jsonTreeNode.Data.Type == types.TreeNodeTypeDir {
		return "", newErrTreeNodeIsDir(ref.RepoPath, ref.AssetPath)
	}
	return jsonTreeNode.Data.AssetID, nil
}

func createAssetTreeNode(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoRef *types.RepoRef,
	treePath, fromPath, assetID string,
) (*JSONTreeNode, error) {
	treeIndex, err := opctx.TreeIndex(ctx, repoRef.Path)
	if err != nil {
		return nil, err
	}

	subPath := strings.TrimPrefix(treePath, fromPath)
	subPath = strings.TrimPrefix(subPath, "/")

	subDirs := strings.Split(subPath, "/")

	if len(subDirs) == 0 {
		return nil, nil
	}

	currDir := fromPath
	var parentID string

	if fromPath == "" {
		parentID = ""
	} else {
		tmp, ok := treeIndex.PathToID[fromPath]
		if !ok {
			return nil, nil // TODO error
		}
		parentID = tmp.Data
	}

	for _, d := range subDirs[:len(subDirs)-1] {
		currDir = fsutil.PathInternal(currDir, d)
		jsonTreeNode, err := createNewJSONTreeNode(
			ctx, opctx,
			repoRef.Path,
			currDir,
			parentID,
			types.TreeNodeTypeDir,
		)
		if err != nil {
			return nil, err
		}

		parentID = jsonTreeNode.Data.ID
	}

	ret, err := createNewJSONTreeNode(
		ctx, opctx,
		repoRef.Path,
		treePath,
		parentID,
		types.TreeNodeTypeAsset,
	)
	if err != nil {
		return nil, err
	}
	ret.Data.AssetID = assetID

	return ret, nil
}

func newErrTreeNodeIsDir(repoPath, treePath string) error {
	fullPath := fsutil.PathOS(repoPath, treePath)
	return types.NewVitError(
		types.ErrNotAnAsset,
		[]string{fmt.Sprintf("path %s point to a directory, not an asset.", fullPath)},
		[]any{"repoPath", repoPath, "treeNode", treePath},
	)
}

func newErrTreeNodeAssetNotFound(repoPath, treePath string) error {
	fullPath := fsutil.PathOS(repoPath, treePath)
	return types.NewVitError(
		types.ErrPathNotFound,
		[]string{fmt.Sprintf("asset not found at: %s", fullPath)},
		[]any{"repoPath", repoPath, "treeNode", treePath},
	)
}

func newErrTreePathNotAvailable(repoPath, treePath string) error {
	fullPath := fsutil.PathOS(repoPath, treePath)
	return types.NewVitError(
		types.ErrPathTaken,
		[]string{fmt.Sprintf("tree path not available: %s", fullPath)},
		[]any{"repoPath", repoPath, "treeNode", treePath},
	)
}

func newErrTreePathNotAvailableWithinAsset(repoPath, treePath, existingAssetPath string) error {
	fullPath1 := fsutil.PathOS(repoPath, treePath)
	fullPath2 := fsutil.PathOS(repoPath, existingAssetPath)
	return types.NewVitError(
		types.ErrPathTaken,
		[]string{
			fmt.Sprintf("tree path not available: %s", fullPath1),
			fmt.Sprintf("an asset already exists at: %s", fullPath2),
			"Asset can't be nested within another asset",
		},
		[]any{
			"repoPath", repoPath,
			"treeNode", treePath,
			"existingAsset", existingAssetPath,
		},
	)
}
