package db

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// GraphCache is the per-asset dep-graph cache file.
// derived from asset json files. contains complete closure for every object,
// not just the direct dependancies. (meaning:: A->B->C->D etc... not just A->B)
// cache is split in two half:
//
//   - forward: "on who, a vit object depends."
//
//     for this part of the cache, we have a complete reccusrive graph.
//
//     A -> B --> ( object)
//     C -> D /
//     E /
//
//   - reverse: who dpeends on me.
//
//     for this part of the cache, we don't  have a forward graph of the object
//     who depends on the object.
//
//     (object) -> A -> B -> C
//     but not
//     (object) -> A --> B -> C
//     ................. D /
//
//     reverse is build in code at dependedby.go
//
//     closures are stored once, by content: an object's closure with the object itself left out
//     (its own node, and nil as the consumer of its direct edges), so the objects of an asset that
//     share their dependencies share one closure.
type GraphCache struct {
	Closures map[string]*types.DepGraph `json:"closures,omitempty"`
	Forward  map[string]*forwardEntry   `json:"forward"`
	Reverse  map[string]*types.DepGraph `json:"reverse,omitempty"`
}

type forwardEntry struct {
	Closure string             `json:"closure"`
	Node    types.DepGraphNode `json:"node"`
}

func newGraphCache() *GraphCache {
	return &GraphCache{
		Closures: make(map[string]*types.DepGraph),
		Forward:  make(map[string]*forwardEntry),
	}
}

func (c *GraphCache) forward(ref *types.Ref) (*types.DepGraph, bool) {
	e, ok := c.Forward[ref.ObjectPath()]
	if !ok {
		return nil, false
	}
	closure, ok := c.Closures[e.Closure]
	if !ok {
		return nil, false
	}
	return expandClosure(ref, closure, e.Node), true
}

func (c *GraphCache) setForward(ref *types.Ref, g *types.DepGraph) error {
	return c.setForwardOf(ref.RepoUID, ref.AssetPath, ref.ObjectPath(), g)
}

func (c *GraphCache) setForwardOf(repoUID, assetPath, objectPath string, g *types.DepGraph) error {
	closure, node := normalizeClosure(repoUID, assetPath, objectPath, g)
	b, err := json.Marshal(closure)
	if err != nil {
		return err
	}
	key := fsutil.HashBytes(b)[:16]
	c.Closures[key] = closure
	c.Forward[objectPath] = &forwardEntry{Closure: key, Node: node}
	return nil
}

func (c *GraphCache) dropUnreferencedClosures() {
	used := make(map[string]bool, len(c.Forward))
	for _, e := range c.Forward {
		used[e.Closure] = true
	}
	for key := range c.Closures {
		if !used[key] {
			delete(c.Closures, key)
		}
	}
}

// GetDependencies returns the dependency closure for ref's object. It is a pure READ:
// /!\ it will refreseh the cash if needed but won't write on disk.
// to update and write a dep graph cache, use: CacheDependencies
func GetDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) (*types.DepGraph, error) {
	cached, err := cachedClosures(ctx, opctx, dbClient, []*types.Ref{ref})
	if err != nil {
		return nil, err
	}
	if cached[0] != nil {
		return cached[0], nil // HIT — index lookup + cache read, no JSON.
	}
	// MISS build from truth IN MEMORY, do not persist
	// (only the owning asset's Finish writes the cache, under its own lock).
	return buildDependencies(ctx, opctx, dbClient, ref)
}

// CacheDependencies refresh/build ref's closure from the source of truth and
// writes it into the asset's cache file
func CacheDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) (*types.DepGraph, error) {
	graphs, err := cacheDependencies(ctx, opctx, dbClient, ref)
	if err != nil {
		return nil, err
	}
	return graphs[0], nil
}

// -- OPERATION API : update the dep graph after a operation -----------------

// UpdateDepGraphForCommit materializes the new commit's forward closure, refreshes
// the branch head's, and records the commit's producer edges (produced-by on the
// products it captured). Source reverse edges are the live-branch index, owned by
// `source add`, not recorded per-commit.
func UpdateDepGraphForCommit(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	commitRef, branchRef *types.Ref,
) error {
	if _, err := cacheDependencies(ctx, opctx, dbClient, commitRef, branchRef); err != nil {
		return err
	}
	return recordProducerEdges(ctx, opctx, dbClient, commitRef)
}

