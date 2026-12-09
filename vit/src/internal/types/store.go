package types

type StoreKind string

const (
	StoreKindTreeNode StoreKind = "treenode"
	StoreKindAsset    StoreKind = "asset"
	StoreKindContent  StoreKind = "content"
	StoreKindPointer  StoreKind = "pointer"
	StoreKindRefs     StoreKind = "refs"
	StoreKindDepGraph StoreKind = "depgraph"
	StoreKindMeta     StoreKind = "meta"
	StoreKindReader   StoreKind = "readers"
)

var StoreKinds = []StoreKind{
	StoreKindTreeNode,
	StoreKindAsset,
	StoreKindContent,
	StoreKindPointer,
	StoreKindRefs,
	StoreKindDepGraph,
	StoreKindMeta,
	StoreKindReader,
}

// StoreGroup is the 2 digit hexa named directory that store data.
type StoreGroup string

// Store contains: tree nodes, asset defintion, and other docs:
// content nodes, pointer file, ref file and dependancy graph cache.
const (
	StoreGroupTree    StoreGroup = "tree"
	StoreGroupDocs    StoreGroup = "docs"
	StoreGroupReaders StoreGroup = "readers"
)

var StoreGroups = []StoreGroup{StoreGroupTree, StoreGroupDocs, StoreGroupReaders}

func (k StoreKind) Group() StoreGroup {
	switch k {
	case StoreKindTreeNode:
		return StoreGroupTree
	case StoreKindReader:
		return StoreGroupReaders
	}
	return StoreGroupDocs
}
