package opcontext

import "vit/internal/types"

// AnnouncedProduct is a product an operation of a plan announced on an origin branch: its name and its
// target branch.
type AnnouncedProduct struct {
	Name   string
	Target *types.Ref
}

// AnnounceAsset records that an operation of the plan creates the asset of ref, for the Prepare of the
// operations after it.
func (o *OperationContext) AnnounceAsset(ref *types.Ref) {
	o.announced.add(&o.announced.assets, assetKey(ref))
}

// AnnounceBranch records that an operation of the plan creates the branch of ref.
func (o *OperationContext) AnnounceBranch(ref *types.Ref) {
	o.announced.add(&o.announced.branches, assetKey(ref)+"@branch="+ref.BranchName)
}

// AnnounceTag records that an operation of the plan creates a version of the tag family of ref.
func (o *OperationContext) AnnounceTag(ref *types.Ref) {
	o.announced.add(&o.announced.tags, assetKey(ref)+"@tag="+ref.TagFamily)
}

// AnnounceProduct records that an operation of the plan gives the origin branch a product name, on the
// target branch.
func (o *OperationContext) AnnounceProduct(origin, target *types.Ref, name string) {
	if o.announced.products == nil {
		o.announced.products = map[string][]AnnouncedProduct{}
	}
	key := assetKey(origin) + "@branch=" + origin.BranchName
	o.announced.products[key] = append(o.announced.products[key], AnnouncedProduct{Name: name, Target: target})
}

// IsAnnouncedAsset tells whether an operation of the plan before this one creates the asset of ref.
func (o *OperationContext) IsAnnouncedAsset(ref *types.Ref) bool {
	return o.announced.assets[assetKey(ref)]
}

// IsAnnouncedBranch tells whether an operation of the plan before this one creates the branch of ref.
func (o *OperationContext) IsAnnouncedBranch(ref *types.Ref) bool {
	return o.announced.branches[assetKey(ref)+"@branch="+ref.BranchName]
}

// IsAnnouncedTag tells whether an operation of the plan before this one creates a version of the tag
// family of ref.
func (o *OperationContext) IsAnnouncedTag(ref *types.Ref) bool {
	return o.announced.tags[assetKey(ref)+"@tag="+ref.TagFamily]
}

// AnnouncedProducts are the products operations of the plan before this one give the branch of ref.
func (o *OperationContext) AnnouncedProducts(ref *types.Ref) []AnnouncedProduct {
	return o.announced.products[assetKey(ref)+"@branch="+ref.BranchName]
}

// MarkCreated records that the transaction created the asset of ref: its branches have no workspace
// until its presentation, at the end, and are what it just wrote.
func (o *OperationContext) MarkCreated(ref *types.Ref) {
	if o.createdAssets == nil {
		o.createdAssets = map[string]bool{}
	}
	o.createdAssets[assetKey(ref)] = true
}

// IsCreatedInTransaction tells whether the transaction created the asset of ref.
func (o *OperationContext) IsCreatedInTransaction(ref *types.Ref) bool {
	return o.createdAssets[assetKey(ref)]
}

// -- FILE LOCAL -------------------------------------------------------------

// announced is what the operations of a plan announced before its transaction: StartTransaction drops
// it, the transaction reads what they really did.
type announced struct {
	assets   map[string]bool
	branches map[string]bool
	tags     map[string]bool
	products map[string][]AnnouncedProduct
}

func (a *announced) add(set *map[string]bool, key string) {
	if *set == nil {
		*set = map[string]bool{}
	}
	(*set)[key] = true
}

func assetKey(ref *types.Ref) string {
	return ref.RepoPath + "\x00" + ref.AssetPath
}
