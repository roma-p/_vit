package vit

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"vit/internal/types"
)

// Files the class rules ignore stay on the branch and never enter a commit: they do not make the branch
// changed, a snapshot neither takes nor presents them, and branch add of the branch is not refused.
func TestIgnoredFilesStayOnTheBranchAndNeverEnterACommit(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"cache_volatile": types.PolicyIgnore},
		types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}})
	writeFile(t, filepath.Join(ws, "cache", "sim", "frame.0001.bgeo"), "sim")

	fx := env.branch("seq10/fx")
	if status := must(env.client.Status(ctx(), fx)); status.HasChange() {
		t.Fatalf("ignored files make the branch changed: %+v", status)
	}
	writeFile(t, filepath.Join(ws, "scene.ma"), "edited")
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "edited"})).String
	if _, err := os.Stat(filepath.Join(snapshot, "cache")); !os.IsNotExist(err) {
		t.Errorf("the snapshot presents the ignored files: %v", err)
	}
	if _, err := os.Stat(filepath.Join(snapshot, "scene.ma")); err != nil {
		t.Errorf("the snapshot lacks the scene: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "cache", "sim", "frame.0001.bgeo")); err != nil {
		t.Errorf("the branch lost its ignored files: %v", err)
	}
	writeFile(t, filepath.Join(ws, "cache", "sim", "frame.0002.bgeo"), "sim")
	must(env.client.Branch(ctx(), fx, types.BranchRequest{Names: []string{"wip"}}))
}

// A later rule takes back a folder under an ignored one: its files are versioned again.
func TestALaterRuleTakesBackAFolderUnderAnIgnoredOne(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"cache_volatile": types.PolicyIgnore},
		types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}, {Pattern: "cache/keep", Class: types.DefaultClass}})
	writeFile(t, filepath.Join(ws, "cache", "sim.bgeo"), "sim")
	writeFile(t, filepath.Join(ws, "cache", "keep", "a.txt"), "kept")

	status := must(env.client.Status(ctx(), env.branch("seq10/fx")))
	if len(status.Files) != 1 || status.Files[0].Path != "cache/keep/a.txt" {
		t.Fatalf("the changes: %+v, want cache/keep/a.txt only", status.Files)
	}
}

// A folder whose files are all ignored is not walked: an unreadable one does not fail status.
func TestAWhollyIgnoredFolderIsNotWalked(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs unix permissions, not root")
	}
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"cache_volatile": types.PolicyIgnore},
		types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}})
	writeFile(t, filepath.Join(ws, "cache", "sim.bgeo"), "sim")
	if err := os.Chmod(filepath.Join(ws, "cache"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(ws, "cache"), 0o755) })

	if status := must(env.client.Status(ctx(), env.branch("seq10/fx"))); status.HasChange() {
		t.Fatalf("an ignored folder makes the branch changed: %+v", status)
	}
}

// A file committed, then ignored once its class becomes ignore, is seen removed and left out of the next
// commit; the branch keeps it.
func TestAFileCommittedThenIgnoredLeavesTheNextCommit(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"cache_volatile": types.PolicyCopy},
		types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}})
	writeFile(t, filepath.Join(ws, "cache", "sim.bgeo"), "sim")
	fx := env.branch("seq10/fx")
	must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "with the cache"}))

	must(env.client.ClassAdd(ctx(), env.repoPath, "cache_volatile", types.PolicyIgnore))
	status := must(env.client.Status(ctx(), fx))
	if len(status.Files) != 1 || status.Files[0].Path != "cache/sim.bgeo" || status.Files[0].Type != types.FileChangeRemoved {
		t.Fatalf("the changes once ignored: %+v, want cache/sim.bgeo removed", status.Files)
	}
	snapshot := must(env.client.Snapshot(ctx(), fx, types.SnapshotRequest{Message: "cache ignored"})).String
	if _, err := os.Stat(filepath.Join(snapshot, "cache", "sim.bgeo")); !os.IsNotExist(err) {
		t.Errorf("the next commit still has the ignored file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws, "cache", "sim.bgeo")); err != nil {
		t.Errorf("the branch lost the ignored file: %v", err)
	}
}

