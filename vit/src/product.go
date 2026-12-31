package vit

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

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
	areRulesWithoutCreate := (len(req.Classes) > 0 || len(req.Subassets) > 0) && !req.Create
	if areRulesWithoutCreate {
		return nil, types.NewVitError(
			types.ErrInvalidInut,
			[]string{"class and subasset rules are given only to a target created: pass --create"},
			[]any{"classes", req.Classes},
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
				Classes:     req.Classes,
				Subassets:   req.Subassets,
			}

			if err := c.runTransaction(ctx, transaction.Request{
				Opctx:      opctx,
				Operations: []transaction.Operation{op},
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
	Mount       string              // name of the mount to create the target on
	Classes     types.ClassRules    // the class rules to create the target with
	Subassets   types.SubassetRules // the subasset rules to create the target with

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
	assetInDB, branchInDB, err := assetAndBranchExist(ctx, opctx, o.RefTarget)
	if err != nil {
		return err
	}
	assetExists := assetInDB || opctx.IsAnnouncedAsset(o.RefTarget)
	branchExists := branchInDB || opctx.IsAnnouncedBranch(o.RefTarget)
	isCreationAsked := o.Mount != "" || len(o.Classes) > 0 || len(o.Subassets) > 0
	if assetInDB && isCreationAsked {
		if err := checkExistingTarget(ctx, opctx, o.RefTarget, o); err != nil {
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
		o.addOp.Classes = o.Classes
		o.addOp.Subassets = o.Subassets
	case assetExists && !branchExists:
		o.createBranch = true
	}
	return nil
}

func (o *operationProductAdd) Effects() []transaction.Effect {
	effects := []transaction.Effect{
		{Kind: transaction.EffectEditBranch, Ref: o.RefOrigin},
		{Kind: transaction.EffectAddProduct, Ref: o.RefOrigin, To: o.RefTarget, Name: o.ProductName},
	}
	switch {
	case o.addOp != nil:
		effects = append(effects, o.addOp.Effects()...)
	case o.createBranch:
		effects = append(effects,
			transaction.Effect{Kind: transaction.EffectEditBranch, Ref: o.RefTarget},
			transaction.Effect{Kind: transaction.EffectCreateBranch, Ref: o.RefTarget},
		)
	}
	return effects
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
func (o *operationProductAdd) historySummary() string {
	return fmt.Sprintf("%s → %s", o.ProductName, o.RefTarget.RelativePath())
}

// assetAndBranchExist tells whether the asset of ref exists, and its branch, read from the tree index
// and the asset: what a Prepare sees, before the transaction.
func assetAndBranchExist(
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

// checkExistingTarget refuses a target that exists already on another mount than the one named, or with
// other class or subasset rules than the ones given: they are chosen once, when the asset is created.
func checkExistingTarget(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref, o *operationProductAdd) error {
	asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return err
	}
	mount, err := opctx.MountOf(asset.Data)
	if err != nil {
		return err
	}
	isOnAnotherMount := o.Mount != "" && mount.Name != o.Mount
	if isOnAnotherMount {
		return types.NewVitError(
			types.ErrInvalidInut,
			[]string{"the product target " + ref.AssetPath + " exists already, on the mount " + mount.Name + ", not " + o.Mount},
			[]any{"target", ref.AssetPath, "mount", mount.Name},
		)
	}
	hasOtherClasses := len(o.Classes) > 0 && !slices.Equal(asset.Data.Classes, o.Classes)
	hasOtherSubassets := len(o.Subassets) > 0 && !sameSubassetRules(asset.Data.Subassets, o.Subassets)
	if hasOtherClasses || hasOtherSubassets {
		return types.NewVitError(
			types.ErrInvalidInut,
			[]string{"the product target " + ref.AssetPath + " exists already, with other class or subasset rules"},
			[]any{"target", ref.AssetPath, "classes", asset.Data.Classes, "subassets", asset.Data.Subassets},
		)
	}
	return nil
}

func sameSubassetRules(a, b types.SubassetRules) bool {
	return slices.EqualFunc(a, b, func(x, y types.SubassetRule) bool { return x.String() == y.String() })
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

func (o *operationProductAdd) Command() types.VitCommand { return types.CommandProductAdd }

func (o *operationProductAdd) History() transaction.History {
	return transaction.History{Ref: o.RefOrigin, Details: o.historySummary()}
}
