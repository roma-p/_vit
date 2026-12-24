package vit

import (
	"context"
	"fmt"
	"log/slog"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) ProductAdd(
	ctx context.Context,
	pathOrigin, pathTarget, productName string,
	req types.ProductAddRequest,
) (*types.StringResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	isMountWithoutCreate := req.Mount != "" && !req.Create
	if isMountWithoutCreate {
		return nil, types.NewVitError(
			types.ErrInvalidInut,
			[]string{"a mount is chosen only for a target created: pass --create, or no --mount"},
			[]any{"mount", req.Mount},
		)
	}

	productName = fsutil.PathInternal(productName)
	if err := validateDependencyName(productName); err != nil {
		return nil, err
	}
	pathTarget, err := resolveUserPath(ctx, pathTarget)
	if err != nil {
		return nil, err
	}

	c.logger.Info(
		"ProductAdd",
		"origin", pathOrigin,
		"target", pathTarget,
		"name", productName,
		"create", req.Create,
		"mount", req.Mount,
	)

	var aliasPath string
	err = c.withOperation(
		ctx,
		pathOrigin,
		func(opctx *opcontext.OperationContext, pathOrigin string) error {
			refOrigin, err := workspace.ResolveRefFromPath(ctx, opctx, pathOrigin)
			if err != nil {
				return err
			}
			if err := refOrigin.CheckTypeOfRef(types.RefTypeBranch); err != nil {
				return err
			}

			refTarget, err := workspace.ResolveCreateTarget(ctx, opctx, pathTarget)
			if err != nil {
				return err
			}
			if err := refTarget.CheckTypeOfRef(types.RefTypeBranch); err != nil {
				return err
			}

			op := &operationProductAdd{
				RefOrigin:   refOrigin,
				RefTarget:   refTarget,
				ProductName: productName,
				Create:      req.Create,
				Mount:       req.Mount,
			}

			if err := c.runTransaction(ctx, transaction.Request{
				Opctx:     opctx,
				Operation: op,
				Command:   types.CommandProductAdd,
				Ref:       refOrigin,
			}); err != nil {
				return err
			}

			c.registerCrossRepo(ctx, refOrigin, refTarget)
			originWorkspacePath, ok, err := workspace.ResolveWorkspacePathFromRef(opctx, refOrigin.RepoPath, refOrigin)
			if err != nil {
				return err
			}
			if ok {
				aliasPath = fsutil.PathOS(originWorkspacePath, productName)
			}
			return nil
		},
	)
	if err != nil {
		return nil, err
	}

	return &types.StringResult{String: aliasPath}, nil
}

type operationProductAdd struct {
	// input given at init
	RefOrigin   *types.Ref
	RefTarget   *types.Ref
	ProductName string
	Create      bool
	Mount       string // name of the mount to create the target on

	// filled at Prepare
	addOp        *operationAdd // target asset to create: nested add op.
	createBranch bool          // target asset exists but lacks the branch: create it.

	// filled at Validate
	branchOp *operationBranch
}

func (o *operationProductAdd) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	assetExists, branchExists, err := productTargetState(ctx, opctx, o.RefTarget)
	if err != nil {
		return err
	}
	if assetExists && o.Mount != "" {
		if err := checkTargetOnMount(ctx, opctx, o.RefTarget, o.Mount); err != nil {
			return err
		}
	}
	switch {
	case o.Create && !assetExists:
		var branches []string
		if o.RefTarget.BranchName != types.DefaultBranchName {
			branches = []string{o.RefTarget.BranchName}
		}
		o.addOp = newOperationAdd(
			opctx.RepoRefFor(o.RefTarget.RepoUID), o.RefTarget.AssetPath, "", nil, branches,
		)
		o.addOp.Mount = o.Mount
	case assetExists && !branchExists:
		o.createBranch = true
	}
	return nil
}

func (o *operationProductAdd) Locks() transaction.Locks {
	locks := transaction.Locks{Edited: []*types.Ref{o.RefOrigin}, EditOp: transaction.TransactionBranch}
	switch {
	case o.addOp != nil:
		locks.Created = []*types.Ref{o.RefTarget}
	case o.createBranch:
		locks.Edited = append(locks.Edited, o.RefTarget)
	}
	return locks
}