// UpdateDepGraphForTag materializes the new tag's forward closure and records
// the producer edges that make the tagged products' produced-by resolve to this
// tag (the tag carries its own product deps).
func UpdateDepGraphForTag(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	tagRef *types.Ref,
) error {
	if _, err := CacheDependencies(ctx, opctx, dbClient, tagRef); err != nil {
		return err
	}
	return recordProducerEdges(ctx, opctx, dbClient, tagRef)
}

// UpdateDepGraphForDependency materializes the DEPENDENT object's forward closure
// and records the reverse edge on the target (+ marks the target's dependents
// stale). It returns the dependent's closure so the caller can present it. This
// is the single incremental edge-creation path for BOTH directions:
//   - `source add`  => Type=source,  Dependent = the consumer
//   - `product add` => Type=product, Dependent = the origin
func UpdateDepGraphForDependency(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	r UpdateDepGraphForDependencyRequest,
) (*types.DepGraph, error) {
	g, err := CacheDependencies(ctx, opctx, dbClient, r.Dependent)
	if err != nil {
		return nil, err
	}
	targetAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, r.Target, false)
	if err != nil {
		return g, err
	}
	if err := AddReverseEdge(
		r.Target.RepoPath, targetAsset.Data.AssetUID, r.Target.ObjectPath(),
		ReverseEntry{
			Type:    r.Type,
			Peer:    r.Dependent,
			Name:    r.Name,
			RefSpec: r.Spec,
			Commit:  r.Commit,
		},
	); err != nil {
		return g, err
	}
	if err := MarkDependentsStale(ctx, opctx, dbClient, r.Target); err != nil {
		return g, err
	}
	return g, nil
}

type UpdateDepGraphForDependencyRequest struct {
	Dependent *types.Ref // the consumer (source) or the origin (product)
	Target    *types.Ref
	Spec      *types.Ref
	Name      string
	Type      types.AssetDependencyType
	Commit    string // dependent's underlying commit id (source); "" for product
}

// CheckSourceAddNoCycle checks that adding a source won't create a cycle.
// /!\ it will refreseh the cash if needed but won't write on disk.
// to update and write a dep graph cache, use: CacheDependencies
func CheckSourceAddNoCycle(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	consumer, target *types.Ref,
) error {
	g, err := GetDependencies(ctx, opctx, dbClient, target)
	if err != nil {
		return err
	}
	return g.CheckAddSourceCycle(consumer, target)
}

// -- FILE LOCAL -------------------------------------------------------------

func buildDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	root *types.Ref,
) (*types.DepGraph, error) {
	g := types.NewDepGraph()

	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, root, false)
	if err != nil {
		return nil, err
	}
	deps, node, err := dependenciesForRef(asset.Data, root)
	if err != nil {
		return nil, err
	}
	g.AddNode(root, node)

	var children []*types.Ref
	for _, dep := range deps {
		if dep.Type == types.AssetDependencySource {
			children = append(children, dep.RefResolved)
		}
	}
	cached, err := cachedClosures(ctx, opctx, dbClient, children)
	if err != nil {
		return nil, err
	}
	childGraphs := make(map[*types.Ref]*types.DepGraph, len(children))
	for i, child := range children {
		childGraphs[child] = cached[i]
	}

	for name, dep := range deps {
		switch dep.Type {
		case types.AssetDependencySource:
			child := dep.RefResolved
			if err := g.Connect(root, child, dep.RefSpec, name, dep.Type); err != nil {
				return nil, err
			}
			childG := childGraphs[child]
			if childG == nil {
				if childG, err = buildDependencies(ctx, opctx, dbClient, child); err != nil {
					return nil, err
				}
			}
			g.Merge(childG)
		case types.AssetDependencyProduct:
			provider := productProvider(root, dep)
			if provider != nil {
				if err := addProductTargetNode(ctx, opctx, dbClient, g, provider); err != nil {
					return nil, err
				}
			}
			if err := g.Connect(root, provider, dep.RefSpec, name, dep.Type); err != nil {
				return nil, err
			}
		}
	}
	return g, nil
}

func productProvider(root *types.Ref, dep *types.AssetDependency) *types.Ref {
	// if refResolved is nil: no product was produced!!
	if dep.RefResolved != nil {
		return dep.RefResolved
	}
	if root.RefType == types.RefTypeBranch {
		return dep.RefSpec
	}
	return nil
}

