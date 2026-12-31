package vit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"time"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) Add(
	ctx context.Context,
	assetPath string,
	req types.AddRequest,
) (*types.StringResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info(
		"AddAsset",
		"assetPath", assetPath,
		"src", req.Src,
		"attrs", req.Attrs,
		"branches", req.Branches,
	)
	if err := checkMetaValues(req.Meta); err != nil {
		return nil, err
	}

	assetPath = fsutil.PathOS(assetPath)

	src := req.Src
	if src != "" {
		var err error
		if src, err = resolveUserPath(ctx, src); err != nil {
			return nil, err
		}
		_, err = os.Stat(src)
		if err != nil {
			return nil, newSourceNotFoundErr(assetPath, src)
		}
	}

	var pathbranch string

	err := c.withOperation(ctx, assetPath, func(
		opctx *opcontext.OperationContext,
		assetPath string, // assetPath is internal here.
	) error {
		assetPath = fsutil.PathInternal(assetPath)

		op := newOperationAdd(opctx.Repo(), assetPath, src, req.Attrs, req.Branches)
		op.Meta = req.Meta
		op.Message = req.Message
		op.Mount = req.Mount
		op.Classes = req.Classes
		op.Subassets = req.Subassets

		if err := c.runTransaction(
			ctx,
			transaction.Request{
				Opctx:      opctx,
				Operations: []transaction.Operation{op},
			},
		); err != nil {
			return err
		}

		pathbranch = op.WorkspaceBranchPath
		return nil
	})

	if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		err = types.NewCancelledError(err)
	}

	return &types.StringResult{String: pathbranch}, err
}

type operationAdd struct {
	// filled at init.
	// TODO: RepoPath  string
	RepoRef   *types.RepoRef
	AssetPath string
	Src       string
	Attrs     map[string]string
	Branches  []string
	Message   string // of the first commit
	Meta      map[string]json.RawMessage
	Mount     string              // name of the mount the asset is created on, none for master
	Classes   types.ClassRules    // the rules giving its files their class
	Subassets types.SubassetRules // the rules naming the parts of its content

	// filled at Validate
	closestPathFound string
	mount            types.Mount

	// filled at PlanBlobUpdate
	blobPathBranch    string
	contentNode       *types.ContentNode
	baselineTimeStamp time.Time

	// filled at DBUpdate
	firstCommitID string
	nodeID        string

	// filled at Finish
	WorkspaceBranchPath string
}

func newOperationAdd(repoRef *types.RepoRef, assetPath, src string, attrs map[string]string, branches []string) *operationAdd {
	return &operationAdd{
		RepoRef:   repoRef,
		AssetPath: assetPath,
		Src:       src,
		Attrs:     attrs,
		Branches:  branches,
	}
}

func (o *operationAdd) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	asset := types.NewRefEmpty(o.RepoRef.Path, o.AssetPath)
	if opctx.IsAnnouncedAsset(asset) {
		return newErrCreatedTwice(asset)
	}
	return nil
}

func (o *operationAdd) Effects() []transaction.Effect {
	effects := []transaction.Effect{{Kind: transaction.EffectCreateAsset, Ref: types.NewRefEmpty(o.RepoRef.Path, o.AssetPath)}}
	for _, name := range append([]string{types.DefaultBranchName}, o.Branches...) {
		effects = append(effects, transaction.Effect{Kind: transaction.EffectCreateBranch, Ref: types.NewRefBranch(o.RepoRef, o.AssetPath, name)})
	}
	return effects
}

func (o *operationAdd) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	for k := range o.Attrs {
		if err := types.CheckAttrKey(k); err != nil {
			return err
		}
	}
	var err error
	o.Branches, err = checkNewBranchNames(nil, o.AssetPath, o.Branches)
	if err != nil {
		return err
	}
	o.Branches = slices.DeleteFunc(o.Branches, func(name string) bool {
		return name == types.DefaultBranchName
	})

	o.mount, err = mountToCreateOn(opctx, o.RepoRef.UID, o.Mount)
	if err != nil {
		return err
	}
	if err := opctx.RefConfigs[o.RepoRef.UID].CheckClassRules(o.Classes); err != nil {
		return err
	}
	if err := blob.CheckSubassetRules(o.Subassets); err != nil {
		return err
	}

	o.closestPathFound, err = db.IsAssetPathAvailable(
		ctx, opctx,
		o.RepoRef.Path,
		o.AssetPath,
	)
	return err
}

