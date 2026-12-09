package db

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

type ReverseEntry struct {
	Type    types.AssetDependencyType `json:"type"`
	Peer    *types.Ref                `json:"peer"` // the consumer (source) or origin (product)
	Name    string                    `json:"name"`
	RefSpec *types.Ref                `json:"ref_spec"`
	Commit  string                    `json:"commit,omitempty"` // pinned target commit (source edges; product pins none yet)
}

// AddReverseEdge records a reverse edge at the resolved target's object, and — for
// a source edge whose consumer pinned a MUTABLE spec (a branch / floating tag) — a
// SECOND copy at that spec's own object (see reverseAlsoAtSpec). The second copy is
// the "live consumers of this tag/branch" index that `source push` reads (it keys
// off the spec, not the resolved commit). Both copies share the same filename
// (keyed by type+peer), so a re-pin overwrites the spec copy in place.
// The edges are truth: they are held by the pool and written with the operation's flush.
func AddReverseEdge(
	opctx *opcontext.OperationContext,
	repoPath, targetAssetUID, targetObjectPath string,
	e ReverseEntry,
) error {
	data, err := json.Marshal(&e)
	if err != nil {
		return newErrDBInternal(err, "could not encode reverse-dep entry")
	}
	write := func(objPath string) error {
		file := pathReverseEdge(repoPath, targetAssetUID, objPath, reverseEdgeFileName(e.Type, e.Peer))
		opctx.JSONPool.WriteFileOnFlush(file, data)
		return nil
	}

	if err := write(targetObjectPath); err != nil {
		return err
	}
	if alt := reverseAlsoAtSpec(e, targetObjectPath); alt != "" {
		return write(alt)
	}
	return nil
}

// RemoveReverseEdge deletes a reverse edge at ONE object (targetObjectPath), with the operation's flush.
//
// It deliberately does NOT touch the mutable-spec second copy (reverseAlsoAtSpec).
// Its only caller is `source pull`, which RE-PINS a consumer: it removes the stale
// resolved-commit copy (the OldTarget commit object, never the spec object) and
// then re-adds at the new commit, overwriting the spec copy in place — so the spec
// copy must survive. Removing it here would also risk dropping the consumer from
// the source-push index if the best-effort re-add then failed. A future true
// source-REMOVE (none exists yet) must clear BOTH copies — use reverseAlsoAtSpec to
// find the second, exactly as AddReverseEdge does.
func RemoveReverseEdge(
	opctx *opcontext.OperationContext,
	repoPath, targetAssetUID, targetObjectPath string,
	t types.AssetDependencyType,
	peer *types.Ref,
) {
	file := pathReverseEdge(repoPath, targetAssetUID, targetObjectPath, reverseEdgeFileName(t, peer))
	opctx.JSONPool.RemoveFileOnFlush(file)
}

// reverseAlsoAtSpec returns the SECOND object path a reverse edge is mirrored at —
// the mutable spec's own object — or "" when the edge is single-written. A source
// edge is mirrored there when its consumer is a branch pinning a mutable spec (a
// branch / floating tag) whose object differs from the resolved target's. This is
// the single source of truth for the dual-write predicate, shared by Add (and, when
// it lands, a true remove).
func reverseAlsoAtSpec(e ReverseEntry, targetObjectPath string) string {
	isSource := e.Type == types.AssetDependencySource
	if !isSource {
		return ""
	}
	isReadByABranch := e.Peer != nil && e.Peer.RefType == types.RefTypeBranch
	if !isReadByABranch {
		return ""
	}
	followsAMovingVersion := e.RefSpec != nil && e.RefSpec.IsMutable()
	if !followsAMovingVersion {
		return ""
	}
	specObjectPath := e.RefSpec.ObjectPath()
	isTheTargetItself := specObjectPath == targetObjectPath
	if isTheTargetItself {
		return ""
	}
	return specObjectPath
}

