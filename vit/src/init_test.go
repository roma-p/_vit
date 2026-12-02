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
