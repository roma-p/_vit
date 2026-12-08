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

// MarkDependentsStale drops a per-ASSET reverse-stale marker on every asset whose
// reverse changed when an edge into targetB was added: targetB and every object it
// reaches through SOURCE edges (product outputs keep their own consumers).
func MarkDependentsStale(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	targetB *types.Ref,
) error {
	gB, err := GetDependencies(ctx, opctx, dbClient, targetB)
	if err != nil {
		return err
	}
	marked := map[string]bool{}
	for _, y := range gB.SourceClosure(targetB) {
		k := y.RepoUID + "\x00" + y.AssetPath
		if marked[k] {
			continue
		}
		marked[k] = true
		repoPath := opctx.RepoRefFor(y.RepoUID).Path

		// the index of the object's OWN repo: the closure may cross repos.
		idx, err := dbClient.GetTreeIndex(ctx, opctx, repoPath)
		if err != nil {
			return err
		}
		y = &types.Ref{RepoUID: y.RepoUID, RepoPath: repoPath, AssetPath: y.AssetPath}
		uid, err := dbClient.assetUIDFromIndex(ctx, opctx, idx, y)
		if err != nil {
			return err
		}
		if err := touchMarker(pathReverseStale(repoPath, uid)); err != nil {
			return err
		}
	}
	return nil
}

// GetDependents returns the reverse SOURCE closure of ref's OBJECT — every object
// that transitively CONSUMES it. It reads only source-typed reverse edges (never
// producers), so impact ops like source push never pick up producers.
func GetDependents(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) (*types.DepGraph, error) {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}
	uid := asset.Data.AssetUID
	objPath := ref.ObjectPath()
	cachePath := pathDepGraph(ref.RepoPath, uid)
	markerPath := pathReverseStale(ref.RepoPath, uid)

	// 1. cache: fresh hit if present and the asset isn't marked stale. The marker is
	// stat'ed BEFORE the rebuild reads the truth, so a re-mark during it is detected.
	cache, err := readGraphCache(cachePath, ref)
	if err != nil {
		return nil, err
	}
	marker, stale := statMarker(markerPath)
	if cache != nil && !stale {
		if g, ok := cache.Reverse[objPath]; ok {
			fillGraphRepoPaths(opctx, g)
			return g, nil
		}
	}

	// 2. rebuild from the reverse index (direct consumers) + recursion into each
	g := types.NewDepGraph()
	if _, rootNode, derr := dependenciesForRef(asset.Data, ref); derr == nil {
		g.AddNode(ref, rootNode)
	} else {
		return nil, derr
	}

	entries, err := ListReverseEdges(opctx, ref.RepoPath, uid, objPath, types.AssetDependencySource)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		cons := e.Peer

		cAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, cons, false)
		if err != nil {
			return nil, err
		}
		if _, cNode, derr := dependenciesForRef(cAsset.Data, cons); derr == nil {
			g.AddNode(cons, cNode)
		} else {
			return nil, derr
		}

		g.Edges = append(g.Edges, types.DependencyGraphEdge{
			Consumer: cons,
			Provider: ref,
			Name:     e.Name,
			Type:     types.AssetDependencySource,
			RefSpec:  e.RefSpec,
		})

		childG, err := GetDependents(ctx, opctx, dbClient, cons)
		if err != nil {
			return nil, err
		}
		g.Merge(childG)
	}

	if cache == nil {
		cache = newGraphCache()
	}
	if cache.Reverse == nil || stale {
		cache.Reverse = make(map[string]*types.DepGraph)
	}
	cache.Reverse[objPath] = g
	if err := fsutil.NewJSONHandlerFromPath(cachePath, cache).Write(); err != nil {
		return nil, newErrDBInternal(err, "could not write reverse graph to dep cache")
	}
	if stale {
		if err := clearMarkerIfUnchanged(markerPath, marker); err != nil {
			return nil, err
		}
	}
	return g, nil
}

