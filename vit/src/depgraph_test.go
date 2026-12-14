package vit_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vit"
	"vit/internal/types"
)

func depGraphCacheFiles(t *testing.T, repo string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repo, ".vit", "store", "docs", "*", "depgraph_*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// keptObjects lists the objects whose closure a dep graph cache file keeps.
func keptObjects(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cache struct {
		Forward map[string]json.RawMessage `json:"forward"`
	}
	if err := json.Unmarshal(b, &cache); err != nil {
		t.Fatal(err)
	}
	var objects []string
	for object := range cache.Forward {
		objects = append(objects, object)
	}
	return objects
}

// assetUIDOf finds the uid of an asset in the tree index rows [id, type, path, asset uid].
func assetUIDOf(t *testing.T, repo, assetPath string) string {
	t.Helper()
	for _, row := range treeIndexRows(t, repo) {
		r := row.([]any)
		if r[2] == assetPath {
			return r[3].(string)
		}
	}
	t.Fatalf("%s not in the tree index", assetPath)
	return ""
}

// The closure of a branch moves: it is never kept, only commits and tags are.
func TestTheClosureOfABranchIsNeverKept(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("asset/rig"), "rig"))
	must(env.Tag(ctx, env.branchRef("shot/anim"), types.TagRequest{Family: "publish", Message: "v1"}))
	must(env.Ls(ctx, env.branchRef("shot/anim"), types.LsRequest{}))

	files := depGraphCacheFiles(t, env.repoPath)
	if len(files) == 0 {
		t.Fatal("no closure kept for the commit and the tag")
	}
	for _, f := range files {
		for _, object := range keptObjects(t, f) {
			if strings.HasPrefix(object, "@branch=") {
				t.Fatalf("%s keeps the closure of a branch: %s", f, object)
			}
		}
	}
}

// A closure kept for a branch is not read: the branch shows what its asset says, not the cache.
func TestAClosureKeptForABranchIsNotRead(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("asset/rig"), "rig"))
	uid := assetUIDOf(t, env.repoPath, "shot/anim")
	stale := `{"closures":{"empty":{"nodes":{},"edges":[]}},"forward":{"@branch=base":{"closure":"empty","node":{}}}}`
	path := filepath.Join(env.repoPath, ".vit", "store", "docs", uid[:2], "depgraph_"+uid+".json")
	if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
		t.Fatal(err)
	}

	deps := must(env.Ls(ctx, env.branchRef("shot/anim"), types.LsRequest{})).Object.Dependencies
	if deps == nil || len(deps.Edges) != 1 {
		t.Fatalf("the branch shows the stale closure: %+v", deps)
	}
}

// The closure of a version is kept in the cache file of its asset by the first command that reads it.
func TestTheClosureOfAVersionIsKeptByItsFirstRead(t *testing.T) {
	env := newVitEnv(t)
	must(env.Add(ctx, env.abs("asset/rig"), types.AddRequest{Src: env.fileSrc("rig.ma", "R")}))
	must(env.Add(ctx, env.abs("shot/anim"), types.AddRequest{Src: env.fileSrc("anim.ma", "A")}))
	must(env.SourceAdd(ctx, env.branchRef("shot/anim"), env.branchRef("asset/rig"), "rig"))
	must(env.Tag(ctx, env.branchRef("shot/anim"), types.TagRequest{Family: "publish", Message: "v1"}))
	for _, f := range depGraphCacheFiles(t, env.repoPath) {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}

	command := must(vit.NewClient(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil))

	must(command.Ls(ctx, env.abs("shot/anim")+"@tag=publish@name=001", types.LsRequest{}))

	uid := assetUIDOf(t, env.repoPath, "shot/anim")
	path := filepath.Join(env.repoPath, ".vit", "store", "docs", uid[:2], "depgraph_"+uid+".json")
	if objects := keptObjects(t, path); len(objects) != 1 || !strings.HasPrefix(objects[0], "@tag=publish@name=") {
		t.Fatalf("kept after the first read: %v", objects)
	}
}
