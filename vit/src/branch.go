package vit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Branch creates one new branch per name, all rooted at the object referenced by
// path (a clean branch, a commit, a tag). Branching from a DIRTY branch is not
// allowed. New branch files are presented with inherited dependencies. Returns one
// workspace path per created branch, in the order of req.Names.
func (c *Client) Branch(
	ctx context.Context,
	path string,
	req types.BranchRequest,
) (*types.StringListResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("Branch", "path", path, "names", req.Names)
	if err := checkMetaValues(req.Meta); err != nil {
		return nil, err
	}

	var branchWorkspacePaths []string
	err := c.withOperation(ctx, path, func(
		opctx *opcontext.OperationContext,
		path string, // internal here
	) error {
		ref, err := workspace.ResolveRefFromPath(ctx, opctx, path)
		if err != nil {
			return err
		}

		op := &operationBranch{InputRef: ref, BranchNames: req.Names, Meta: req.Meta}

		if err := c.runTransaction(
			ctx,
			transaction.Request{
				Opctx:      opctx,
				Operations: []transaction.Operation{op},
			},
		); err != nil {
			return err
		}

		branchWorkspacePaths = op.BranchWorkspacePaths
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &types.StringListResult{StringList: branchWorkspacePaths}, nil
}

type operationBranch struct {
	// input
	InputRef       *types.Ref
	BranchNames    []string
	Meta           map[string]json.RawMessage
	productTargets []originProduct
	empty          bool

	// filled at Prepare
	prepared        *resolveChangeRecordResult
	preparedContent *types.ContentNode
	keptFiles       *types.DirStat // the files the source branch's classes ignore, copied to every new branch

	// filled at Validate
	mount           types.Mount
	isMoved         func(path string) bool // the files a class moves, left out of every new branch
	targetCommit    string                 // the commit every new branch roots at
	contentNode     *types.ContentNode     // its content
	productBranches []*operationBranch

	// filled at PlanBlobUpdate (empty branches only): the empty content hash.
	emptyContentHash string

	// filled at DBUpdate, one per BranchNames entry
	outputRefs []*types.Ref

	// filled at Finish, one per successfully presented branch
	BranchWorkspacePaths []string
}

func (o *operationBranch) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	if o.empty {
		return nil
	}
	var err error
	o.productTargets, err = productEdgesForRef(ctx, opctx, o.InputRef)
	if err != nil {
		return err
	}
	if o.InputRef.RefType == types.RefTypeBranch {
		r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
			Opctx:     opctx,
			BranchRef: o.InputRef,
		})
		if err != nil {
			return err
		}
		o.prepared = r
		o.preparedContent = r.PrevCommitContentNode
		asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.InputRef, false)
		if err != nil {
			return err
		}
		o.keptFiles, err = ignoredFilesOf(ctx, opctx, asset.Data, r.Base.Dependencies, r.WorkspaceDirStat.RootAbsPath)
		return err
	}
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.InputRef, false)
	if err != nil {
		return err
	}
	_, target, err := db.ResolveCommitForDependency(asset.Data, o.InputRef)
	if err != nil {
		return err
	}
	commit, err := db.GetCommit(asset.Data, target)
	if err != nil {
		return err
	}
	o.preparedContent, err = blob.LoadContentTree(o.InputRef.RepoPath, o.InputRef.AssetPath, commit.Content)
	return err
}

func (o *operationBranch) Effects() []transaction.Effect {
	effects := []transaction.Effect{{Kind: transaction.EffectEditBranch, Ref: o.InputRef}}
	for _, p := range o.productTargets {
		effects = append(effects, transaction.Effect{Kind: transaction.EffectEditBranch, Ref: p.targetRef})
	}
	for _, name := range o.BranchNames {
		effects = append(effects, transaction.Effect{Kind: transaction.EffectCreateBranch, Ref: types.NewRefBranch(o.InputRef.RepoRef(), o.InputRef.AssetPath, name)})
	}
	return effects
}