func addProductTargetNode(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	g *types.DepGraph,
	target *types.Ref,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, target, false)
	if err != nil {
		return err
	}
	_, node, err := dependenciesForRef(asset.Data, target)
	if err != nil {
		return err
	}
	g.AddNode(target, node)
	return nil
}

// dependenciesForRef returns, for an object: its direct dependencies and its
// graph node
func dependenciesForRef(
	a *types.Asset,
	ref *types.Ref,
) (types.AssetDependencies, types.DepGraphNode, error) {
	switch ref.RefType {
	case types.RefTypeBranch:
		c, err := GetBranchCommit(a, ref.BranchName)
		if err != nil {
			return nil, types.DepGraphNode{}, err
		}
		return c.Dependencies, types.DepGraphNode{
			PayloadFile: c.Content,
			Author:      c.Author,
			Timestamp:   c.Timestamp,
		}, nil
	case types.RefTypeCommit:
		c, err := GetCommit(a, ref.CommitID)
		if err != nil {
			return nil, types.DepGraphNode{}, err
		}
		return c.Dependencies, types.DepGraphNode{
			PayloadFile: c.Content,
			Author:      c.Author,
			Timestamp:   c.Timestamp,
		}, nil
	case types.RefTypeTag:
		tag, _, err := GetTag(a, ref)
		if err != nil {
			return nil, types.DepGraphNode{}, err
		}
		c, err := GetCommit(a, tag.Commit)
		if err != nil {
			return nil, types.DepGraphNode{}, err
		}
		deps := c.Dependencies
		if len(tag.Dependencies) > 0 {
			merged := make(types.AssetDependencies, len(deps)+len(tag.Dependencies))
			maps.Copy(merged, deps)
			maps.Copy(merged, tag.Dependencies) // product overrides win
			deps = merged
		}
		return deps, types.DepGraphNode{
			PayloadFile: c.Content,
			Author:      tag.Author,
			Timestamp:   tag.Timestamp,
		}, nil
	}
	return nil, types.DepGraphNode{}, nil
}

// cacheDependencies builds the closures of refs, objects of one asset, and writes them in one go.
func cacheDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	refs ...*types.Ref,
) ([]*types.DepGraph, error) {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, refs[0], false)
	if err != nil {
		return nil, err
	}
	graphs := make([]*types.DepGraph, len(refs))
	firstDeps, _, err := dependenciesForRef(asset.Data, refs[0])
	if err != nil {
		return nil, err
	}
	for i, ref := range refs {
		if i > 0 {
			if deps, node, err := dependenciesForRef(asset.Data, ref); err == nil && reflect.DeepEqual(deps, firstDeps) {
				closure, _ := normalizeClosure(refs[0].RepoUID, refs[0].AssetPath, refs[0].ObjectPath(), graphs[0])
				graphs[i] = expandClosure(ref, closure, node)
				continue
			}
		}
		g, err := buildDependencies(ctx, opctx, dbClient, ref)
		if err != nil {
			return nil, err
		}
		graphs[i] = g
	}

	cachePath := pathDepGraph(refs[0].RepoPath, asset.Data.AssetUID)

	cache, err := readGraphCache(cachePath, refs[0])
	if err != nil {
		return nil, err
	}
	if cache == nil {
		cache = newGraphCache()
	}
	for i, ref := range refs {
		if err := cache.setForward(ref, graphs[i]); err != nil {
			return nil, newErrDBInternal(err, "could not encode dep graph closure")
		}
	}
	cache.dropUnreferencedClosures()

	if err := fsutil.NewJSONHandlerFromPath(cachePath, cache).Write(); err != nil {
		return nil, newErrDBInternal(err, "could not write dep graph cache")
	}
	return graphs, nil
}

