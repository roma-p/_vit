package vit

import (
	"context"
	"maps"
	"slices"

	"vit/internal/blob"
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

		dbClient, err := db.NewClient(ctx, opctx, c.logger)
		if err != nil {
			return err
		}

		r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
			Opctx:     opctx,
			BranchRef: ref,
			DBClient:  dbClient,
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
	DBClient  *db.Client
	Prepared  *resolveChangeRecordResult
}

type resolveChangeRecordResult struct {
	ChangeRecord          *types.ChangeRecord
	PrevCommitContentNode *types.ContentNode
	WorkspaceDirStat      *types.DirStat
	Base                  *types.AssetCommit
}

func resolveChangeRecord(
	ctx context.Context,
	request resolveChangeRecordRequest,
) (*resolveChangeRecordResult, error) {
	rel, ok, err := workspace.ResolveWorkspacePathFromRef(request.BranchRef.RepoPath, request.BranchRef)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, workspace.NewErrUntrackedFile(request.BranchRef.RelativePath())
	}
	workspacePath := fsutil.PathOS(request.BranchRef.RepoPath, rel)

	jsonAsset, err := request.DBClient.GetJSONAssetFromRef(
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

	// excluding sources from status evaluation.
	// TODO: exclude results as some point!
	sourcePaths := make([]string, 0, len(commitBranch.Dependencies))
	for name := range commitBranch.Dependencies {
		sourcePaths = append(sourcePaths, name)
	}
	workspaceDirStat, err := fsutil.NewDirStatFromDir(ctx, workspacePath, sourcePaths...)
	if err != nil {
		return nil, workspace.NewErrUntrackedFile(request.BranchRef.RelativePath())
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

	changes := workspaceDirStat.Diff(lastCommitStat, baseline)
	changes.Dependencies = dependencyChanges(parentCommit.Dependencies, commitBranch.Dependencies)

	return &resolveChangeRecordResult{
		ChangeRecord:          changes,
		PrevCommitContentNode: contentRoot,
		WorkspaceDirStat:      workspaceDirStat,
		Base:                  commitBranch,
	}, nil
}

// -- FILE LOCAL -------------------------------------------------------------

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
