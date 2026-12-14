package db

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// GraphCache is the per-asset dep-graph cache file: the closure of each commit and named tag of the
// asset, every object it reads transitively (A->B->C...), not only its direct dependencies. Such a
// closure goes through pinned versions only, so it never changes: an entry is never invalidated. The
// closure of a branch or of a floating tag moves and is never kept. Closures are stored once, by
// content: an object's closure with the object itself left out (its own node, and nil as the consumer
// of its direct edges), so the objects of an asset that share their dependencies share one closure.
type GraphCache struct {
	Closures map[string]*types.DepGraph `json:"closures,omitempty"`
	Forward  map[string]*forwardEntry   `json:"forward"`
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
	objectPath := ref.ObjectPath()
	closure, node := normalizeClosure(ref.RepoUID, ref.AssetPath, objectPath, g)
	b, err := json.Marshal(closure)
	if err != nil {
		return err
	}
	key := fsutil.HashBytes(b)[:16]
	c.Closures[key] = closure
	c.Forward[objectPath] = &forwardEntry{Closure: key, Node: node}
	return nil
}

// GetDependencies returns the dependency closure of ref's object. The closure of a commit or of a named
// tag is read from the cache of its asset, or built and kept there by the first read that does not find
// it. The closure of a branch or of a floating tag moves: it is built each time, from the asset and the
// kept closures of the versions it reads.
func GetDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
) (*types.DepGraph, error) {
	isMoving := ref.IsMutable()
	if isMoving {
		return buildDependencies(ctx, opctx, dbClient, ref)
	}
	cached, err := cachedClosures(ctx, opctx, dbClient, []*types.Ref{ref})
	if err != nil {
		return nil, err
	}
	if cached[0] != nil {
		return cached[0], nil
	}
	g, err := buildDependencies(ctx, opctx, dbClient, ref)
	if err != nil {
		return nil, err
	}
	err = keepClosure(ctx, opctx, dbClient, ref, g)
	if err != nil && dbClient.Logger != nil {
		dbClient.Logger.Debug("dep graph closure not kept", "ref", ref.RelativePath(), "err", err)
	}
	return g, nil
}

// CheckSourceAddNoCycle checks that adding a source won't create a cycle.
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
				if childG, err = GetDependencies(ctx, opctx, dbClient, child); err != nil {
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

// keepClosure writes the closure of a commit or a named tag into the cache of its asset. Two processes
// keeping closures at once may lose one: it is built again on the next read, never wrong.
func keepClosure(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	ref *types.Ref,
	g *types.DepGraph,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
	if err != nil {
		return err
	}
	cachePath := pathDepGraph(ref.RepoPath, asset.Data.AssetUID)
	cache, err := readGraphCache(cachePath)
	if err != nil {
		return err
	}
	if cache == nil {
		cache = newGraphCache()
	}
	if err := cache.setForward(ref, g); err != nil {
		return newErrDBInternal(err, "could not encode dep graph closure")
	}
	if err := fsutil.NewJSONHandlerFromPath(cachePath, cache).Write(); err != nil {
		return newErrDBInternal(err, "could not write dep graph cache")
	}
	opctx.Caches().Closures.Keep(ref, g)
	return nil
}

// cachedClosures returns the cached closures of refs: those the client kept, then the others from their
// cache files, read in parallel (each is a small file read, bound by the filesystem's latency) and kept by
// the client. A ref with no cached closure gets nil.
func cachedClosures(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	refs []*types.Ref,
) ([]*types.DepGraph, error) {
	out := make([]*types.DepGraph, len(refs))
	paths := make([]string, len(refs))
	for i, ref := range refs {
		kept, isKept := opctx.Caches().Closures.Get(ref)
		if isKept {
			out[i] = kept
			continue
		}
		idx, err := opctx.TreeIndex(ctx, ref.RepoPath)
		if err != nil {
			return nil, err
		}
		if entry, ok := idx.PathToID[ref.AssetPath]; ok && entry.Type == types.TreeNodeTypeAsset && entry.AssetUID != "" {
			paths[i] = pathDepGraph(ref.RepoPath, entry.AssetUID)
		}
	}
	errs := make([]error, len(refs))
	var wg sync.WaitGroup
	for i, path := range paths {
		if path == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cache, err := readGraphCache(path)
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
	for i, path := range paths {
		isReadFromFile := path != "" && out[i] != nil
		if isReadFromFile {
			opctx.Caches().Closures.Keep(refs[i], out[i])
		}
	}
	return out, nil
}

// readGraphCache reads the cache file of owner's asset. Forward closures in the former layout (one
// full closure per object) are converted, so the cache is not lost.
func readGraphCache(path string) (*GraphCache, error) {
	b, err := os.ReadFile(path)
	if fsutil.IsNotExist(err) {
		return nil, nil // not present yet = cache miss, not an error.
	}
	if err != nil {
		return nil, newErrDBInternal(err, "could not read dep graph cache")
	}
	cache := newGraphCache()
	if err := json.Unmarshal(b, cache); err != nil {
		return nil, newErrDBInternal(err, "could not read dep graph cache")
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
		return r.Key()
	}
	return ref(e.Consumer) + "\x00" + ref(e.Provider) + "\x00" + ref(e.RefSpec) + "\x00" + e.Name + "\x00" + string(e.Type)
}

func pathDepGraph(repoPath, assetUID string) string {
	return fsutil.StorePath(repoPath, types.StoreKindDepGraph, assetUID, ".json")
}
