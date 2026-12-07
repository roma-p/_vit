package vit_test

import (
	"os"
	"path/filepath"
	"testing"

	"vit/internal/types"
)

func TestInitRefusesWithACodePerCase(t *testing.T) {
	env := newVitEnv(t)
	outside := t.TempDir()
	taken := filepath.Join(outside, "taken")
	if err := os.Mkdir(taken, 0o755); err != nil {
		t.Fatal(err)
	}

	_, err := env.InitRepo(ctx, taken)
	assertErrCode(t, err, types.ErrPathTaken)
	_, err = env.InitRepo(ctx, filepath.Join(outside, "missing", "repo"))
	assertErrCode(t, err, types.ErrPathNotFound)
	_, err = env.InitRepo(ctx, env.abs("inner"))
	assertErrCode(t, err, types.ErrNestedRepo)
}

// A new repo starts with its tree and attribute indexes written, up to date with its empty history.
func TestInitWritesTheIndexes(t *testing.T) {
	env := newVitEnv(t)
	for _, index := range []string{"tree_index.json", filepath.Join("attrindex", "_build.json")} {
		if _, err := os.Stat(filepath.Join(env.repoPath, ".vit", "cache", index)); err != nil {
			t.Errorf("%s: %v", index, err)
		}
	}
}
