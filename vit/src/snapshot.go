package vit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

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

	var pathCommit string

	err := c.withOperation(ctx, path, func(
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

		op := &operationCommit{
			Ref:        ref,
			Message:    req.Message,
			Meta:       req.Meta,
			IsSnapshot: true, // explicit `vit snapshot` → a user snapshot
		}

		if err := c.runTransaction(
			ctx,
			transaction.Request{
				Opctx:      opctx,
				Operations: []transaction.Operation{op},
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
	mount            types.Mount
	classes          types.ClassRules
	changeRecord     *types.ChangeRecord
	contentNode      *types.ContentNode
	workspaceDirStat *types.DirStat

	// filled at DBUpdate — the created commit's ID
	// (reused by operationTag, so exposed)
	NewCommitID string

	// filled at Finish
	CommitPath string
}

func (o *operationCommit) Effects() []transaction.Effect {
	effects := []transaction.Effect{{Kind: transaction.EffectEditBranch, Ref: o.Ref}}
	for _, pc := range o.productCommits {
		effects = append(effects, transaction.Effect{Kind: transaction.EffectEditBranch, Ref: pc.Ref})
	}
	return effects
}

func (o *operationCommit) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	products, err := productEdgesForRef(ctx, opctx, o.Ref)
	if err != nil {
		return err
	}
	o.productCommits = productCommitOperations(products, o.Message, o.IsSnapshot)
	return o.prepareChanges(ctx, opctx)
}

func (o *operationCommit) prepareChanges(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	isPlanned, err := isOnlyAnnounced(ctx, opctx, o.Ref)
	if err != nil || isPlanned {
		return err
	}
	r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
		Opctx:     opctx,
		BranchRef: o.Ref,
	})
	if err != nil {
		return err
	}
	o.prepared = r
	for _, pc := range o.productCommits {
		if err := pc.prepareChanges(ctx, opctx); err != nil {
			return err
		}
	}
	return nil
}

func (o *operationCommit) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	r, err := resolveChangeRecord(ctx, resolveChangeRecordRequest{
		Opctx:     opctx,
		BranchRef: o.Ref,
		Prepared:  o.prepared,
	})
	if err != nil {
		return err
	}

	asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.Ref, false)
	if err != nil {
		return err
	}
	o.mount, err = opctx.MountOf(asset.Data)
	if err != nil {
		return err
	}
	o.classes = asset.Data.Classes

	o.changeRecord = withDroppedMoved(r.ChangeRecord, r.DroppedMoved)
	o.contentNode = r.PrevCommitContentNode
	o.workspaceDirStat = r.WorkspaceDirStat

	kept := o.productCommits[:0]
	for _, pc := range o.productCommits {
		if err := pc.Validate(ctx, opctx); err != nil {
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
			BlobRoot:         blob.Root(o.mount),
			AssetPath:        o.Ref.AssetPath,
			BranchName:       o.Ref.BranchName,
			User:             opctx.User,
			Message:          o.Message,
			Timestamp:        opctx.TimeStamp,
			IsMoved:          movedByClasses(opctx, o.Ref.RepoUID, o.classes),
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
) error {
	// product resolved first so flush first!
	var produced map[string]*types.Ref
	if len(o.productCommits) > 0 {
		produced = make(map[string]*types.Ref, len(o.productCommits))
		for _, pc := range o.productCommits {
			if err := pc.DBUpdate(ctx, opctx); err != nil {
				return err
			}
			produced[pc.ProductName] = types.NewRefCommit(
				pc.Ref.RepoRef(), pc.Ref.AssetPath, pc.NewCommitID,
			)
		}
	}

	asset, err := db.GetJSONAssetFromRef(ctx, opctx, o.Ref, true)
	if err != nil {
		return err
	}

	subassets, err := blob.DetectSubassets(asset.Data.Subassets, blob.ContentFilePaths(o.contentNode))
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
			Subassets:          subassets,
		},
	)
	if err != nil {
		return err
	}
	commitRef := types.NewRefCommit(o.Ref.RepoRef(), o.Ref.AssetPath, o.NewCommitID)
	if err := db.CopyObjectMeta(opctx, o.Ref.RepoPath, asset.Data, o.Ref, commitRef); err != nil {
		return err
	}
	if len(o.Meta) == 0 {
		return nil
	}
	return db.SetObjectMeta(opctx, o.Ref.RepoPath, asset.Data, commitRef, o.Meta, nil)
}

func (o *operationCommit) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	var products []*presentation
	for _, pc := range o.productCommits {
		products = append(products, commitPresentation(ctx, opctx, logger, pc))
	}
	presentAll(ctx, opctx, logger, p, products)
	for i, pc := range o.productCommits {
		pc.CommitPath = products[i].workspace
	}

	origin := commitPresentation(ctx, opctx, logger, o)
	presentAll(ctx, opctx, logger, p, []*presentation{origin})
	o.CommitPath = origin.workspace
}

// dependencyGraph returns the new commit and its dependency graph, kept in the cache by this first read.
func (o *operationCommit) dependencyGraph(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
) (*types.Ref, *types.DepGraph) {
	commitRef := types.NewRefCommit(o.Ref.RepoRef(), o.Ref.AssetPath, o.NewCommitID)
	g, err := db.GetDependencies(ctx, opctx, commitRef)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "commit: dep graph read failed", "err", err)
	}
	return commitRef, g
}

func (o *operationCommit) historySummary() string {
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

// productEdgesForRef finds the products of ref's object: for a branch, those of its head, and those
// operations before it in a plan give it.
func productEdgesForRef(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) ([]originProduct, error) {
	isPlanned, err := isOnlyAnnounced(ctx, opctx, ref)
	if err != nil {
		return nil, err
	}
	if isPlanned {
		return announcedProducts(opctx, ref), nil
	}
	inDB, err := productEdgesInDB(ctx, opctx, ref)
	if err != nil {
		return nil, err
	}
	return append(inDB, announcedProducts(opctx, ref)...), nil
}

// productEdgesInDB finds the products ref's object has in the db: for a branch, those of its head.
func productEdgesInDB(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) ([]originProduct, error) {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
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
		deps = bc.Dependencies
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

// withDroppedMoved is the change record of a commit: the branch's changes, and the moved files of the last
// commit the branch no longer has, removed (a commit inherits no moved file).
func withDroppedMoved(changes *types.ChangeRecord, dropped []string) *types.ChangeRecord {
	if len(dropped) == 0 {
		return changes
	}
	record := &types.ChangeRecord{Files: slices.Clone(changes.Files), Dependencies: changes.Dependencies}
	for _, path := range dropped {
		record.AddChange(path, types.FileChangeRemoved, 0)
	}
	return record
}

func (o *operationCommit) Command() types.VitCommand { return types.CommandCommit }

func (o *operationCommit) History() transaction.History {
	return transaction.History{Ref: o.Ref, Message: o.Message, Details: o.historySummary()}
}
