package vit_test

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"vit"
	"vit/internal/types"
)

// A client keeps the tree index between its operations: the second one does not read the index file.
func TestAClientKeepsTheTreeIndexBetweenItsOperations(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.Ls(ctx, env.abs("shot/anim"), types.LsRequest{}))
	indexFile := filepath.Join(env.repoPath, ".vit", "cache", "tree_index.json")
	if err := os.Remove(indexFile); err != nil {
		t.Fatal(err)
	}

	must(env.Ls(ctx, env.abs("shot/anim"), types.LsRequest{}))

	if _, err := os.Stat(indexFile); !os.IsNotExist(err) {
		t.Fatal("the second operation read or rebuilt the index file")
	}
}

// What another client (another process) adds is seen by the next operation of a client that keeps its
// tree index.
func TestAClientSeesTheAssetsAnotherOneAdds(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.Ls(ctx, env.abs("shot/anim"), types.LsRequest{}))
	other := must(vit.NewClient(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil))

	must(other.Add(ctx, env.abs("shot/lgt"), types.AddRequest{Src: env.fileSrc("lgt.ma", "L")}))

	must(env.Ls(ctx, env.abs("shot/lgt"), types.LsRequest{}))
}

// The operations of one client run in parallel, each on its version of the tree index.
func TestTheOperationsOfAClientRunInParallel(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := range 8 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := env.Add(ctx, env.abs(fmt.Sprintf("shot/sh%02d/lgt", i)), types.AddRequest{Src: env.fileSrc("lgt.ma", "L")})
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := env.Ls(ctx, env.abs("shot/anim"), types.LsRequest{})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		must(env.Ls(ctx, env.abs(fmt.Sprintf("shot/sh%02d/lgt", i)), types.LsRequest{}))
	}
}
