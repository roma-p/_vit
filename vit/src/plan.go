package vit

import (
	"context"

	"vit/internal/opcontext"
	"vit/internal/types"
)

// -- FILE LOCAL -------------------------------------------------------------

// isAnnounced tells whether an operation before this one in a plan creates the object of ref: its asset,
// its branch, or its tag family.
func isAnnounced(opctx *opcontext.OperationContext, ref *types.Ref) bool {
	switch ref.RefType {
	case types.RefTypeBranch:
		return opctx.IsAnnouncedBranch(ref)
	case types.RefTypeTag:
		return opctx.IsAnnouncedTag(ref)
	}
	return opctx.IsAnnouncedAsset(ref)
}

// isOnlyAnnounced tells whether the asset of ref does not exist yet but an operation before this one in
// a plan creates it: a Prepare reads nothing of it, its Validate does under lock.
func isOnlyAnnounced(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) (bool, error) {
	if !opctx.IsAnnouncedAsset(ref) {
		return false, nil
	}
	exists, _, err := assetAndBranchExist(ctx, opctx, ref)
	return !exists, err
}

// announcedProducts are the products operations before this one in a plan give the branch of ref.
func announcedProducts(opctx *opcontext.OperationContext, ref *types.Ref) []originProduct {
	if ref.RefType != types.RefTypeBranch {
		return nil
	}
	var out []originProduct
	for _, p := range opctx.AnnouncedProducts(ref) {
		out = append(out, originProduct{name: p.Name, targetRef: p.Target})
	}
	return out
}

func newErrCreatedTwice(ref *types.Ref) error {
	return types.NewVitError(
		types.ErrPathTaken,
		[]string{"the plan creates " + ref.AssetPath + " twice"},
		[]any{"assetPath", ref.AssetPath},
	)
}
