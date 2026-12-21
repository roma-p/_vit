package db

import (
	"context"
	"maps"
	"slices"

	"vit/internal/opcontext"
	"vit/internal/types"
)

// GetUsedBy returns the branches using the version of ref, transitively: those whose source pins it, then
// those using theirs, also through the products their assets make. It walks level by level: the readers
// of a whole level are listed and read at once.
func GetUsedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) ([]*types.Ref, error) {
	visited := map[string]bool{ref.Key(): true}
	var out []*types.Ref
	level := []*types.Ref{ref}
	for len(level) > 0 {
		found, err := usedByOf(ctx, opctx, level)
		if err != nil {
			return nil, err
		}
		var next []*types.Ref
		for _, u := range found {
			for _, branch := range u.branches {
				if visited[branch.Key()] {
					continue
				}
				visited[branch.Key()] = true
				out = append(out, branch)
				next = append(next, branch)
			}
			for _, product := range u.products {
				if visited[product.Key()] {
					continue
				}
				visited[product.Key()] = true
				next = append(next, product)
			}
		}
		level = next
	}
	return out, nil
}

func GetProducedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) ([]*types.Ref, error) {
	producers, err := producersOf(ctx, opctx, ref)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var out []*types.Ref
	for _, producer := range producers {
		p := producer.origin
		k := p.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	return out, nil
}

// producersOf finds the objects that produced ref, through the readers of its asset that are origins: an
// origin branch whose product follows ref (a branch), an origin commit or tag that captured ref (a
// version, a tag standing for its commit).
func producersOf(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	ref *types.Ref,
) ([]producer, error) {
	produced := ref
	if ref.RefType == types.RefTypeTag {
		asset, err := GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return nil, err
		}
		if produced, _, err = ResolveCommitForDependency(asset.Data, ref); err != nil {
			return nil, err
		}
	}
	origins, _, err := readerAssets(ctx, opctx, ref, types.AssetDependencyProduct)
	if err != nil {
		return nil, err
	}

	var producers []producer
	for _, r := range origins {
		a := r.asset
		isABranch := produced.RefType == types.RefTypeBranch
		if isABranch {
			for _, name := range slices.Sorted(maps.Keys(a.Branches)) {
				origin := types.NewRefBranch(r.repo, a.AssetPath, name)
				producers = append(producers, productsOf(a.Branches[name].Dependencies, origin, func(dep *types.AssetDependency) *types.Ref { return dep.RefSpec }, produced)...)
			}
			continue
		}
		captured := func(dep *types.AssetDependency) *types.Ref { return dep.RefResolved }
		for _, id := range slices.Sorted(maps.Keys(a.Commits)) {
			origin := types.NewRefCommit(r.repo, a.AssetPath, id)
			producers = append(producers, productsOf(a.Commits[id].Dependencies, origin, captured, produced)...)
		}
		for _, family := range slices.Sorted(maps.Keys(a.Tags)) {
			for _, site := range slices.Sorted(maps.Keys(a.Tags[family])) {
				for _, name := range slices.Sorted(maps.Keys(a.Tags[family][site])) {
					origin := types.NewRefTag(r.repo, a.AssetPath, family, name, site)
					deps, _, err := dependenciesForRef(a, origin)
					if err != nil {
						return nil, err
					}
					producers = append(producers, productsOf(deps, origin, captured, produced)...)
				}
			}
		}
	}
	return producers, nil
}

// producer is an object that produced another one, as its product name, following spec.
type producer struct {
	origin *types.Ref
	name   string
	spec   *types.Ref
}

// productsOf returns origin as the producer of each of its products whose ref, picked by refOf, is
// produced.
func productsOf(
	deps types.AssetDependencies,
	origin *types.Ref,
	refOf func(*types.AssetDependency) *types.Ref,
	produced *types.Ref,
) []producer {
	var producers []producer
	for _, name := range slices.Sorted(maps.Keys(deps)) {
		dep := deps[name]
		ref := refOf(dep)
		isProductOfIt := dep.Type == types.AssetDependencyProduct && ref != nil && ref.Key() == produced.Key()
		if isProductOfIt {
			producers = append(producers, producer{origin: origin, name: name, spec: dep.RefSpec})
		}
	}
	return producers
}

// usedByOf returns, for each ref of a level of the walk of GetUsedBy, the branches whose source pins its
// version and the products its asset makes, to walk next: the readers of the whole level are listed and
// read at once (readerAssetsOfAll).
func usedByOf(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	level []*types.Ref,
) ([]usedBy, error) {
	readers, _, err := readerAssetsOfAll(ctx, opctx, level, types.AssetDependencySource)
	if err != nil {
		return nil, err
	}
	found := make([]usedBy, len(level))
	for at, ref := range level {
		asset, err := GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return nil, err
		}
		_, commitID, err := ResolveCommitForDependency(asset.Data, ref)
		if err != nil {
			return nil, err
		}
		for _, r := range readers[at] {
			for _, branchName := range slices.Sorted(maps.Keys(r.asset.Branches)) {
				if pinsCommitOf(r.asset.Branches[branchName].Dependencies, ref, commitID) {
					found[at].branches = append(found[at].branches, types.NewRefBranch(r.repo, r.asset.AssetPath, branchName))
				}
			}
		}
		deps, _, err := dependenciesForRef(asset.Data, ref)
		if err != nil {
			return nil, err
		}
		for _, dep := range deps {
			if dep.Type != types.AssetDependencyProduct || dep.RefResolved == nil {
				continue
			}
			product := *dep.RefResolved
			opctx.FillRepoPath(&product)
			found[at].products = append(found[at].products, &product)
		}
	}
	return found, nil
}

// usedBy is what usedByOf found for a ref.
type usedBy struct {
	branches []*types.Ref
	products []*types.Ref
}

// pinsCommitOf tells whether one of deps is a source on the asset of ref, pinned on commitID.
func pinsCommitOf(deps types.AssetDependencies, ref *types.Ref, commitID string) bool {
	for _, dep := range deps {
		isSourceOnTheAsset := dep.Type == types.AssetDependencySource && dep.RefSpec != nil &&
			dep.RefSpec.RepoUID == ref.RepoUID && dep.RefSpec.AssetPath == ref.AssetPath
		if isSourceOnTheAsset && dep.Commit == commitID {
			return true
		}
	}
	return false
}