func (o *operationBranch) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.InputRef, false)
	if err != nil {
		return err
	}

	o.mount, err = opctx.MountOf(asset.Data)
	if err != nil {
		return err
	}
	o.isMoved = movedByClasses(opctx, o.InputRef.RepoUID, asset.Data.Classes)

	o.BranchNames, err = checkNewBranchNames(asset.Data.Branches, o.InputRef.AssetPath, o.BranchNames)
	if err != nil {
		return err
	}
	if len(o.BranchNames) == 0 {
		return types.NewVitError(
			types.ErrInvalidInut,
			[]string{"at least one branch name is required"},
			[]any{"ref", o.InputRef.RelativePath()},
		)
	}

	switch o.InputRef.RefType {
	case types.RefTypeBranch:
		r, cErr := resolveChangeRecord(ctx, resolveChangeRecordRequest{
			Opctx:     opctx,
			BranchRef: o.InputRef,
			Prepared:  o.prepared,
		})
		if cErr != nil {
			return cErr
		}
		if r.ChangeRecord.HasFileChange() {
			return newErrBranchDirty(o.InputRef, r.ChangeRecord.Files)
		}
		bc, bErr := db.GetBranchCommit(asset.Data, o.InputRef.BranchName)
		if bErr != nil {
			return bErr
		}
		o.targetCommit = bc.Parent

	case types.RefTypeCommit, types.RefTypeTag:
		_, o.targetCommit, err = db.ResolveCommitForDependency(asset.Data, o.InputRef)
		if err != nil {
			return err
		}

	default:
		panic("unreachable: ref type is branch, commit or tag")
	}

	commit, err := db.GetCommit(asset.Data, o.targetCommit)
	if err != nil {
		return err
	}
	if !o.empty {
		o.contentNode, err = o.loadContent(commit.Content)
		if err != nil {
			return err
		}
	}

	// prepare creating, on every product, the branches it does not have yet.
	for _, pt := range o.productTargets {
		tAsset, err := db.GetJSONAssetFromRef(ctx, opctx, pt.targetRef, false)
		if err != nil {
			return err
		}
		var missing []string
		for _, name := range o.BranchNames {
			if _, exists := tAsset.Data.Branches[name]; !exists {
				missing = append(missing, name)
			}
		}
		if len(missing) == 0 {
			continue
		}
		tBase, err := db.GetBranchCommit(tAsset.Data, pt.targetRef.BranchName)
		if err != nil {
			return err
		}
		sub := &operationBranch{
			InputRef: types.NewRefCommit(
				pt.targetRef.RepoRef(), pt.targetRef.AssetPath, tBase.Parent,
			),
			BranchNames: missing,
			empty:       true,
		}
		if err := sub.Validate(ctx, opctx); err != nil {
			return err
		}
		o.productBranches = append(o.productBranches, sub)
		// TODO: what happen if the branch is dirty? should be allow "product add"
		// meaning if we commit origin, product would be committing with artefacts
		// that were not producted by origin.
	}
	return nil
}

func (o *operationBranch) loadContent(hash string) (*types.ContentNode, error) {
	if o.preparedContent != nil && o.preparedContent.ContentHash == hash {
		return o.preparedContent, nil
	}
	return blob.LoadContentTree(o.InputRef.RepoPath, o.InputRef.AssetPath, hash)
}

func (o *operationBranch) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	plan := &types.BlobUpdatePlan{}

	for _, sub := range o.productBranches {
		p, err := sub.PlanBlobUpdate(ctx, opctx)
		if err != nil {
			return nil, err
		}
		appendPlan(plan, p)
	}

	for _, name := range o.BranchNames {
		if o.empty {
			self, node, err := blob.PlanEmptyBranch(o.InputRef.RepoPath, blob.Root(o.mount), o.InputRef.AssetPath, name)
			if err != nil {
				return nil, err
			}
			o.contentNode = node
			o.emptyContentHash = node.ContentHash
			appendPlan(plan, self)
			continue
		}

		self, err := blob.PlanBranchFromContentNode(
			blob.Root(o.mount), o.InputRef.AssetPath, name, o.contentNode, o.keptFiles, o.isMoved,
		)
		if err != nil {
			return nil, err
		}
		appendPlan(plan, self)
	}
	return plan, nil
}

func (o *operationBranch) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	// product sub-branches first, then self.
	for _, sub := range o.productBranches {
		if err := sub.DBUpdate(ctx, opctx); err != nil {
			return err
		}
	}

	asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.InputRef, true)
	if err != nil {
		return err
	}
	commit, err := db.GetCommit(asset.Data, o.targetCommit)
	if err != nil {
		return err
	}

	content := commit.Content
	if o.empty {
		content = o.emptyContentHash
	}

	baseline := fsutil.ServerNow(fsutil.PathOS(o.InputRef.RepoPath, ".vit"))
	for _, name := range o.BranchNames {
		if err := db.AddBranch(
			asset.Data, o.targetCommit, name, opctx.User, content, baseline,
		); err != nil {
			return err
		}

		if o.InputRef.RefType == types.RefTypeBranch {
			if err := db.CopyBranchDependencies(db.CopyBranchDependenciesRequest{
				Asset: asset.Data,
				From:  o.InputRef.BranchName,
				To:    name,
			}); err != nil {
				return err
			}
		}

		if err := db.MirrorProductsOnBranch(db.MirrorProductsOnBranchRequest{
			Asset:      asset.Data,
			BranchName: name,
			Products:   o.productAssets(),
		}); err != nil {
			return err
		}

		branchRef := types.NewRefBranch(o.InputRef.RepoRef(), o.InputRef.AssetPath, name)
		if err := db.CopyObjectMeta(opctx, o.InputRef.RepoPath, asset.Data, o.InputRef, branchRef); err != nil {
			return err
		}
		if len(o.Meta) > 0 {
			if err := db.SetObjectMeta(opctx, o.InputRef.RepoPath, asset.Data, branchRef, o.Meta, nil); err != nil {
				return err
			}
		}
		o.outputRefs = append(o.outputRefs, branchRef)
	}
	return nil
}