func (o *operationAdd) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	plan, kept, err := blob.PlanInitAsset(
		ctx,
		blob.PlanInitAssetRequest{
			IsIgnored: ignoredByClasses(opctx, o.RepoRef.UID, o.Classes),
			IsMoved:   movedByClasses(opctx, o.RepoRef.UID, o.Classes),
			RepoRef:   o.RepoRef,
			BlobRoot:  blob.Root(o.mount),
			AssetPath: o.AssetPath,
			Src:       o.Src,
			User:      opctx.User,
			Timestamp: opctx.TimeStamp,
		},
	)
	if err != nil {
		return nil, err
	}

	o.contentNode = plan.ContentRoots[0].Root
	o.blobPathBranch, err = blob.BranchContentPath(
		blob.Root(o.mount),
		o.AssetPath,
		types.DefaultBranchName,
	)
	if err != nil {
		return nil, err
	}

	for _, name := range o.Branches {
		p, err := blob.PlanBranchFromContentNode(
			blob.Root(o.mount),
			o.AssetPath, name,
			o.contentNode,
			kept,
			movedByClasses(opctx, o.RepoRef.UID, o.Classes),
		)
		if err != nil {
			return nil, err
		}
		appendPlan(plan, p)
	}

	return plan, nil
}

func (o *operationAdd) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	o.baselineTimeStamp = fsutil.ServerNow(fsutil.PathOS(o.RepoRef.Path, ".vit"))

	subassets, err := blob.DetectSubassets(o.Subassets, blob.ContentFilePaths(o.contentNode))
	if err != nil {
		return err
	}
	asset, node, err := db.AddAssetToTree(
		ctx,
		opctx,
		db.AddAssetToTreeRequest{
			RepoRef:              o.RepoRef,
			TreePath:             o.AssetPath,
			BlobBranch:           o.blobPathBranch,
			ContentRootHash:      o.contentNode.ContentHash,
			BaselineTimeStamp:    o.baselineTimeStamp,
			Message:              o.Message,
			Attrs:                o.Attrs,
			Mount:                o.mount.UID,
			Classes:              o.Classes,
			Subassets:            o.Subassets,
			FirstCommitSubassets: subassets,
		},
	)
	if err != nil {
		return err
	}
	o.nodeID = node.Data.ID

	branch, err := db.GetBranchCommit(asset.Data, types.DefaultBranchName)
	if err != nil {
		return err
	}
	o.firstCommitID = branch.Parent

	for _, name := range o.Branches {
		if err := db.AddBranch(
			asset.Data, o.firstCommitID, name, opctx.User,
			o.contentNode.ContentHash, o.baselineTimeStamp,
		); err != nil {
			return err
		}
	}
	if len(o.Meta) == 0 {
		return nil
	}
	for _, name := range append([]string{types.DefaultBranchName}, o.Branches...) {
		ref := types.NewRefBranch(o.RepoRef, o.AssetPath, name)
		if err := db.SetObjectMeta(opctx, o.RepoRef.Path, asset.Data, ref, o.Meta, nil); err != nil {
			return err
		}
	}
	return nil
}

func (o *operationAdd) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	var err error
	o.WorkspaceBranchPath, err = workspace.PresentBranch(
		ctx,
		opctx.JSONPool,
		o.RepoRef.Path,
		o.mount,
		o.blobPathBranch,
		p,
		types.NewRefBranch(o.RepoRef, o.AssetPath, types.DefaultBranchName),
	)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
	}

	for _, name := range o.Branches {
		blobPath, err := blob.BranchContentPath(blob.Root(o.mount), o.AssetPath, name)
		if err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "branch", name, "err", err)
			continue
		}
		if _, err := workspace.PresentBranch(
			ctx, opctx.JSONPool, o.RepoRef.Path, o.mount, blobPath, p,
			types.NewRefBranch(o.RepoRef, o.AssetPath, name),
		); err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "branch", name, "err", err)
		}
	}

	if _, err := workspace.PresentCommit(ctx, opctx, p, workspace.PresentCommitRequest{
		Ref:        types.NewRefCommit(o.RepoRef, o.AssetPath, o.firstCommitID),
		Mount:      o.mount,
		BranchName: types.DefaultBranchName,
		User:       opctx.User,
		Date:       opctx.TimeStamp,
		Content:    o.contentNode,
	}); err != nil {
		logger.Log(ctx, slog.LevelError, "workspace present failed", "err", err)
	}
}

func newSourceNotFoundErr(assetPath, src string) error {
	return types.NewVitError(
		types.ErrFileNotFound,
		[]string{fmt.Sprintf("can't create asset '%s': source not found: '%s'", assetPath, src)},
		[]any{"assetPath", assetPath, "src", src},
	)
}

func (o *operationAdd) historyAttrs() (string, []types.AttrChange) {
	changes := make([]types.AttrChange, 0, len(o.Attrs))
	for _, k := range sortedKeys(o.Attrs) {
		changes = append(changes, types.AttrChange{Key: k, Value: o.Attrs[k]})
	}
	return o.nodeID, changes
}

func (o *operationAdd) Command() types.VitCommand { return types.CommandAdd }

func (o *operationAdd) History() transaction.History {
	node, attrs := o.historyAttrs()
	return transaction.History{Message: o.Message, NodeID: node, Attrs: attrs}
}