func (o *operationProductAdd) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	assetJSON, err := db.GetJSONAssetFromRef(ctx, opctx, o.RefOrigin, false)
	if err != nil {
		return err
	}
	branchCommit, err := db.GetBranchCommit(assetJSON.Data, o.RefOrigin.BranchName)
	if err != nil {
		return err
	}
	if err := db.CheckDependencyNameAvailable(o.RefOrigin, branchCommit, o.ProductName); err != nil {
		return err
	}

	if o.addOp != nil {
		return o.addOp.Validate(ctx, opctx)
	}

	target, err := db.GetJSONAssetFromRef(ctx, opctx, o.RefTarget, false)
	if err != nil {
		return newErrProductTargetNotFound(o.RefTarget, err)
	}

	// recheck the branch now that we hold the transaction lock.
	_, branchExists := target.Data.Branches[o.RefTarget.BranchName]
	switch {
	case branchExists:
		// found missing at discovery but created concurrently since: just attach.
		return nil
	case !o.createBranch:
		return newErrProductTargetNotFound(o.RefTarget, nil)
	}

	// still missing: create it empty at base head.
	base, err := db.GetBranchCommit(target.Data, types.DefaultBranchName)
	if err != nil {
		return err
	}
	o.branchOp = &operationBranch{
		InputRef: types.NewRefCommit(
			o.RefTarget.RepoRef(), o.RefTarget.AssetPath, base.Parent,
		),
		BranchNames: []string{o.RefTarget.BranchName},
		empty:       true,
	}
	return o.branchOp.Validate(ctx, opctx)
}

func (o *operationProductAdd) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	switch {
	case o.addOp != nil:
		return o.addOp.PlanBlobUpdate(ctx, opctx)
	case o.branchOp != nil:
		return o.branchOp.PlanBlobUpdate(ctx, opctx)
	default:
		return &types.BlobUpdatePlan{}, nil
	}
}

func (o *operationProductAdd) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) error {
	// resolve target asset FIRST!
	// so it will be written first on the DB.
	// this way, if a failure happen between the non atomic writing of
	// creating the product asset and the update of the origin asset, we are left
	// with an new asset (the product), and the origin not referencing it as product.
	// this is normal.
	// doing ht other way could lead to the origin asset referencing a product taht
	// don't exist, which is a bug.
	if o.addOp != nil {
		if err := o.addOp.DBUpdate(ctx, opctx); err != nil {
			return err
		}
	}
	if o.branchOp != nil {
		if err := o.branchOp.DBUpdate(ctx, opctx); err != nil {
			return err
		}
	}

	assetJSON, err := db.GetJSONAssetFromRef(ctx, opctx, o.RefOrigin, true)
	if err != nil {
		return err
	}
	return db.AddProduct(ctx, opctx, db.AddProductRequest{
		Asset:       assetJSON.Data,
		BranchName:  o.RefOrigin.BranchName,
		ProductName: o.ProductName,
		RefSpec:     o.RefTarget,
	})
}

func (o *operationProductAdd) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	if o.addOp != nil {
		o.addOp.Finish(ctx, opctx, logger, p)
	}
	if o.branchOp != nil {
		o.branchOp.Finish(ctx, opctx, logger, p)
	}

	if err := workspace.PresentProduct(
		ctx, opctx,
		o.RefOrigin,
		o.ProductName,
		o.RefTarget,
		p,
	); err != nil {
		logger.Log(ctx, slog.LevelError, "product add: present product failed", "err", err)
	}
}

// HistorySummary: "<name> → <target>".
func (o *operationProductAdd) HistorySummary() string {
	return fmt.Sprintf("%s → %s", o.ProductName, o.RefTarget.RelativePath())
}

func productTargetState(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) (assetExists, branchExists bool, err error) {
	idx, err := opctx.TreeIndex(ctx, ref.RepoPath)
	if err != nil {
		return false, false, err
	}
	entry, ok := idx.PathToID[ref.AssetPath]
	if !ok || entry.Type != types.TreeNodeTypeAsset || entry.AssetUID == "" {
		return false, false, nil
	}
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return false, false, err
	}
	_, branchExists = asset.Data.Branches[ref.BranchName]
	return true, branchExists, nil
}

// checkTargetOnMount refuses a target that exists already on another mount than the one named: a disk is
// chosen once, when the asset is created.
func checkTargetOnMount(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref, name string) error {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return err
	}
	mount, err := opctx.MountOf(asset.Data)
	if err != nil {
		return err
	}
	if mount.Name == name {
		return nil
	}
	return types.NewVitError(
		types.ErrInvalidInut,
		[]string{"the product target " + ref.AssetPath + " exists already, on the mount " + mount.Name + ", not " + name},
		[]any{"target", ref.AssetPath, "mount", mount.Name},
	)
}

func newErrProductTargetNotFound(ref *types.Ref, cause error) error {
	return types.NewVitError(
		types.ErrProductTargetNotFound,
		[]string{fmt.Sprintf(
			"product target not found: %s (pass --create to create it)",
			ref.RelativePath(),
		)},
		[]any{"target", ref, "cause", cause},
	)
}
