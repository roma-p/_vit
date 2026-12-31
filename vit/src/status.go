package vit

import (
	"context"
	"maps"
	"slices"
	"time"

	"vit/internal/blob"
	"vit/internal/config"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) Status(ctx context.Context, path string) (*types.StatusResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}

	path = fsutil.PathInternal(path)

	var changeRecord *types.ChangeRecord

	err := c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, path string) error {
		ref, err := workspace.ResolveRefFromPath(ctx, opctx, path)
		if err != nil {
			return err
		}
		if err := ref.CheckTypeOfRef(types.RefTypeBranch); err != nil {
			return err
		}

		r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
			Opctx:     opctx,
			BranchRef: ref,
		})
		if err != nil {
			return err
		}

		changeRecord = r.ChangeRecord
		return nil
	})
	if err != nil {
		return nil, err
	}

	ret := (*types.StatusResult)(changeRecord)
	return ret, nil
}

type resolveChangeRecordRequest struct {
	Opctx     *opcontext.OperationContext
	BranchRef *types.Ref
	Prepared  *resolveChangeRecordResult
}

type resolveChangeRecordResult struct {
	ChangeRecord          *types.ChangeRecord
	PrevCommitContentNode *types.ContentNode
	WorkspaceDirStat      *types.DirStat
	Base                  *types.AssetCommit
	DroppedMoved          []string // files of the last commit a class moves that the branch no longer has: out of the next commit
}

func resolveChangeRecord(
	ctx context.Context,
	request resolveChangeRecordRequest,
) (*resolveChangeRecordResult, error) {
	isCreatedNow := request.Opctx.IsCreatedInTransaction(request.BranchRef)
	var workspacePath string
	if !isCreatedNow {
		path, ok, err := workspace.ResolveWorkspacePathFromRef(request.Opctx, request.BranchRef.RepoPath, request.BranchRef)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, workspace.NewErrUntrackedFile(request.BranchRef.RelativePath())
		}
		workspacePath = path
	}

	jsonAsset, err := db.GetJSONAssetFromRef(
		ctx,
		request.Opctx,
		request.BranchRef,
		false,
	)
	if err != nil {
		return nil, err
	}

	commitBranch, err := db.GetBranchCommit(
		jsonAsset.Data,
		request.BranchRef.BranchName,
	)
	if err != nil {
		return nil, err
	}
	if request.Prepared != nil && sameDiffBase(request.Prepared.Base, commitBranch) {
		return request.Prepared, nil
	}

	baseline := commitBranch.Timestamp

	parentCommit, err := db.GetCommit(jsonAsset.Data, commitBranch.Parent)
	if err != nil {
		return nil, err
	}

	contentRoot, err := blob.LoadContentTree(
		request.BranchRef.RepoPath,
		request.BranchRef.AssetPath,
		parentCommit.Content,
	)
	if err != nil {
		return nil, err
	}
	lastCommitStat := blob.ContentNodeToDirStat(contentRoot, "") // TODO: do we need root path?

	// a branch the transaction created is what it just wrote, its workspace not presented yet
	workspaceDirStat := lastCommitStat
	var droppedMoved []string
	if !isCreatedNow {
		isSkipped := versionedOnly(request.Opctx, jsonAsset.Data, commitBranch.Dependencies)
		workspaceDirStat, err = fsutil.NewDirStatFromDir(ctx, workspacePath, isSkipped)
		if err != nil {
			return nil, types.NewInternalVitError(
				types.ErrWorkspaceInternal,
				err,
				[]string{"cannot read the workspace of " + request.BranchRef.RelativePath()},
				[]any{"path", workspacePath},
			)
		}
		droppedMoved, err = setMovedApart(ctx, request.Opctx, jsonAsset.Data, contentRoot, lastCommitStat, workspaceDirStat, baseline)
		if err != nil {
			return nil, err
		}
	}

	changes := workspaceDirStat.Diff(lastCommitStat, baseline)
	changes.Dependencies = dependencyChanges(parentCommit.Dependencies, commitBranch.Dependencies)

	return &resolveChangeRecordResult{
		ChangeRecord:          changes,
		PrevCommitContentNode: contentRoot,
		WorkspaceDirStat:      workspaceDirStat,
		Base:                  commitBranch,
		DroppedMoved:          droppedMoved,
	}, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// versionedOnly tells the walk of a branch's workspace what to leave out: its dependencies (sources and
