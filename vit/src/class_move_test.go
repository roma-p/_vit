package vit

import (
	"os"
	"path/filepath"
	"testing"

	"vit/internal/types"
)

// A snapshot takes the files a class moves out of the branch into its presentation, a folder whole when all
// its files are moved: no copy, the same file as the commit's, read-only; the branch is clean.
func TestASnapshotTakesTheMovedFilesOutOfTheBranch(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")
	fx := env.branch("seq10/fx")

	status := must(env.client.Status(ctx(), fx))
	if len(status.Files) != 1 || status.Files[0].Path != "img/beauty.0001.exr" || status.Files[0].Type != types.FileChangeAdded {
		t.Fatalf("a new render: %+v, want it added", status.Files)
	}
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "render"})).String
	if _, err := os.Stat(filepath.Join(ws, "img")); !os.IsNotExist(err) {
		t.Errorf("the renders' folder is still on the branch: %v", err)
	}
	info, err := os.Stat(filepath.Join(snapshot, "img", "beauty.0001.exr"))
	if err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Errorf("the snapshot's render: %v (%v), want it read-only", info, err)
	}
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Errorf("the branch is changed after the snapshot: %+v", status)
	}
}

// A commit holds the moved files of its branch only: the next commit without new renders has none, the
// earlier ones keep theirs, and a new render is a change.
func TestACommitHoldsTheMovedFilesOfItsBranchOnly(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	fx := env.branch("seq10/fx")
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")
	first := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "renders"})).String

	writeFile(t, filepath.Join(ws, "scene.ma"), "edited")
	second := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "scene"})).String
	if _, err := os.Stat(filepath.Join(second, "img")); !os.IsNotExist(err) {
		t.Errorf("the next commit inherits the renders: %v", err)
	}

	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v2")
	if status := must(env.client.Status(ctx(), fx)); !status.HasChange() {
		t.Fatal("a new render is no change")
	}
	third := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "re-render"})).String
	for snapshot, want := range map[string]string{first: "v1", third: "v2"} {
		if got, err := os.ReadFile(filepath.Join(snapshot, "img", "beauty.0001.exr")); err != nil || string(got) != want {
			t.Errorf("%s holds %q (%v), want %s", snapshot, got, err, want)
		}
	}
}

// In a folder holding moved files and others, the moved files leave the branch one by one and the others
// stay; the snapshot has both.
func TestAMixedFolderLosesItsMovedFilesOnly(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}, {Pattern: "img/notes.txt", Class: types.DefaultClass}})
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")
	writeFile(t, filepath.Join(ws, "img", "notes.txt"), "notes")

	snapshot := must(env.client.Snapshot(ctx(), env.branch("seq10/fx"), types.SnapshotRequest{Message: "render"})).String
	if _, err := os.Stat(filepath.Join(ws, "img", "beauty.0001.exr")); !os.IsNotExist(err) {
		t.Errorf("the render is still on the branch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "img", "notes.txt")); err != nil {
		t.Errorf("the notes left the branch: %v", err)
	}
	for _, name := range []string{"beauty.0001.exr", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(snapshot, "img", name)); err != nil {
			t.Errorf("the snapshot lacks %s: %v", name, err)
		}
	}
}

