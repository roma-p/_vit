package vit

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"vit/internal/cache"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Ls lists a tree path or an object. Read-only (no transaction), rich result:
//   - a directory      → its children (dirs + assets)
//   - an asset         → its branches + tag families (with the latest version)
//   - an object (a ref)→ author/size/date...
//
// Accepts a workspace path, a tree path, or a ref string (`…@branch=base`).
func (c *Client) Ls(ctx context.Context, path string, req types.LsRequest) (*types.LsResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("Ls", "path", path, "lineage", req.Lineage)

	var out *types.LsResult
	err := c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, p string) error {
		if strings.Contains(p, "@") {
			var err error
			out, err = lsObject(ctx, opctx, p, req)
			return err
		}

		idx, err := opctx.TreeIndex(ctx, opctx.RepoPath())
		if err != nil {
			return err
		}

		pInt := fsutil.PathInternal(p)
		if pInt == "" || pInt == "." {
			out = lsDir(opctx, idx, ".")
			return nil
		}
		if entry, ok := idx.PathToID[pInt]; ok {
			switch entry.Type {
			case types.TreeNodeTypeAsset:
				out, err = lsAsset(ctx, opctx, pInt)
				return err
			case types.TreeNodeTypeDir:
				out = lsDir(opctx, idx, pInt)
				return nil
			}
		}
		out, err = lsObject(ctx, opctx, p, req)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func lsDir(opctx *opcontext.OperationContext, idx *cache.TreeIndex, dirPath string) *types.LsResult {
	var children []types.LsChild
	for p, entry := range idx.PathToID {
		if p == "" || p == "." {
			continue
		}
		if fsutil.DirInternal(p) != dirPath {
			continue
		}
		children = append(children, types.LsChild{
			Name:  fsutil.BaseInternal(p),
			Type:  string(entry.Type),
			Mount: mountName(opctx, opctx.CurrRepoUID, entry.Mount),
		})
	}
	sort.Slice(children, func(i, j int) bool { return children[i].Name < children[j].Name })
	return &types.LsResult{Kind: "dir", Path: dirPath, Children: children}
}

func lsAsset(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	assetPath string,
) (*types.LsResult, error) {
	repo := opctx.Repo()
	ref := &types.Ref{RepoUID: repo.UID, RepoPath: repo.Path, Site: repo.Site, AssetPath: assetPath}
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}

	branches := make([]string, 0, len(asset.Data.Branches))
	for b := range asset.Data.Branches {
		branches = append(branches, b)
	}
	sort.Strings(branches)

	fams := make([]types.LsTagFamily, 0, len(asset.Data.Tags))
	for family, bySite := range asset.Data.Tags {
		latest := ""
		for _, byName := range bySite {
			for name := range byName {
				if string(name) > latest {
					latest = string(name)
				}
			}
		}
		fams = append(fams, types.LsTagFamily{Family: string(family), Latest: latest})
	}
	sort.Slice(fams, func(i, j int) bool { return fams[i].Family < fams[j].Family })

	return &types.LsResult{
		Kind:        "asset",
		Path:        assetPath,
		Branches:    branches,
		TagFamilies: fams,
		Mount:       mountName(opctx, repo.UID, asset.Data.Mount),
		Classes:     asset.Data.Classes,
		Subassets:   asset.Data.Subassets,
	}, nil
}

func lsObject(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	pathOrRef string,
	req types.LsRequest,
) (*types.LsResult, error) {
	lineageDepth := req.Lineage
	ref, err := workspace.ResolveRefFromPath(ctx, opctx, pathOrRef)
	if err != nil {
		return nil, err
	}
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}
	_, commitID, err := db.ResolveCommitForDependency(asset.Data, ref)
	if err != nil {
		return nil, err
	}
	commit, err := db.GetCommit(asset.Data, commitID)
	if err != nil {
		return nil, err
	}

	if ref.RefType == types.RefTypeCommit {
		if ref.CommitID == "" {
			ref.CommitID = commitID
		}
		if commit.IsSnapshot {
			ref.SnapshotKey = commit.SnapshotKey(commitID)
		}
	}

	size, err := contentSize(ref.RepoPath, ref.AssetPath, commit.Content)
	if err != nil {
		return nil, err
	}

	g, _ := db.GetDependencies(ctx, opctx, ref)
	usedBy, _ := db.GetUsedBy(ctx, opctx, ref)
	producedBy, _ := db.GetProducedBy(ctx, opctx, ref)
	var lineage *types.DepGraph
	if lineageDepth != 0 {
		lineage, _ = db.GetLineage(ctx, opctx, ref, lineageDepth)
	}
	if lineage != nil && len(lineage.Edges) == 0 {
		lineage = nil
	}

	wsPath, _, _ := workspace.ResolveWorkspacePathFromRef(opctx, ref.RepoPath, ref)
	subassets := commit.Subassets
	if ref.RefType == types.RefTypeBranch {
		subassets, err = branchSubassets(ctx, opctx, asset.Data, ref, wsPath, req.Subassets)
		if err != nil {
			return nil, err
		}
	}

	return &types.LsResult{
		Kind: "object",
		Path: ref.SnapshotPath(),
		Object: &types.LsObject{
			Ref:           ref,
			WorkspacePath: wsPath,
			Mount:         mountName(opctx, ref.RepoUID, asset.Data.Mount),
			Subassets:     subassets,
			Author:        commit.Author,
			Timestamp:     commit.Timestamp,
			Size:          size,
			Dependencies:  g,
			UsedBy:        usedBy,
			ProducedBy:    producedBy,
			Lineage:       lineage,
		},
	}, nil
}

// branchSubassets detects, when asked, the subassets a snapshot of the branch would record now: in its
// workspace, its dependencies and ignored files left out. None when not asked: a branch records none.
func branchSubassets(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	asset *types.Asset,
	ref *types.Ref,
	wsPath string,
	isAsked bool,
) ([]types.DetectedSubasset, error) {
	if !isAsked || len(asset.Subassets) == 0 || wsPath == "" {
		return nil, nil
	}
	branch, err := db.GetBranchCommit(asset, ref.BranchName)
	if err != nil {
		return nil, err
	}
	onTheBranch, err := fsutil.NewDirStatFromDir(ctx, wsPath, versionedOnly(opctx, asset, branch.Dependencies))
	if err != nil {
		return nil, workspace.NewErrUntrackedFile(ref.RelativePath())
	}
	return blob.DetectSubassets(asset.Subassets, slices.Collect(maps.Keys(onTheBranch.Data)))
}

// mountName names the mount uid of the repo repoUID on this site: none for master, the uid itself for a
// mount this site does not declare.
func mountName(opctx *opcontext.OperationContext, repoUID, uid string) string {
	if uid == "" {
		return ""
	}
	mount, err := opctx.MountOf(&types.Asset{RepoUID: repoUID, Mount: uid})
	if err != nil {
		return uid
	}
	return mount.Name
}

func contentSize(repoPath, assetPath, contentHash string) (int64, error) {
	node, err := blob.LoadContentTree(repoPath, assetPath, contentHash)
	if err != nil {
		return 0, err
	}
	return sumContentSize(node), nil
}

func sumContentSize(n *types.ContentNode) int64 {
	var s int64
	for _, f := range n.Files {
		s += f.Size
	}
	for _, c := range n.Children {
		s += sumContentSize(c)
	}
	return s
}
