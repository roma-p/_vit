package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func presentAt(t *testing.T, repo, rel string, ref *types.Ref) {
	t.Helper()
	if err := writePointer(context.Background(), fsutil.NewJSONHandlerPool(), repo, master(repo), filepath.Join(repo, rel), ref); err != nil {
		t.Fatal(err)
	}
}

func resolves(t *testing.T, repo string, ref *types.Ref) (string, bool) {
	t.Helper()
	var noOpctxOnMaster *opcontext.OperationContext
	path, ok, err := ResolveWorkspacePathFromRef(noOpctxOnMaster, repo, ref)
	if err != nil || !ok {
		return "", ok
	}
	rel, err := fsutil.RelInternal(repo, path)
	if err != nil {
		t.Fatal(err)
	}
	return rel, ok
}

func master(repo string) types.Mount {
	return types.Mount{Name: types.MasterMount, Path: repo}
}

func TestEveryPresentedObjectResolvesToItsWorkspace(t *testing.T) {
	repo := t.TempDir()
	rr := &types.RepoRef{UID: "repo", Path: repo}
	branch := types.NewRefBranch(rr, "sh010/anim", "base")
	tag := types.NewRefTag(rr, "sh010/anim", "review", "001", "site")
	presentAt(t, repo, "sh010/anim/branches/branch-base", branch)
	presentAt(t, repo, "sh010/anim/tags/review/review-001", tag)
	var commits []*types.Ref
	for i := range 50 {
		c := types.NewRefCommit(rr, "sh010/anim", fsutil.GenerateUID(8))
		presentAt(t, repo, filepath.ToSlash(filepath.Join("sh010/anim/snapshots", "snapshot-"+c.CommitID)), c)
		if i%10 == 0 {
			commits = append(commits, c)
		}
	}

	for _, ref := range append([]*types.Ref{branch, tag}, commits...) {
		rel, ok := resolves(t, repo, ref)
		if !ok {
			t.Fatalf("%s not found", ref.ObjectPath())
		}
		h, err := fsutil.NewJSONHandlerFromFile[Pointer](pointerPath(repo, rel))
		if err != nil || !sameObject(&h.Data.Ref, ref) {
			t.Fatalf("%s resolved to %s", ref.ObjectPath(), rel)
		}
	}
	if _, ok := resolves(t, repo, types.NewRefCommit(rr, "sh010/anim", "neverpresented")); ok {
		t.Fatal("an unpresented commit resolved")
	}
}

func TestAReversePointerIsCheckedAgainstItsPointer(t *testing.T) {
	repo := t.TempDir()
	rr := &types.RepoRef{UID: "repo", Path: repo}
	a := types.NewRefCommit(rr, "sh010/anim", "aaaa")
	b := types.NewRefCommit(rr, "sh010/anim", "bbbb")
	presentAt(t, repo, "sh010/anim/snapshots/snapshot-a", a)
	presentAt(t, repo, "sh010/anim/snapshots/snapshot-b", b)

	lie := func(r *RefPointers) { r.Workspaces[a.ObjectPath()] = "sh010/anim/snapshots/snapshot-b" }
	if err := editRefPointers(context.Background(), repo, a.AssetPath, lie); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolves(t, repo, a); ok {
		t.Fatal("resolved through a reverse pointer naming another object's workspace")
	}

	if err := os.Remove(pointerPath(repo, "sh010/anim/snapshots/snapshot-b")); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolves(t, repo, b); ok {
		t.Fatal("resolved without its pointer")
	}
}

func TestConcurrentPresentationsOfOneAssetAllResolve(t *testing.T) {
	repo := t.TempDir()
	rr := &types.RepoRef{UID: "repo", Path: repo}
	refs := make([]*types.Ref, 20)
	done := make(chan struct{})
	for i := range refs {
		refs[i] = types.NewRefCommit(rr, "sh010/anim", fsutil.GenerateUID(8))
		go func() {
			defer func() { done <- struct{}{} }()
			ws := filepath.Join(repo, "sh010/anim/snapshots/snapshot-"+refs[i].CommitID)
			if err := writePointer(context.Background(), fsutil.NewJSONHandlerPool(), repo, master(repo), ws, refs[i]); err != nil {
				t.Error(err)
			}
		}()
	}
	for range refs {
		<-done
	}
	for _, ref := range refs {
		if _, ok := resolves(t, repo, ref); !ok {
			t.Fatalf("%s lost", ref.ObjectPath())
		}
	}
}

// A workspace file that cannot be read is an error, not an object without a workspace: a snapshot then
// says why instead of "untracked". An asset never presented is absent at once, with no retry.
func TestAnUnreadableWorkspaceFileIsAnError(t *testing.T) {
	repo := t.TempDir()
	rr := &types.RepoRef{UID: "repo", Path: repo}
	branch := types.NewRefBranch(rr, "sh010/anim", "base")
	var noOpctxOnMaster *opcontext.OperationContext

	start := time.Now()
	_, ok, err := ResolveWorkspacePathFromRef(noOpctxOnMaster, repo, types.NewRefBranch(rr, "sh020/anim", "base"))
	if ok || err != nil || time.Since(start) > 50*time.Millisecond {
		t.Errorf("an asset never presented: ok %v, err %v, in %s; want absent at once", ok, err, time.Since(start))
	}

	presentAt(t, repo, "sh010/anim/branches/branch-base", branch)
	rel, _ := resolves(t, repo, branch)
	for label, path := range map[string]string{
		"its pointer":  pointerPath(repo, rel),
		"its pointers": refPointersPath(repo, branch.AssetPath),
	} {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, ok, err := ResolveWorkspacePathFromRef(noOpctxOnMaster, repo, branch)
		if ok || !types.IsErrCode(err, types.ErrWorkspaceInternal) {
			t.Errorf("%s unreadable: ok %v, err %v; want %s", label, ok, err, types.ErrWorkspaceInternal)
		}
		if err := os.WriteFile(path, original, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
