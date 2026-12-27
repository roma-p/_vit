package vit

import (
	"os"
	"path/filepath"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// A file a class moves is hard linked into the commit, not copied, and made read-only: the branch's file is
// the commit's, so the branch is clean after the snapshot.
func TestAMovedFileIsLinkedIntoTheCommit(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	render := filepath.Join(ws, "img", "beauty.0001.exr")
	writeFile(t, render, "v1")
	fx := env.branch("seq10/fx")

	status := must(env.client.Status(ctx(), fx))
	if len(status.Files) != 1 || status.Files[0].Path != "img/beauty.0001.exr" || status.Files[0].Type != types.FileChangeAdded {
		t.Fatalf("a new render: %+v, want it added", status.Files)
	}
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "render"})).String
	if !fsutil.IsSameFile(render, filepath.Join(snapshot, "img", "beauty.0001.exr")) {
		t.Error("the snapshot's render is not the branch's file")
	}
	if info, err := os.Stat(render); err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Errorf("the render committed is still writable: %v (%v)", info.Mode(), err)
	}
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Errorf("the branch is changed after the snapshot: %+v", status)
	}
}

// A commit inherits no moved file: one the branch no longer has is no change, and the next commit is
// without it; one the branch still has is kept; a new render is a change.
func TestACommitHoldsTheMovedFilesOfItsBranchOnly(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	fx := env.branch("seq10/fx")
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")
	writeFile(t, filepath.Join(ws, "img", "beauty.0002.exr"), "v1")
	first := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "renders"})).String

	if err := os.Remove(filepath.Join(ws, "img", "beauty.0002.exr")); err != nil {
		t.Fatal(err)
	}
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Fatalf("a render gone from the branch is a change: %+v", status)
	}
	writeFile(t, filepath.Join(ws, "scene.ma"), "edited")
	second := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "scene"})).String
	if _, err := os.Stat(filepath.Join(second, "img", "beauty.0002.exr")); !os.IsNotExist(err) {
		t.Errorf("the next commit inherits a render the branch no longer has: %v", err)
	}
	if _, err := os.Stat(filepath.Join(second, "img", "beauty.0001.exr")); err != nil {
		t.Errorf("the next commit lacks the render the branch still has: %v", err)
	}
	if _, err := os.Stat(filepath.Join(first, "img", "beauty.0002.exr")); err != nil {
		t.Errorf("the first commit lost its render: %v", err)
	}

	if err := os.Remove(filepath.Join(ws, "img", "beauty.0001.exr")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v2")
	status := must(env.client.Status(ctx(), fx))
	if len(status.Files) != 1 || status.Files[0].Path != "img/beauty.0001.exr" {
		t.Fatalf("a new render over an old one: %+v, want it a change", status.Files)
	}
	third := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "re-render"})).String
	if got, err := os.ReadFile(filepath.Join(third, "img", "beauty.0001.exr")); err != nil || string(got) != "v2" {
		t.Errorf("the re-render's commit holds %q (%v), want v2", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(second, "img", "beauty.0001.exr")); err != nil || string(got) != "v1" {
		t.Errorf("the earlier commit's render became %q (%v), want v1", got, err)
	}
}
