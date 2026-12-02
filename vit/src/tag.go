package vit

import (
	"context"
	"encoding/json"
	"log/slog"
	"vit/internal/fsutil"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) Tag(ctx context.Context, path string, req types.TagRequest) (*types.StringResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("Tag", "path", path, "family", req.Family, "message", req.Message)
	if err := checkMetaValues(req.Meta); err != nil {
		return nil, err
	}

	presenter, err := workspace.ResolvePresenter(ctx, c.logger)
	if err != nil {
		return nil, err
	}

	var tagWorkspacePath string

	err = opcontext.WithOperationContext(ctx, path, func(
		opctx *opcontext.OperationContext,
		path string, // path is internal here.
	) error {
		ref, err := workspace.ResolveRefFromPath(ctx, opctx, path)
		if err != nil {
			return err
		}

		// for tag: if no site, defaulting to current.
		if ref.RefType == types.RefTypeTag && ref.Site == "" {
			ref.Site = opctx.Site()
		}

		dbClient, err := db.NewClient(ctx, opctx, c.logger)
		if err != nil {
			return err
		}
		defer dbClient.Close()

		op := &operationTag{
			InputRef:  ref,
			TagFamily: req.Family,
			Message:   req.Message,
			Meta:      req.Meta,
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
				Command:   types.CommandTag,
				User:      opctx.User,
				RepoPath:  opctx.RepoPath(),
				Timestamp: opctx.TimeStamp,
				Message:   req.Message,
				Ref:       ref,
			},
		); err != nil {
			return err
		}

		tagWorkspacePath = op.TagWorkspacePath

		return nil
	})
	if err != nil {
		return nil, err
	}

	// TODO: presenting path
	return &types.StringResult{String: tagWorkspacePath}, nil
}

type operationTag struct {
	// input given at init
	// TODO: add the possibility of TagName
	InputRef       *types.Ref // object to tag.
	TagFamily      string
	Message        string
	Meta           map[string]json.RawMessage
	productTargets []originProduct

	// filled at validate
	doCommit     bool             // if the ref is a branch with non commit changes, will commit branch
	oc           *operationCommit // the commit operation used to tag the branch refed used.
	targetCommit string           // a tag always point to a commit in the end. Resolved commit UID.
	targetSite   string

	// filled at DBUpdate
	contentNode *types.ContentNode // the content node used to present the tag.
	outputRef   *types.Ref         // ref to the tag object that will eventually be created.
	productTags []taggedProduct    // the product tags mirrored from this one (for Finish).

	// filled at Finish
	TagWorkspacePath string
}

type taggedProduct struct {
	name        string
	outputRef   *types.Ref
	refSpec     *types.Ref
	commit      string
	contentNode *types.ContentNode
}

func (o *operationTag) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	var err error
	o.productTargets, err = productEdgesForRef(ctx, opctx, dbClient, o.InputRef, false)
	if err != nil {
		return err
	}
	if o.InputRef.RefType != types.RefTypeBranch {
		return nil
	}
	o.oc = o.newCommitOperation()
	return o.oc.prepareChanges(ctx, opctx, dbClient)
}

func (o *operationTag) Locks() transaction.Locks {
	refs := []*types.Ref{o.InputRef}
	for _, p := range o.productTargets {
		refs = append(refs, p.targetRef)
	}
	op := transaction.TransactionTag
	if o.InputRef.RefType == types.RefTypeBranch {
		op = transaction.TransactionBranch
	}
	return transaction.Locks{Edited: refs, EditOp: op}
}

func (o *operationTag) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	if o.TagFamily == "" {
		return types.NewVitError(
			types.ErrInvalidInut,
			[]string{"a tag family name is required"},
			[]any{"ref", o.InputRef.RelativePath()},
		)
	}

	o.targetSite = opctx.RepoRefFor(o.InputRef.RepoUID).Site

	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.InputRef, false)
	if err != nil {
		return err
	}
	switch o.InputRef.RefType {
	case types.RefTypeCommit:
		if _, err := db.GetCommit(asset.Data, o.InputRef.CommitID); err != nil {
			return err
		}
		o.targetCommit = o.InputRef.CommitID

	case types.RefTypeBranch:
		if o.oc == nil {
			o.oc = o.newCommitOperation()
		}
		err := o.oc.Validate(ctx, opctx, dbClient)
		if types.IsErrCode(err, types.ErrNoChangeToCommit) {
			branchCommit, err := db.GetBranchCommit(asset.Data, o.InputRef.BranchName)
			if err != nil {
				return err
			}
			o.targetCommit = branchCommit.Parent
		} else if err != nil {
			return err
		} else {
			o.doCommit = true
			o.targetCommit = ""
			return nil
		}

	case types.RefTypeTag:
		tag, _, err := db.GetTag(asset.Data, o.InputRef)
		if err != nil {
			return err
		}
		o.targetCommit = tag.Commit

	default:
		panic("unreachable")
	}

	return db.CheckCommitNotAlreadyOnTagFamily(
		asset.Data, o.targetCommit, o.TagFamily, o.targetSite,
	)
}

func (o *operationTag) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	// TODO: if "heavy" commit: do a copy here!
	if o.doCommit {
		return o.oc.PlanBlobUpdate(ctx, opctx)
	}
	return &types.BlobUpdatePlan{}, nil
}

