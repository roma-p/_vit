package vit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"vit/internal/fsutil"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) Snapshot(ctx context.Context, path string, req types.SnapshotRequest) (*types.StringResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("Snapshot", "path", path, "message", req.Message)
	if err := checkMetaValues(req.Meta); err != nil {
		return nil, err
	}

	presenter, err := workspace.ResolvePresenter(ctx, c.logger)
	if err != nil {
		return nil, err
	}

	var pathCommit string

	err = opcontext.WithOperationContext(ctx, path, func(
		opctx *opcontext.OperationContext,
		path string, // path is internal here.
	) error {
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
		defer dbClient.Close()

		op := &operationCommit{
			Ref:        ref,
			Message:    req.Message,
			Meta:       req.Meta,
			IsSnapshot: true, // explicit `vit snapshot` → a user snapshot
		}

		if err := transaction.Run(
			ctx,
			transaction.Request{
				Opctx:     opctx,
				DBClient:  dbClient,
				Presenter: presenter,
				Operation: op,
				Logger:    c.logger,
				Progress:  c.progress,
				Command:   types.CommandCommit,
				User:      opctx.User,
				RepoPath:  opctx.RepoPath(),
				Timestamp: opctx.TimeStamp,
				Message:   req.Message,
				Ref:       ref, // history subject = the origin
			},
		); err != nil {
			return err
		}

		pathCommit = op.CommitPath
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &types.StringResult{String: pathCommit}, nil
}

type operationCommit struct {
	// input given at init
	Ref            *types.Ref
	Message        string
	Meta           map[string]json.RawMessage // set on the new commit, over its branch's
	IsSnapshot     bool                       // true via Client.Snapshot; false when reused by Tag
	productCommits []*operationCommit
	ProductName    string

	// filled at Prepare
	prepared *resolveChangeRecordResult

	// filled at validate
	changeRecord     *types.ChangeRecord
	contentNode      *types.ContentNode
	workspaceDirStat *types.DirStat

	// filled at DBUpdate — the created commit's ID
	// (reused by operationTag, so exposed)
	NewCommitID string

	// filled at Finish
	CommitPath string
}

func (o *operationCommit) Locks() transaction.Locks {
	refs := []*types.Ref{o.Ref}
	for _, pc := range o.productCommits {
		refs = append(refs, pc.Ref)
	}
	return transaction.Locks{Edited: refs, EditOp: transaction.TransactionBranch}
}

func (o *operationCommit) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	products, err := productEdgesForRef(ctx, opctx, dbClient, o.Ref, false)
	if err != nil {
		return err
	}
	o.productCommits = productCommitOperations(products, o.Message, o.IsSnapshot)
	return o.prepareChanges(ctx, opctx, dbClient)
}

func (o *operationCommit) prepareChanges(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
		Opctx:     opctx,
		BranchRef: o.Ref,
		DBClient:  dbClient,
	})
	if err != nil {
		return err
	}
	o.prepared = r
	for _, pc := range o.productCommits {
		if err := pc.prepareChanges(ctx, opctx, dbClient); err != nil {
			return err
		}
	}
	return nil
}

func (o *operationCommit) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
		Opctx:     opctx,
		BranchRef: o.Ref,
		DBClient:  dbClient,
		Prepared:  o.prepared,
	})
	if err != nil {
		return err
	}

	o.changeRecord = r.ChangeRecord
	o.contentNode = r.PrevCommitContentNode
	o.workspaceDirStat = r.WorkspaceDirStat

	kept := o.productCommits[:0]
	for _, pc := range o.productCommits {
		if err := pc.Validate(ctx, opctx, dbClient); err != nil {
			if isNoChangeToCommit(err) {
				continue
			}
			return err
		}
		kept = append(kept, pc)
	}
	o.productCommits = kept
	originChanged := r.ChangeRecord.HasChange()
	aProductChanged := len(kept) > 0
	if !originChanged && !aProductChanged {
		return newNothingToCommitErr(o.Ref)
	}
	return nil
}