// The tag of a changed branch snapshots it first: its renders leave the branch too.
func TestATagOfAChangedBranchTakesItsMovedFilesOut(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")

	tag := must(env.client.Tag(ctx(), env.branch("seq10/fx"), types.TagRequest{Family: "review"})).String
	if _, err := os.Stat(filepath.Join(ws, "img")); !os.IsNotExist(err) {
		t.Errorf("the renders are still on the branch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tag, "img", "beauty.0001.exr")); err != nil {
		t.Errorf("the tag lacks the render: %v", err)
	}
}

// A new branch has no moved file, made from a branch or from a snapshot: they live in commits. It keeps the
// ignored files of a source branch, and is clean.
func TestANewBranchHasNoMovedFile(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove, "cache_volatile": types.PolicyIgnore},
		types.ClassRules{{Pattern: "img", Class: "image"}, {Pattern: "cache", Class: "cache_volatile"}})
	fx := env.branch("seq10/fx")
	writeFile(t, filepath.Join(ws, "img", "beauty.0001.exr"), "v1")
	must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "render"}))
	writeFile(t, filepath.Join(ws, "cache", "sim.bgeo"), "sim")

	fromBranch := must(env.client.Branch(ctx(), fx, types.BranchRequest{Names: []string{"wip"}})).StringList[0]
	fromCommit := must(env.client.Branch(ctx(), env.abs("seq10/fx")+"@commit="+env.headCommitID("seq10/fx"), types.BranchRequest{Names: []string{"retake"}})).StringList[0]
	for _, branch := range []string{fromBranch, fromCommit} {
		if _, err := os.Stat(filepath.Join(branch, "img")); !os.IsNotExist(err) {
			t.Errorf("%s has the renders: %v", branch, err)
		}
		if _, err := os.Stat(filepath.Join(branch, "scene.ma")); err != nil {
			t.Errorf("%s lacks the scene: %v", branch, err)
		}
	}
	if _, err := os.Stat(filepath.Join(fromBranch, "cache", "sim.bgeo")); err != nil {
		t.Errorf("the branch made from a branch lacks the ignored file: %v", err)
	}
	for _, name := range []string{"wip", "retake"} {
		if status := must(env.client.Status(ctx(), env.abs("seq10/fx")+"@branch="+name)); status.HasChange() {
			t.Errorf("the new branch %s is changed: %+v", name, status)
		}
	}
}

// An asset added from a source with files its classes move has them in its first commit, not on its
// branches.
func TestAnAddPutsTheMovedFilesOfItsSourceInTheFirstCommitOnly(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "image", types.PolicyMove))
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.ma"), "scene")
	writeFile(t, filepath.Join(src, "img", "beauty.0001.exr"), "v1")
	rules := types.ClassRules{{Pattern: "img", Class: "image"}}
	base := must(env.client.Add(ctx(), env.abs("seq10/fx"), types.AddRequest{Src: src, Classes: rules, Branches: []string{"wip"}})).String

	for _, branch := range []string{base, filepath.Join(filepath.Dir(base), "branch-wip")} {
		if _, err := os.Stat(filepath.Join(branch, "img")); !os.IsNotExist(err) {
			t.Errorf("%s has the renders: %v", branch, err)
		}
	}
	snapshots, err := filepath.Glob(filepath.Join(env.abs("seq10/fx"), "snapshots", "*"))
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("the first commit's presentation: %v (%v)", snapshots, err)
	}
	if got, err := os.ReadFile(filepath.Join(snapshots[0], "img", "beauty.0001.exr")); err != nil || string(got) != "v1" {
		t.Errorf("the first commit's render: %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(src, "img", "beauty.0001.exr")); err != nil || string(got) != "v1" {
		t.Errorf("the source was changed: %q (%v)", got, err)
	}
	if status := must(env.client.Status(ctx(), env.branch("seq10/fx"))); status.HasChange() {
		t.Errorf("the new asset's branch is changed: %+v", status)
	}
}

// A moved file still on the branch that is the very file of the last commit (a snapshot that died before
// taking it out) is no change; a new file written over its name is one.
func TestAMovedFileThatIsTheLastCommitsIsNoChange(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"image": types.PolicyMove},
		types.ClassRules{{Pattern: "img", Class: "image"}})
	fx := env.branch("seq10/fx")
	render := filepath.Join(ws, "img", "beauty.0001.exr")
	writeFile(t, render, "v1")
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "render"})).String

	if err := os.MkdirAll(filepath.Dir(render), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(snapshot, "img", "beauty.0001.exr"), render); err != nil {
		t.Fatal(err)
	}
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Fatalf("the last commit's render left on the branch is a change: %+v", status)
	}
	if err := os.Remove(render); err != nil {
		t.Fatal(err)
	}
	writeFile(t, render, "v2")
	if status := must(env.client.Status(ctx(), fx)); !status.HasChange() {
		t.Fatal("a new render over the last commit's is no change")
	}
}