// ListReverseEdges returns a target object's reverse edges, filtered by type (pass
// "" for all). A missing directory means none (not an error). Entry Refs' RepoPath
// (json:"-") is rehydrated here from each Ref's RepoUID.
func ListReverseEdges(
	opctx *opcontext.OperationContext,
	repoPath, targetAssetUID, targetObjectPath string,
	filter types.AssetDependencyType,
) ([]ReverseEntry, error) {
	var ret []ReverseEntry
	if err := readReverseEdges(
		opctx, repoPath, targetAssetUID, reverseObjectPrefix(targetAssetUID, targetObjectPath), filter, &ret,
	); err != nil {
		return nil, err
	}
	return ret, nil
}

func GetUsedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) ([]*types.Ref, error) {
	visited := map[string]bool{}
	var out []*types.Ref
	if err := walkUsedBy(ctx, opctx, dbClient, ref, visited, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func GetProducedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) ([]*types.Ref, error) {
	producers, err := producersOf(ctx, opctx, dbClient, ref)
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
	dbClient *Client,
	ref *types.Ref,
) ([]producer, error) {
	produced := ref
	if ref.RefType == types.RefTypeTag {
		asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return nil, err
		}
		if produced, _, err = ResolveCommitForDependency(asset.Data, ref); err != nil {
			return nil, err
		}
	}
	origins, _, err := readerAssets(ctx, opctx, dbClient, ref, types.AssetDependencyProduct)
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

func walkUsedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
	visited map[string]bool,
	out *[]*types.Ref,
) error {
	if visited[ref.Key()] {
		return nil
	}
	visited[ref.Key()] = true

	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return err
	}
	_, commitID, err := ResolveCommitForDependency(asset.Data, ref)
	if err != nil {
		return err
	}

	readers, _, err := readerAssets(ctx, opctx, dbClient, ref, types.AssetDependencySource)
	if err != nil {
		return err
	}
	for _, r := range readers {
		for _, branchName := range slices.Sorted(maps.Keys(r.asset.Branches)) {
			if !pinsCommitOf(r.asset.Branches[branchName].Dependencies, ref, commitID) {
				continue
			}
			branch := types.NewRefBranch(r.repo, r.asset.AssetPath, branchName)
			if visited[branch.Key()] {
				continue
			}
			*out = append(*out, branch)
			if err := walkUsedBy(ctx, opctx, dbClient, branch, visited, out); err != nil {
				return err
			}
		}
	}

	deps, _, err := dependenciesForRef(asset.Data, ref)
	if err != nil {
		return err
	}
	for _, dep := range deps {
		if dep.Type != types.AssetDependencyProduct || dep.RefResolved == nil {
			continue
		}
		prod := *dep.RefResolved
		if prod.RepoPath == "" {
			prod.RepoPath = opctx.RepoRefFor(prod.RepoUID).Path
		}
		if err := walkUsedBy(ctx, opctx, dbClient, &prod, visited, out); err != nil {
			return err
		}
	}
	return nil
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

// recordProducerEdges records, for each product an object of asset captured, the reverse edge that
// makes the product's produced-by resolve to it: truth, written with the operation's flush.
func recordProducerEdges(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	asset *types.Asset,
	objRef *types.Ref,
) error {
	products, err := capturedProducts(ctx, opctx, dbClient, asset, objRef)
	if err != nil {
		return err
	}
	for _, p := range products {
		if err := AddReverseEdge(opctx, p.target.RepoPath, p.targetAssetUID, p.target.ObjectPath(), ReverseEntry{
			Type:    types.AssetDependencyProduct,
			Peer:    objRef,
			Name:    p.name,
			RefSpec: p.dep.RefSpec,
			Commit:  p.dep.Commit,
		}); err != nil {
			return err
		}
	}
	return nil
}

type capturedProduct struct {
	name           string
	dep            *types.AssetDependency
	target         *types.Ref
	targetAssetUID string
}