func (o *operationBranch) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	for _, sub := range o.productBranches {
		sub.Finish(ctx, opctx, logger, p)
	}

	// best-effort per branch: one failed presentation does not skip the others.
	for _, outputRef := range o.outputRefs {
		if ws, ok := o.finishBranch(ctx, opctx, logger, p, outputRef); ok {
			o.BranchWorkspacePaths = append(o.BranchWorkspacePaths, ws)
		}
	}
}

func (o *operationBranch) finishBranch(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
	outputRef *types.Ref,
) (string, bool) {
	name := outputRef.BranchName

	blobPathBranch, err := blob.BranchContentPath(blob.Root(o.mount), o.InputRef.AssetPath, name)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "branch: blob path failed", "branch", name, "err", err)
		return "", false
	}

	ws, err := workspace.PresentBranch(
		ctx, opctx.JSONPool, o.InputRef.RepoPath, o.mount, blobPathBranch, p, outputRef,
	)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "branch: workspace present failed", "branch", name, "err", err)
		return "", false
	}

	// Present the branch's inherited sources (deep-copied from the root commit).
	g, err := db.GetDependencies(ctx, opctx, outputRef)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "branch: dep graph read failed", "branch", name, "err", err)
		return ws, true
	}
	if len(g.Edges) > 0 {
		if err := workspace.PresentSources(ctx, opctx, g, outputRef, p); err != nil {
			logger.Log(ctx, slog.LevelError, "branch: present sources failed", "branch", name, "err", err)
		}
	}

	for _, pt := range o.productTargets {
		targetBranch := types.NewRefBranch(pt.targetRef.RepoRef(), pt.targetRef.AssetPath, name)
		if err := workspace.PresentProduct(
			ctx, opctx, outputRef, pt.name, targetBranch, p,
		); err != nil {
			logger.Log(ctx, slog.LevelError, "branch: present product failed", "branch", name, "err", err)
		}
	}
	return ws, true
}

func checkNewBranchNames(
	existing map[string]*types.AssetCommit,
	assetPath string,
	names []string,
) ([]string, error) {
	seen := make(map[string]bool, len(names))
	var unique, taken []string
	for _, name := range names {
		if name == "" {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		unique = append(unique, name)
		if _, ok := existing[name]; ok {
			taken = append(taken, name)
		}
	}
	if len(taken) > 0 {
		return nil, types.NewVitError(
			types.ErrAssetObjectAlreadyExists,
			[]string{"branches already exist on this asset: " + strings.Join(taken, ", ")},
			[]any{"asset", assetPath, "branches", taken},
		)
	}
	return unique, nil
}

func (o *operationBranch) productAssets() map[string]*types.Ref {
	products := make(map[string]*types.Ref, len(o.productTargets))
	for _, pt := range o.productTargets {
		products[pt.name] = pt.targetRef
	}
	return products
}

// newErrBranchDirty refuses a branch whose files changed since its last snapshot, naming the first of
// them.
func newErrBranchDirty(ref *types.Ref, files []types.FileChange) error {
	shown := make([]string, 0, min(len(files), branchDirtyFilesShown))
	for _, f := range files[:min(len(files), branchDirtyFilesShown)] {
		shown = append(shown, string(f.Type)+" "+f.Path)
	}
	more := ""
	if len(files) > len(shown) {
		more = fmt.Sprintf(", and %d more", len(files)-len(shown))
	}
	return types.NewVitError(
		types.ErrBranchDirty,
		[]string{fmt.Sprintf("branch '%s' has %d changed file(s): %s%s — snapshot it first, then branch",
			ref.BranchName, len(files), strings.Join(shown, ", "), more)},
		[]any{"branch", ref.RelativePath(), "changed_files", len(files), "files", shown},
	)
}

// branchDirtyFilesShown is how many changed files a BranchDirty error names.
const branchDirtyFilesShown = 10

func (o *operationBranch) Command() types.VitCommand { return types.CommandBranch }

func (o *operationBranch) History() transaction.History {
	return transaction.History{Ref: o.InputRef}
}
