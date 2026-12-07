package fsutil

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"vit/internal/types"
)

func TestReadJSONConfirmedSeesAFileBackMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.json")
	if v, err := ReadJSONConfirmed[map[string]string](path, 1); v != nil || err != nil {
		t.Fatalf("single read = %v %v", v, err)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		_ = os.WriteFile(path, []byte(`{"a":"b"}`), 0o644)
	}()
	v, err := ReadJSONConfirmed[map[string]string](path, 3)
	if err != nil || v == nil || (*v)["a"] != "b" {
		t.Fatalf("confirmed read = %v %v", v, err)
	}
}

func TestReadStoreObjectsTellsTheObjectsReadFromThoseGone(t *testing.T) {
	repo := t.TempDir()
	for _, id := range []string{"aa01", "bb02"} {
		if err := NewJSONHandlerFromPath(StorePath(repo, types.StoreKindTreeNode, id, ".json"), &testData{Name: id}).Write(); err != nil {
			t.Fatal(err)
		}
	}

	read, gone, err := ReadStoreObjects[testData](context.Background(), repo, types.StoreKindTreeNode, []string{"aa01", "cc03", "bb02"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != 2 || read["aa01"].Name != "aa01" || read["bb02"].Name != "bb02" || !slices.Equal(gone, []string{"cc03"}) {
		t.Fatalf("read %v, gone %v", read, gone)
	}
}
