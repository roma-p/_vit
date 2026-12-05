package types

type StoreKind string

const (
	StoreKindTreeNode    StoreKind = "treenode"
	StoreKindAsset       StoreKind = "asset"
	StoreKindContent     StoreKind = "content"
	StoreKindPointer     StoreKind = "pointer"
	StoreKindRefs        StoreKind = "refs"
	StoreKindDepGraph    StoreKind = "depgraph"
	StoreKindReverseEdge StoreKind = "rdeps"
	StoreKindMeta        StoreKind = "meta"
)

var StoreKinds = []StoreKind{
	StoreKindTreeNode,
	StoreKindAsset,
	StoreKindContent,
	StoreKindPointer,
	StoreKindRefs,
	StoreKindDepGraph,
	StoreKindReverseEdge,
	StoreKindMeta,
}

// StoreGroup is the 2 digit hexa named directory that store data.
type StoreGroup string

// Store contains: tree nodes, asset defintion, and other docs:
// content nodes, pointer file, ref file and dependancy graph cache.
const (
	StoreGroupTree         StoreGroup = "tree"
	StoreGroupReverseEdges StoreGroup = "rdeps"
	StoreGroupDocs         StoreGroup = "docs"
)

var StoreGroups = []StoreGroup{StoreGroupTree, StoreGroupReverseEdges, StoreGroupDocs}

func (k StoreKind) Group() StoreGroup {
	switch k {
	case StoreKindTreeNode:
		return StoreGroupTree
	case StoreKindReverseEdge:
		return StoreGroupReverseEdges
	}
	return StoreGroupDocs
}