func (o *operationCommit) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	plan := &types.BlobUpdatePlan{}

	for _, pc := range o.productCommits {
		p, err := pc.PlanBlobUpdate(ctx, opctx)
		if err != nil {
			return nil, err
		}
		appendPlan(plan, p)
	}

	self, err := blob.PlanCommitBranch(
		ctx,
		blob.PlanCommitBranchRequest{
			RepoRef:          o.Ref.RepoRef(),
			AssetPath:        o.Ref.AssetPath,
			BranchName:       o.Ref.BranchName,
			User:             opctx.User,
			Message:          o.Message,
			Timestamp:        opctx.TimeStamp,
			ContentNode:      o.contentNode,
			WorkspaceDirStat: o.workspaceDirStat,
			ChangeRecord:     o.changeRecord,
		},
	)
	if err != nil {
		return nil, err
	}
	appendPlan(plan, self)
	return plan, nil
}

func (o *operationCommit) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	// product resolved first so flush first!
	var produced map[string]*types.Ref
	if len(o.productCommits) > 0 {
		produced = make(map[string]*types.Ref, len(o.productCommits))
		for _, pc := range o.productCommits {
			if err := pc.DBUpdate(ctx, opctx, dbClient); err != nil {
				return err
			}
			produced[pc.ProductName] = types.NewRefCommit(
				pc.Ref.RepoRef(), pc.Ref.AssetPath, pc.NewCommitID,
			)
		}
	}

	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.Ref, true)
	if err != nil {
		return err
	}

	o.NewCommitID, err = db.CommitBranch(
		db.CommitBranchRequest{
			Asset:              asset.Data,
			BranchName:         o.Ref.BranchName,
			RootcontentNodeUID: o.contentNode.ContentHash,
			Author:             opctx.User,
			Site:               opctx.RepoRefFor(o.Ref.RepoUID).Site,
			Message:            o.Message,
			TimeStamp:          opctx.TimeStamp,
			IsSnapshot:         o.IsSnapshot,
			ProducedProducts:   produced, // pins product deps' RefResolved
		},
	)
	if err != nil {
		return err
	}
	commitRef := types.NewRefCommit(o.Ref.RepoRef(), o.Ref.AssetPath, o.NewCommitID)
	if err := db.CopyObjectMeta(o.Ref.RepoPath, asset.Data, o.Ref, commitRef); err != nil {
		return err
	}
	if len(o.Meta) == 0 {
		return nil
	}
	return db.SetObjectMeta(o.Ref.RepoPath, asset.Data, commitRef, o.Meta, nil, opctx.TimeStamp.UnixMilli())
}

func (o *operationCommit) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	presentCommits(ctx, opctx, dbClient, logger, p, o.productCommits)
	presentCommits(ctx, opctx, dbClient, logger, p, []*operationCommit{o})
}

// presentCommits updates the dependency graph of each commit in sequence, presents their files side by
// side, then writes their pointers. Products go before their origin, which links to them.
func presentCommits(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
	commits []*operationCommit,
) {
	refs := make([]*types.Ref, len(commits))
	graphs := make([]*types.DepGraph, len(commits))
	for i, c := range commits {
		refs[i], graphs[i] = c.updateDepGraph(ctx, opctx, dbClient, logger)
		fillProviderRepoPaths(opctx, graphs[i])
	}

	paths := make([]string, len(commits))
	_ = fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(commits)), func(i int) error {
		var err error
		paths[i], err = workspace.PresentCommitFiles(ctx, p, workspace.PresentCommitRequest{
			Ref:          refs[i],
			BranchName:   commits[i].Ref.BranchName,
			User:         opctx.User,
			Date:         opctx.TimeStamp,
			Content:      commits[i].contentNode,
			Dependencies: graphs[i],
		})
		if err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
		}
		return nil
	})

	for i, c := range commits {
		if paths[i] == "" {
			continue
		}
		if err := workspace.WritePointer(ctx, opctx.JSONPool, refs[i], paths[i]); err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
			continue
		}
		c.CommitPath = paths[i]
	}
}