func listAllReverseEdges(
	opctx *opcontext.OperationContext,
	repoPath, assetUID string,
) ([]ReverseEntry, error) {
	var ret []ReverseEntry
	if err := readReverseEdges(opctx, repoPath, assetUID, reverseAssetPrefix(assetUID), "", &ret); err != nil {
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
	entries, err := producerEntries(ctx, opctx, dbClient, ref)
	if err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	var out []*types.Ref
	for i := range entries {
		p := entries[i].Peer
		if p == nil {
			continue
		}
		k := usedByKey(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, p)
	}
	return out, nil
}

func producerEntries(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) ([]ReverseEntry, error) {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return nil, err
	}

	objPath := ref.ObjectPath()
	if ref.RefType == types.RefTypeTag {
		outRef, _, err := ResolveCommitForDependency(asset.Data, ref) // non-floating tag ref
		if err != nil {
			return nil, err
		}
		objPath = outRef.ObjectPath()
	}

	return ListReverseEdges(
		opctx, ref.RepoPath, asset.Data.AssetUID, objPath, types.AssetDependencyProduct,
	)
}

func usedByKey(ref *types.Ref) string {
	return ref.RepoUID + "\x00" + ref.AssetPath + "\x00" + ref.ObjectPath()
}

func walkUsedBy(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
	visited map[string]bool,
	out *[]*types.Ref,
) error {
	if visited[usedByKey(ref)] {
		return nil
	}
	visited[usedByKey(ref)] = true

	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return err
	}
	_, commitID, err := ResolveCommitForDependency(asset.Data, ref)
	if err != nil {
		return err
	}

	all, err := listAllReverseEdges(opctx, ref.RepoPath, asset.Data.AssetUID)
	if err != nil {
		return err
	}
	for i := range all {
		e := all[i]
		if e.Type != types.AssetDependencySource || e.Commit != commitID || e.Peer == nil {
			continue
		}
		if e.Peer.RefType != types.RefTypeBranch {
			continue
		}
		if visited[usedByKey(e.Peer)] {
			continue
		}
		*out = append(*out, e.Peer)
		if err := walkUsedBy(ctx, opctx, dbClient, e.Peer, visited, out); err != nil {
			return err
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

// markProducersStale marks stale the dependents of each product an object captured: cache only.
func markProducersStale(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	objRef *types.Ref,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, objRef, false)
	if err != nil {
		return err
	}
	products, err := capturedProducts(ctx, opctx, dbClient, asset.Data, objRef)
	if err != nil {
		return err
	}
	for _, p := range products {
		if err := MarkDependentsStale(ctx, opctx, dbClient, p.target); err != nil {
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

func touchMarker(path string) error {
	if err := fsutil.WriteFileAtomic(path, 0o644, func(*os.File) error { return nil }); err != nil {
		return newErrDBInternal(err, "could not write reverse-stale marker")
	}
	return nil
}

// statMarker returns the marker's file info and whether it exists.
func statMarker(path string) (os.FileInfo, bool) {
	fi, err := os.Stat(path)
	return fi, err == nil
}

// clearMarkerIfUnchanged removes the marker only if it is still the file seen by
// statMarker: touchMarker replaces it atomically (new inode), so a re-mark during
// the rebuild keeps it even on a coarse-mtime FS (NFS).
func clearMarkerIfUnchanged(path string, seen os.FileInfo) error {
	now, ok := statMarker(path)
	if !ok || !os.SameFile(seen, now) || !now.ModTime().Equal(seen.ModTime()) {
		return nil
	}
	if err := os.Remove(path); err != nil && !fsutil.IsNotExist(err) {
		return newErrDBInternal(err, "could not clear reverse-stale marker")
	}
	return nil
}

func pathReverseStale(repoPath, assetUID string) string {
	return fsutil.StorePath(repoPath, types.StoreKindDepGraph, assetUID, ".stale")
}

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
