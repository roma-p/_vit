package vit

import (
	"context"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"vit/internal/cache"

	"vit/internal/blob"
	"vit/internal/config"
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
		if strings.Contains(p, "@") || types.HasInner(p) {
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
	if req.Path {
		return onlyPath(out)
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
	ref, err := workspace.ResolveRefWithInner(ctx, opctx, pathOrRef)
	if err != nil {
		return nil, err
	}
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}
	pinned, commitID, err := db.ResolveCommitForDependency(asset.Data, ref)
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
	if ref.InnerType != types.InnerNone {
		if ref.RefType == types.RefTypeTag {
			ref.TagName = pinned.TagName
		}
		return lsInner(ctx, opctx, ref, asset.Data, commit)
	}
	presentedPath := presentedPathOf(opctx, ref, pinned)
	if req.Path {
		named := ref
		if ref.RefType == types.RefTypeTag {
			named = pinned
		}
		return &types.LsResult{Kind: "object", Path: named.SnapshotPath(), AbsPath: presentedPath}, nil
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
		Kind:    "object",
		Path:    ref.SnapshotPath(),
		AbsPath: presentedPath,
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

// lsInner lists the part of an object its ref names: a subasset, or a folder or a file of the object. A
// commit or a tag is read from its commit (its content and the subassets it recorded), with no walk; a
// branch from its workspace, its subassets detected now.
func lsInner(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref, asset *types.Asset, commit *types.AssetCommit) (*types.LsResult, error) {
	wsPath, _, _ := workspace.ResolveWorkspacePathFromRef(opctx, ref.RepoPath, ref)
	result := &types.LsResult{Path: ref.SnapshotPath() + ref.InnerPath()}
	isBranch := ref.RefType == types.RefTypeBranch

	if ref.InnerType == types.InnerSubasset {
		subassets := commit.Subassets
		if isBranch {
			var err error
			subassets, err = branchSubassets(ctx, opctx, asset, ref, wsPath, true)
			if err != nil {
				return nil, err
			}
		}
		at := slices.IndexFunc(subassets, func(s types.DetectedSubasset) bool { return s.Name == ref.Inner })
		if at < 0 {
			return nil, newErrNoSubasset(ref, subassets)
		}
		result.Kind = "subasset"
		result.Subasset = &subassets[at]
		result.AbsPath = absIn(wsPath, subassets[at].Path)
		return result, nil
	}

	if isBranch {
		return lsBranchPath(result, ref, asset, opctx, wsPath)
	}
	content, err := blob.LoadContentTree(ref.RepoPath, ref.AssetPath, commit.Content)
	if err != nil {
		return nil, err
	}
	if folder := blob.ContentNodeAt(content, ref.Inner); folder != nil {
		result.Kind = "folder"
		result.AbsPath = absIn(wsPath, ref.Inner)
		for _, c := range folder.Children {
			result.Entries = append(result.Entries, types.LsEntry{Name: c.Name, IsDir: true})
		}
		for _, f := range folder.Files {
			result.Entries = append(result.Entries, types.LsEntry{Name: f.Name, Size: f.Size})
		}
		sortEntries(result.Entries)
		return result, nil
	}
	parent := blob.ContentNodeAt(content, fsutil.DirInternal(ref.Inner))
	if parent != nil {
		for _, f := range parent.Files {
			if f.Name == fsutil.BaseInternal(ref.Inner) {
				return fileResult(result, opctx, asset, ref, wsPath, f.Size)
			}
		}
	}
	return nil, newErrNoPathInObject(ref)
}

// lsBranchPath lists a folder or a file of a branch's workspace.
func lsBranchPath(result *types.LsResult, ref *types.Ref, asset *types.Asset, opctx *opcontext.OperationContext, wsPath string) (*types.LsResult, error) {
	path := fsutil.PathOS(wsPath, ref.Inner)
	info, err := os.Stat(path)
	if wsPath == "" || err != nil {
		return nil, newErrNoPathInObject(ref)
	}
	if !info.IsDir() {
		return fileResult(result, opctx, asset, ref, wsPath, info.Size())
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, newErrNoPathInObject(ref)
	}
	result.Kind = "folder"
	result.AbsPath = path
	for _, e := range entries {
		entry := types.LsEntry{Name: e.Name(), IsDir: e.IsDir()}
		if info, err := e.Info(); err == nil && !e.IsDir() {
			entry.Size = info.Size()
		}
		result.Entries = append(result.Entries, entry)
	}
	sortEntries(result.Entries)
	return result, nil
}

// fileResult describes the file of an object the ref names: its size, path, subasset and class.
func fileResult(result *types.LsResult, opctx *opcontext.OperationContext, asset *types.Asset, ref *types.Ref, wsPath string, size int64) (*types.LsResult, error) {
	file := &types.LsFile{Path: ref.Inner, Size: size, Class: config.ClassOf(asset.Classes, ref.Inner)}
	if cfg := classConfigOf(opctx, asset.RepoUID); cfg != nil {
		file.Policy = cfg.PolicyOf(asset.Classes, ref.Inner)
	}
	detected, err := blob.DetectSubassets(asset.Subassets, []string{ref.Inner})
	if err != nil {
		return nil, err
	}
	if len(detected) > 0 {
		file.Subasset = detected[0].Name
	}
	result.Kind = "file"
	result.File = file
	result.AbsPath = absIn(wsPath, ref.Inner)
	return result, nil
}

// sortEntries puts the folders first, then the files, each by name.
func sortEntries(entries []types.LsEntry) {
	slices.SortFunc(entries, func(a, b types.LsEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// onlyPath keeps the absolute path of an object or a part of one: an error for a folder of the repo or an
// asset, which have none, and for an object not presented.
func onlyPath(r *types.LsResult) (*types.LsResult, error) {
	isObjectOrPart := r.Kind != "dir" && r.Kind != "asset"
	if !isObjectOrPart {
		return nil, types.NewVitError(
			types.ErrInvalidInut,
			[]string{"--path takes an object or a part of one, " + r.Path + " is a " + r.Kind},
			[]any{"path", r.Path},
		)
	}
	if r.AbsPath == "" {
		return nil, types.NewVitError(
			types.ErrPointerNotFound,
			[]string{r.Path + " is not presented in the workspace"},
			[]any{"ref", r.Path},
		)
	}
	return &types.LsResult{Kind: "path", Path: r.Path, AbsPath: r.AbsPath}, nil
}

// presentedPathOf is the folder an object is presented in, none when it is not; a floating tag's is its
// version's.
func presentedPathOf(opctx *opcontext.OperationContext, ref, pinned *types.Ref) string {
	presented := ref
	if ref.RefType == types.RefTypeTag {
		presented = pinned
	}
	path, _, _ := workspace.ResolveWorkspacePathFromRef(opctx, presented.RepoPath, presented)
	return path
}

// absIn is the path of rel in the object's folder at wsPath, none when the object is not presented.
func absIn(wsPath, rel string) string {
	if wsPath == "" {
		return ""
	}
	return fsutil.PathOS(wsPath, rel)
}

func newErrNoSubasset(ref *types.Ref, subassets []types.DetectedSubasset) error {
	names := make([]string, len(subassets))
	for i, s := range subassets {
		names[i] = s.Name
	}
	return types.NewVitError(
		types.ErrPathNotFound,
		[]string{"no subasset " + ref.Inner + " in " + ref.SnapshotPath() + ", its subassets: " + strings.Join(names, ", ")},
		[]any{"ref", ref.SnapshotPath(), "subasset", ref.Inner},
	)
}

func newErrNoPathInObject(ref *types.Ref) error {
	return types.NewVitError(
		types.ErrPathNotFound,
		[]string{"no file or folder " + ref.Inner + " in " + ref.SnapshotPath()},
		[]any{"ref", ref.SnapshotPath(), "path", ref.Inner},
	)
}