func (o *operationTag) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.InputRef, true)
	if err != nil {
		return err
	}

	if o.doCommit {
		if err := o.oc.DBUpdate(ctx, opctx, dbClient); err != nil {
			return err
		}
		o.targetCommit = o.oc.NewCommitID
	}

	commit, err := db.GetCommit(asset.Data, o.targetCommit)
	if err != nil {
		return err
	}

	if err := o.tagProducts(ctx, opctx, dbClient, commit); err != nil {
		return err
	}

	tagName, err := db.TagObject(db.TagObjectRequest{
		Asset:        asset.Data,
		Author:       opctx.User,
		Message:      o.Message,
		TimeStamp:    opctx.TimeStamp,
		TagFamily:    o.TagFamily,
		TargetCommit: o.targetCommit,
		SiteUID:      o.targetSite,
		Dependencies: o.originTagProductDeps(),
	})
	if err != nil {
		return err
	}
	o.contentNode, err = blob.LoadContentTree(o.InputRef.RepoPath, o.InputRef.AssetPath, commit.Content)
	if err != nil {
		return err
	}
	o.outputRef = types.NewRefTag(
		o.InputRef.RepoRef(), o.InputRef.AssetPath, o.TagFamily, tagName, o.targetSite,
	)
	if len(o.Meta) == 0 {
		return nil
	}
	return db.SetObjectMeta(o.InputRef.RepoPath, asset.Data, o.outputRef, o.Meta, nil, opctx.TimeStamp.UnixMilli())
}

func (o *operationTag) originTagProductDeps() types.AssetDependencies {
	if len(o.productTags) == 0 {
		return nil
	}
	deps := make(types.AssetDependencies, len(o.productTags))
	for _, pt := range o.productTags {
		deps[pt.name] = &types.AssetDependency{
			Type:        types.AssetDependencyProduct,
			RefSpec:     pt.refSpec,
			RefResolved: pt.outputRef,
			Commit:      pt.commit,
		}
	}
	return deps
}

func (o *operationTag) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	if o.doCommit {
		o.oc.Finish(ctx, opctx, dbClient, logger, p)
	}

	var refs []*types.Ref
	var contents []*types.ContentNode
	for _, pt := range o.productTags {
		refs = append(refs, pt.outputRef)
		contents = append(contents, pt.contentNode)
	}
	presentTags(ctx, opctx, dbClient, logger, p, refs, contents)
	o.TagWorkspacePath = presentTags(
		ctx, opctx, dbClient, logger, p, []*types.Ref{o.outputRef}, []*types.ContentNode{o.contentNode},
	)[0]
}

func (o *operationTag) tagProducts(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	originCommit *types.AssetCommit,
) error {
	for name, dep := range originCommit.Dependencies {
		if dep.Type != types.AssetDependencyProduct || dep.RefResolved == nil {
			continue
		}
		prodRef := dep.RefResolved
		prodSite := opctx.RepoRefFor(prodRef.RepoUID).Site

		prodAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, prodRef, true)
		if err != nil {
			return err
		}
		// already on this family for this site → skip (no double-tag).
		if err := db.CheckCommitNotAlreadyOnTagFamily(
			prodAsset.Data, prodRef.CommitID, o.TagFamily, prodSite,
		); err != nil {
			continue
		}

		tagName, err := db.TagObject(db.TagObjectRequest{
			Asset:        prodAsset.Data,
			Author:       opctx.User,
			Message:      o.Message,
			TimeStamp:    opctx.TimeStamp,
			TagFamily:    o.TagFamily,
			TargetCommit: prodRef.CommitID,
			SiteUID:      prodSite,
		})
		if err != nil {
			return err
		}
		prodCommit, err := db.GetCommit(prodAsset.Data, prodRef.CommitID)
		if err != nil {
			return err
		}
		content, err := blob.LoadContentTree(prodRef.RepoPath, prodRef.AssetPath, prodCommit.Content)
		if err != nil {
			return err
		}
		o.productTags = append(o.productTags, taggedProduct{
			name: name,
			outputRef: types.NewRefTag(
				prodRef.RepoRef(), prodRef.AssetPath, o.TagFamily, tagName, prodSite,
			),
			refSpec:     dep.RefSpec,
			commit:      prodRef.CommitID,
			contentNode: content,
		})
	}
	return nil
}

func (o *operationTag) newCommitOperation() *operationCommit {
	return &operationCommit{
		Ref:            o.InputRef,
		Message:        o.Message,
		productCommits: productCommitOperations(o.productTargets, o.Message, false),
	}
}

func presentTags(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
	refs []*types.Ref,
	contents []*types.ContentNode,
) []string {
	graphs := make([]*types.DepGraph, len(refs))
	for i, ref := range refs {
		if err := db.UpdateDepGraphForTag(ctx, opctx, dbClient, ref); err != nil {
			logger.Log(ctx, slog.LevelError, "tag: dep graph update failed", "err", err)
		}
		g, err := db.GetDependencies(ctx, opctx, dbClient, ref)
		if err != nil {
			logger.Log(ctx, slog.LevelError, "tag: dep graph read failed", "err", err)
		}
		fillProviderRepoPaths(opctx, g)
		graphs[i] = g
	}

	paths := make([]string, len(refs))
	_ = fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(refs)), func(i int) error {
		var err error
		paths[i], err = workspace.PresentTagFiles(ctx, p, workspace.PresentTagRequest{
			Ref:          refs[i],
			Content:      contents[i],
			Dependencies: graphs[i],
		})
		if err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
		}
		return nil
	})

	for i, ref := range refs {
		if paths[i] == "" {
			continue
		}
		if err := workspace.WritePointer(ctx, opctx.JSONPool, ref, paths[i]); err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
			paths[i] = ""
		}
	}
	return paths
}