// capturedProducts lists the products an object of asset captured, each with the uid of its own asset,
// looked up in its own repo (dependencies may be cross-repo).
func capturedProducts(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	asset *types.Asset,
	objRef *types.Ref,
) ([]capturedProduct, error) {
	deps, _, err := dependenciesForRef(asset, objRef)
	if err != nil {
		return nil, err
	}
	var products []capturedProduct
	for _, name := range slices.Sorted(maps.Keys(deps)) {
		dep := deps[name]
		isCapturedProduct := dep.Type == types.AssetDependencyProduct && dep.RefResolved != nil
		if !isCapturedProduct {
			continue
		}
		targetAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, dep.RefResolved, false)
		if err != nil {
			return nil, err
		}
		products = append(products,
			capturedProduct{
				name:           name,
				dep:            dep,
				target:         dep.RefResolved,
				targetAssetUID: targetAsset.Data.AssetUID,
			},
		)
	}
	return products, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// A reverse edge is one file, named by its target asset, object and edge, in the target asset's
// shard of the rdeps group: listing one shard finds every edge of an asset.
func pathReverseEdge(repoPath, targetAssetUID, targetObjectPath, edgeName string) string {
	return fsutil.PathOS(
		fsutil.StoreShardDir(repoPath, types.StoreKindReverseEdge, targetAssetUID),
		reverseObjectPrefix(targetAssetUID, targetObjectPath)+fsutil.StoreID(edgeName)+".json")
}

func reverseAssetPrefix(targetAssetUID string) string {
	return fsutil.StorePrefix(types.StoreKindReverseEdge) + targetAssetUID + ","
}

func reverseObjectPrefix(targetAssetUID, targetObjectPath string) string {
	return reverseAssetPrefix(targetAssetUID) + fsutil.StoreID(targetObjectPath) + ","
}

// readReverseEdges appends every ReverseEntry whose file starts with prefix in the target asset's
// shard to out, keeping only those of type `filter` ("" = all). Each entry's Ref RepoPath
// (json:"-") is rehydrated from its RepoUID.
func readReverseEdges(
	opctx *opcontext.OperationContext,
	repoPath, targetAssetUID, prefix string,
	filter types.AssetDependencyType,
	out *[]ReverseEntry,
) error {
	dir := fsutil.StoreShardDir(repoPath, types.StoreKindReverseEdge, targetAssetUID)
	files, err := os.ReadDir(dir)
	if err != nil {
		if fsutil.IsNotExist(err) {
			return nil
		}
		return newErrDBInternal(err, "could not read reverse-dep dir")
	}
	fillRepoPath := func(ref *types.Ref) {
		if ref != nil {
			ref.RepoPath = opctx.RepoRefFor(ref.RepoUID).Path
		}
	}
	for _, f := range files {
		if f.IsDir() || !strings.HasPrefix(f.Name(), prefix) || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		h := fsutil.NewJSONHandlerFromPath(fsutil.PathOS(dir, f.Name()), &ReverseEntry{})
		if err := h.Read(); err != nil {
			return newErrDBInternal(err, "could not read reverse-dep entry")
		}
		if filter != "" && h.Data.Type != filter {
			continue
		}
		fillRepoPath(h.Data.Peer)
		fillRepoPath(h.Data.RefSpec)
		*out = append(*out, *h.Data)
	}
	return nil
}

// fillGraphRepoPaths rehydrates the RepoPath (json:"-") of a cached graph's edge
// refs from their RepoUID.
func fillGraphRepoPaths(opctx *opcontext.OperationContext, g *types.DepGraph) {
	for i := range g.Edges {
		for _, ref := range []*types.Ref{g.Edges[i].Consumer, g.Edges[i].Provider, g.Edges[i].RefSpec} {
			if ref != nil && ref.RepoPath == "" {
				ref.RepoPath = opctx.RepoRefFor(ref.RepoUID).Path
			}
		}
	}
}

func reverseEdgeFileName(t types.AssetDependencyType, peer *types.Ref) string {
	return string(t) + "_" + peer.RepoUID + "_" +
		url.QueryEscape(peer.AssetPath) +
		url.QueryEscape(peer.ObjectPath()) + ".json"
}
