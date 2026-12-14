package opcontext

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/cache"
	"vit/internal/types"
)

// The nodes an operation creates go to its own copy of the tree index, copied once: another operation of
// the same client, sharing its version, does not see them.
func TestANodeCreatedGoesToTheCopyOfTheOperation(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cache.InitTreeIndex(repo); err != nil {
		t.Fatal(err)
	}
	caches := cache.NewClientCaches()
	creating := &OperationContext{caches: caches, usedTreeIndexes: map[string]*opTreeIndex{}}
	reading := &OperationContext{caches: caches, usedTreeIndexes: map[string]*opTreeIndex{}}
	read, err := reading.TreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}

	var copies []*cache.TreeIndex
	for _, path := range []string{"s20", "s20/sh010"} {
		edited, err := creating.TreeIndexToEdit(context.Background(), repo)
		if err != nil {
			t.Fatal(err)
		}
		edited.AddPath(path, path, types.TreeNodeTypeDir)
		copies = append(copies, edited)
	}
	if copies[0] != copies[1] {
		t.Fatal("the index was copied again at the second node")
	}

	own, err := creating.TreeIndex(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.PathToID) != 0 || len(own.PathToID) != 2 {
		t.Fatalf("the reading operation sees %v, the creating one %v", read.PathToID, own.PathToID)
	}
}