// products, presented as links) and the files its class rules ignore, a folder whose files are all
// ignored not walked at all.
func versionedOnly(opctx *opcontext.OperationContext, asset *types.Asset, dependencies types.AssetDependencies) func(string, bool) bool {
	cfg := classConfigOf(opctx, asset.RepoUID)
	return func(rel string, isDir bool) bool {
		if _, isDependency := dependencies[rel]; isDependency {
			return true
		}
		if cfg == nil {
			return false
		}
		isAllDefaultCopy := len(asset.Classes) == 0 && len(cfg.Classes) == 0
		if isAllDefaultCopy {
			return false
		}
		if isDir {
			return cfg.IsWhollyIgnored(asset.Classes, rel)
		}
		return cfg.IsIgnored(asset.Classes, rel)
	}
}

func sameDiffBase(a, b *types.AssetCommit) bool {
	if a.Parent != b.Parent || !a.Timestamp.Equal(b.Timestamp) || len(a.Dependencies) != len(b.Dependencies) {
		return false
	}
	for name := range a.Dependencies {
		if _, ok := b.Dependencies[name]; !ok {
			return false
		}
	}
	return true
}

// dependencyChanges lists what changed between the dependencies of the last commit and those of the
// branch: a source added, removed, or read at another version or spec; a product added, removed, or
// following another product. The product versions a commit captured are no change: the branch follows
// the product, the commit holds what it captured.
func dependencyChanges(committed, branch types.AssetDependencies) []types.DependencyChange {
	names := map[string]bool{}
	for name := range committed {
		names[name] = true
	}
	for name := range branch {
		names[name] = true
	}
	var changes []types.DependencyChange
	for _, name := range slices.Sorted(maps.Keys(names)) {
		before, after := committed[name], branch[name]
		switch {
		case before == nil:
			changes = append(changes, types.DependencyChange{Name: name, Type: after.Type, Change: types.DependencyChangeAdded, To: readOf(after)})
		case after == nil:
			changes = append(changes, types.DependencyChange{Name: name, Type: before.Type, Change: types.DependencyChangeRemoved, From: readOf(before)})
		case !sameDependency(before, after):
			changes = append(changes, types.DependencyChange{Name: name, Type: after.Type, Change: types.DependencyChangeChanged, From: readOf(before), To: readOf(after)})
		}
	}
	return changes
}

// readOf is what a dependency reads: the version of a source, the product followed.
func readOf(dep *types.AssetDependency) *types.Ref {
	isSource := dep.Type == types.AssetDependencySource
	if isSource && dep.RefResolved != nil {
		return dep.RefResolved
	}
	return dep.RefSpec
}

// sameDependency tells whether two dependencies of the same name read the same: a source the same spec
// at the same version, a product the same product.
func sameDependency(a, b *types.AssetDependency) bool {
	if a.Type != b.Type || (a.RefSpec == nil) != (b.RefSpec == nil) {
		return false
	}
	if a.RefSpec != nil && a.RefSpec.Key() != b.RefSpec.Key() {
		return false
	}
	isSource := a.Type == types.AssetDependencySource
	return !isSource || a.Commit == b.Commit
}

