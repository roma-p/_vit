package cache

import (
	"sync"

	"vit/internal/types"
)

// Closures keeps, for a vit.Client, the dependency closures of the commits and named tags it read: they
// go through pinned versions only and never change, so they are never invalidated. Each is handed out as
// a copy, the caller being free to change it.
type Closures struct {
	mu    sync.Mutex
	byRef map[string]*types.DepGraph
}

func NewClosures() *Closures {
	return &Closures{byRef: map[string]*types.DepGraph{}}
}

// Get returns a copy of the closure kept for the object of ref, if any.
func (c *Closures) Get(ref *types.Ref) (*types.DepGraph, bool) {
	c.mu.Lock()
	g, isKept := c.byRef[ref.Key()]
	c.mu.Unlock()
	if !isKept {
		return nil, false
	}
	return g.Clone(), true
}

// Keep keeps a copy of the closure of the object of ref. Past KeptClosuresMax closures, the ones kept are
// forgotten first: a long-lived client stays bounded in memory, the closures are read again from their
// files.
func (c *Closures) Keep(ref *types.Ref, g *types.DepGraph) {
	kept := g.Clone()
	c.mu.Lock()
	defer c.mu.Unlock()
	isFull := len(c.byRef) >= KeptClosuresMax
	if isFull {
		c.byRef = map[string]*types.DepGraph{}
	}
	c.byRef[ref.Key()] = kept
}

// KeptClosuresMax is how many closures a client keeps at most.
var KeptClosuresMax = 4096
