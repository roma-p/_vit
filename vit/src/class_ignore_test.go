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