// setMovedApart sets apart the files a class moves: a commit holds the ones its branch has, inheriting
// none, so they leave the last commit's stat (a moved file gone from the branch is no change) and a file
// of the branch that is the very file of the last commit (linked there by the snapshot) leaves the
// workspace's (no change either). Only a file not changed since the branch's baseline can be the last
// commit's: the others are not read again. It returns the last commit's moved files the branch no longer
// has.
func setMovedApart(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	asset *types.Asset,
	lastContent *types.ContentNode,
	lastCommit, workspaceStat *types.DirStat,
	baseline time.Time,
) ([]string, error) {
	isMoved := movedByClasses(opctx, asset.RepoUID, asset.Classes)
	if isMoved == nil {
		return nil, nil
	}
	mount, err := opctx.MountOf(asset)
	if err != nil {
		return nil, err
	}
	blobPaths := blob.ContentBlobPaths(lastContent, blob.Root(mount))
	var dropped, mayBeCommitted []string
	for path := range lastCommit.Data {
		if !isMoved(path) {
			continue
		}
		delete(lastCommit.Data, path)
		onTheBranch, isOnTheBranch := workspaceStat.Data[path]
		if !isOnTheBranch {
			dropped = append(dropped, path)
			continue
		}
		isChangedSince := onTheBranch.MTime.After(baseline)
		if !isChangedSince {
			mayBeCommitted = append(mayBeCommitted, path)
		}
	}
	isCommitted := make([]bool, len(mayBeCommitted))
	if err := fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(mayBeCommitted)), func(i int) error {
		path := mayBeCommitted[i]
		isCommitted[i] = fsutil.IsSameFile(fsutil.PathOS(workspaceStat.RootAbsPath, path), blobPaths[path])
		return nil
	}); err != nil {
		return nil, err
	}
	for i, path := range mayBeCommitted {
		if isCommitted[i] {
			delete(workspaceStat.Data, path)
		}
	}
	slices.Sort(dropped)
	return dropped, nil
}

// movedByClasses tells which files of an asset of the repo repoUID with rules a class moves; nil when none
// can be.
func movedByClasses(opctx *opcontext.OperationContext, repoUID string, rules types.ClassRules) func(string) bool {
	cfg := classConfigOf(opctx, repoUID)
	if cfg == nil {
		return nil
	}
	isAllDefaultCopy := len(rules) == 0 && len(cfg.Classes) == 0
	if isAllDefaultCopy {
		return nil
	}
	return func(path string) bool { return cfg.IsMoved(rules, path) }
}

// ignoredFilesOf walks a branch's workspace for the files its class rules ignore, its dependencies left
// out: what a branch made from it keeps besides the last snapshot. None when the repo has no class.
func ignoredFilesOf(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	asset *types.Asset,
	dependencies types.AssetDependencies,
	workspacePath string,
) (*types.DirStat, error) {
	isIgnored := ignoredByClasses(opctx, asset.RepoUID, asset.Classes)
	if isIgnored == nil {
		return nil, nil
	}
	ignored, err := fsutil.NewDirStatFromDir(ctx, workspacePath, func(rel string, isDir bool) bool {
		if _, isDependency := dependencies[rel]; isDependency {
			return true
		}
		return !isDir && !isIgnored(rel)
	})
	if err != nil {
		return nil, workspace.NewErrUntrackedFile(workspacePath)
	}
	return ignored, nil
}

// ignoredByClasses tells which files of an asset of the repo repoUID with rules a class ignores; nil when
// none can be (the repo has no class and the asset no rule: every file is default, copy).
func ignoredByClasses(opctx *opcontext.OperationContext, repoUID string, rules types.ClassRules) func(string) bool {
	cfg := classConfigOf(opctx, repoUID)
	if cfg == nil {
		return nil
	}
	isAllDefaultCopy := len(rules) == 0 && len(cfg.Classes) == 0
	if isAllDefaultCopy {
		return nil
	}
	return func(path string) bool { return cfg.IsIgnored(rules, path) }
}

// classConfigOf returns the config holding the classes of the repo repoUID, nil when it cannot be read.
func classConfigOf(opctx *opcontext.OperationContext, repoUID string) *config.RepoConfig {
	opctx.RepoRefFor(repoUID)
	return opctx.RefConfigs[repoUID]
}