func (o *operationCommit) updateDepGraph(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
) (*types.Ref, *types.DepGraph) {
	commitRef := types.NewRefCommit(o.Ref.RepoRef(), o.Ref.AssetPath, o.NewCommitID)
	if err := db.UpdateDepGraphForCommit(ctx, opctx, dbClient, commitRef, o.Ref); err != nil {
		logger.Log(ctx, slog.LevelError, "commit: dep graph update failed", "err", err)
	}
	g, err := db.GetDependencies(ctx, opctx, dbClient, commitRef)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "commit: dep graph read failed", "err", err)
	}
	return commitRef, g
}

func (o *operationCommit) HistorySummary() string {
	if len(o.productCommits) == 0 {
		return ""
	}
	names := make([]string, 0, len(o.productCommits))
	for _, pc := range o.productCommits {
		names = append(names, pc.ProductName)
	}
	return fmt.Sprintf("captured %d product(s): %s", len(o.productCommits), strings.Join(names, ", "))
}

func newNothingToCommitErr(ref *types.Ref) error {
	return types.NewVitError(
		types.ErrNoChangeToCommit,
		[]string{fmt.Sprintf("no change to snapshot at: %s", ref.RelativePath())},
		[]any{"ref", ref},
	)
}

// -- SNAPSHOT CASCADE (products) --------------------------------------------

type originProduct struct {
	name      string
	targetRef *types.Ref // the product target's branch ref — what we capture
}

// productEdgesForRef find products of given ref.
// if ref is branch : returns either branch proeucts or last commit on branch
func productEdgesForRef(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	ref *types.Ref,
	committed bool,
) ([]originProduct, error) {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}

	var deps types.AssetDependencies
	switch ref.RefType {
	case types.RefTypeBranch:
		bc, err := db.GetBranchCommit(asset.Data, ref.BranchName)
		if err != nil {
			return nil, err
		}
		if committed {
			c, err := db.GetCommit(asset.Data, bc.Parent)
			if err != nil {
				return nil, err
			}
			deps = c.Dependencies
		} else {
			deps = bc.Dependencies
		}
	case types.RefTypeCommit:
		c, err := db.GetCommit(asset.Data, ref.CommitID)
		if err != nil {
			return nil, err
		}
		deps = c.Dependencies
	case types.RefTypeTag:
		_, commitID, err := db.ResolveCommitForDependency(asset.Data, ref)
		if err != nil {
			return nil, err
		}
		c, err := db.GetCommit(asset.Data, commitID)
		if err != nil {
			return nil, err
		}
		deps = c.Dependencies
	}
	return collectProductEdges(deps), nil
}

func collectProductEdges(deps types.AssetDependencies) []originProduct {
	out := make([]originProduct, 0, len(deps))
	for name, dep := range deps {
		if dep.Type == types.AssetDependencyProduct {
			out = append(out, originProduct{name: name, targetRef: dep.RefSpec})
		}
	}
	return out
}

func productCommitOperations(products []originProduct, message string, isSnapshot bool) []*operationCommit {
	ops := make([]*operationCommit, 0, len(products))
	for _, p := range products {
		ops = append(ops, &operationCommit{
			Ref:         p.targetRef,
			Message:     message,
			IsSnapshot:  isSnapshot,
			ProductName: p.name,
		})
	}
	return ops
}

func appendPlan(dst, src *types.BlobUpdatePlan) {
	dst.CopyRequests = append(dst.CopyRequests, src.CopyRequests...)
	dst.ContentRoots = append(dst.ContentRoots, src.ContentRoots...)
	dst.Manifests = append(dst.Manifests, src.Manifests...)
}

func isNoChangeToCommit(err error) bool {
	var ve *types.VitError
	if errors.As(err, &ve) {
		return ve.Name == types.ErrNoChangeToCommit
	}
	return false
}

func fillProviderRepoPaths(opctx *opcontext.OperationContext, g *types.DepGraph) {
	if g == nil {
		return
	}
	for i := range g.Edges {
		if p := g.Edges[i].Provider; p != nil && p.RepoPath == "" {
			p.RepoPath = opctx.RepoRefFor(p.RepoUID).Path
		}
	}
}