// readGraphCache reads the cache file of owner's asset. Forward closures in the former layout (one
// full closure per object) are converted, so the cache is not lost.
// cachedClosures reads the cached closures of refs, in parallel: each is a small file read, bound by the
// filesystem's latency. A ref with no cached closure gets nil.
func cachedClosures(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	refs []*types.Ref,
) ([]*types.DepGraph, error) {
	paths := make([]string, len(refs))
	for i, ref := range refs {
		idx, err := dbClient.GetTreeIndex(ctx, opctx, ref.RepoPath)
		if err != nil {
			return nil, err
		}
		if entry, ok := idx.PathToID[ref.AssetPath]; ok && entry.Type == types.TreeNodeTypeAsset && entry.AssetUID != "" {
			paths[i] = pathDepGraph(ref.RepoPath, entry.AssetUID)
		}
	}
	out := make([]*types.DepGraph, len(refs))
	errs := make([]error, len(refs))
	var wg sync.WaitGroup
	for i, path := range paths {
		if path == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache, err := readGraphCache(path, refs[i])
			if err != nil {
				errs[i] = err
				return
			}
			if cache != nil {
				out[i], _ = cache.forward(refs[i])
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func readGraphCache(path string, owner *types.Ref) (*GraphCache, error) {
	b, err := os.ReadFile(path)
	if fsutil.IsNotExist(err) {
		return nil, nil // not present yet = cache miss, not an error.
	}
	if err != nil {
		return nil, newErrDBInternal(err, "could not read dep graph cache")
	}
	var file struct {
		Closures map[string]*types.DepGraph `json:"closures"`
		Forward  map[string]json.RawMessage `json:"forward"`
		Reverse  map[string]*types.DepGraph `json:"reverse"`
	}
	if err := json.Unmarshal(b, &file); err != nil {
		return nil, newErrDBInternal(err, "could not read dep graph cache")
	}
	cache := newGraphCache()
	maps.Copy(cache.Closures, file.Closures)
	cache.Reverse = file.Reverse
	for obj, raw := range file.Forward {
		var e forwardEntry
		if json.Unmarshal(raw, &e) == nil && e.Closure != "" {
			if cache.Closures[e.Closure] != nil {
				cache.Forward[obj] = &e
			}
			continue
		}
		var former types.DepGraph
		if json.Unmarshal(raw, &former) != nil {
			continue
		}
		if err := cache.setForwardOf(owner.RepoUID, owner.AssetPath, obj, &former); err != nil {
			return nil, newErrDBInternal(err, "could not convert dep graph cache")
		}
	}
	return cache, nil
}

func normalizeClosure(repoUID, assetPath, objectPath string, g *types.DepGraph) (*types.DepGraph, types.DepGraphNode) {
	var node types.DepGraphNode
	closure := &types.DepGraph{Nodes: make(map[types.RepoUID]map[types.AssetPath]map[types.ObjectPath]types.DepGraphNode)}
	for ru, byAsset := range g.Nodes {
		for ap, byObj := range byAsset {
			for op, n := range byObj {
				if ru == repoUID && ap == assetPath && op == objectPath {
					node = n
					continue
				}
				if closure.Nodes[ru] == nil {
					closure.Nodes[ru] = make(map[types.AssetPath]map[types.ObjectPath]types.DepGraphNode)
				}
				if closure.Nodes[ru][ap] == nil {
					closure.Nodes[ru][ap] = make(map[types.ObjectPath]types.DepGraphNode)
				}
				closure.Nodes[ru][ap][op] = n
			}
		}
	}
	for _, e := range g.Edges {
		if e.Consumer != nil && e.Consumer.RepoUID == repoUID && e.Consumer.AssetPath == assetPath &&
			e.Consumer.ObjectPath() == objectPath {
			e.Consumer = nil
		}
		closure.Edges = append(closure.Edges, e)
	}
	slices.SortFunc(closure.Edges, func(a, b types.DependencyGraphEdge) int {
		return strings.Compare(closureEdgeKey(a), closureEdgeKey(b))
	})
	return closure, node
}

func expandClosure(root *types.Ref, closure *types.DepGraph, node types.DepGraphNode) *types.DepGraph {
	g := types.NewDepGraph()
	g.Merge(&types.DepGraph{Nodes: closure.Nodes})
	g.AddNode(root, node)
	for _, e := range closure.Edges {
		if e.Consumer == nil {
			e.Consumer = root
		}
		g.Edges = append(g.Edges, e)
	}
	return g
}

func closureEdgeKey(e types.DependencyGraphEdge) string {
	ref := func(r *types.Ref) string {
		if r == nil {
			return ""
		}
		return r.RepoUID + ":" + r.RelativePath()
	}
	return ref(e.Consumer) + "\x00" + ref(e.Provider) + "\x00" + ref(e.RefSpec) + "\x00" + e.Name + "\x00" + string(e.Type)
}

func pathDepGraph(repoPath, assetUID string) string {
	return fsutil.PathOS(
		repoPath,
		".vit", "cache", "depgraph",
		assetUID[:2], assetUID[2:]+".json",
	)
}