// A branch made from a branch keeps the files its source's classes ignore, beside its last snapshot, and is
// clean; a branch made from a snapshot has none.
func TestABranchMadeFromABranchKeepsItsIgnoredFiles(t *testing.T) {
	env := newLocksEnv(t)
	ws := env.addWithClasses(t, map[string]types.VersioningPolicy{"cache_volatile": types.PolicyIgnore},
		types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}})
	writeFile(t, filepath.Join(ws, "cache", "sim.bgeo"), "sim")
	fx := env.branch("seq10/fx")

	fromBranch := must(env.client.Branch(ctx(), fx, types.BranchRequest{Names: []string{"wip"}})).StringList[0]
	if got, err := os.ReadFile(filepath.Join(fromBranch, "cache", "sim.bgeo")); err != nil || string(got) != "sim" {
		t.Errorf("the branch made from a branch lacks the ignored file: %q (%v)", got, err)
	}
	if status := must(env.client.Status(ctx(), env.abs("seq10/fx")+"@branch=wip")); status.HasChange() {
		t.Errorf("the branch made from a branch is changed: %+v", status)
	}

	head := env.headCommitID("seq10/fx")
	fromCommit := must(env.client.Branch(ctx(), env.abs("seq10/fx")+"@commit="+head, types.BranchRequest{Names: []string{"retake"}})).StringList[0]
	if _, err := os.Stat(filepath.Join(fromCommit, "cache")); !os.IsNotExist(err) {
		t.Errorf("a branch made from a snapshot has ignored files: %v", err)
	}
}

// An asset added from a source with files its classes ignore has them on its branches, not in its first
// commit.
func TestAnAddPutsTheIgnoredFilesOfItsSourceOnTheBranchesOnly(t *testing.T) {
	env := newLocksEnv(t)
	must(env.client.ClassAdd(ctx(), env.repoPath, "cache_volatile", types.PolicyIgnore))
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.ma"), "scene")
	writeFile(t, filepath.Join(src, "cache", "sim.bgeo"), "sim")
	rules := types.ClassRules{{Pattern: "cache", Class: "cache_volatile"}}
	base := must(env.client.Add(ctx(), env.abs("seq10/fx"), types.AddRequest{Src: src, Classes: rules, Branches: []string{"wip"}})).String

	wip := filepath.Join(filepath.Dir(base), "branch-wip")
	for _, branch := range []string{base, wip} {
		if _, err := os.Stat(filepath.Join(branch, "cache", "sim.bgeo")); err != nil {
			t.Errorf("%s lacks the ignored file: %v", branch, err)
		}
	}
	snapshots, err := filepath.Glob(filepath.Join(env.abs("seq10/fx"), "snapshots", "*"))
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("the first commit's presentation: %v (%v)", snapshots, err)
	}
	if _, err := os.Stat(filepath.Join(snapshots[0], "cache")); !os.IsNotExist(err) {
		t.Errorf("the first commit has the ignored file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(snapshots[0], "scene.ma")); err != nil {
		t.Errorf("the first commit lacks the scene: %v", err)
	}
	if status := must(env.client.Status(ctx(), env.branch("seq10/fx"))); status.HasChange() {
		t.Errorf("the new asset's branch is changed: %+v", status)
	}
}

// -- FILE LOCAL -------------------------------------------------------------

// addWithClasses declares classes, then adds seq10/fx (a scene.ma) with rules; it returns its workspace.
func (e *locksEnv) addWithClasses(t *testing.T, classes map[string]types.VersioningPolicy, rules types.ClassRules) string {
	t.Helper()
	for name, policy := range classes {
		must(e.client.ClassAdd(ctx(), e.repoPath, name, policy))
	}
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "scene.ma"), "scene")
	ws := must(e.client.Add(ctx(), e.abs("seq10/fx"), types.AddRequest{Src: src, Classes: rules})).String
	e.workspaces["seq10/fx"] = ws
	return ws
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}
