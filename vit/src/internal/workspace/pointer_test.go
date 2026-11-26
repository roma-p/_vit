package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"vit/internal/fsutil"
	"vit/internal/types"
)

func presentAt(t *testing.T, repo, rel string, ref *types.Ref) {
	t.Helper()
	if err := writePointer(context.Background(), fsutil.NewJSONHandlerPool(), repo, filepath.Join(repo, rel), ref); err != nil {
		t.Fatal(err)
	}
}

func resolves(t *testing.T, repo string, ref *types.Ref) (string, bool) {
	t.Helper()
	rel, ok, err := ResolveWorkspacePathFromRef(repo, ref)
	if err != nil {
		t.Fatal(err)
	}
	return rel, ok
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

	lie := func(w map[string]string) { w[a.ObjectPath()] = "sh010/anim/snapshots/snapshot-b" }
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

func TestRemovePointerRemovesItsReversePointer(t *testing.T) {
	repo := t.TempDir()
	rr := &types.RepoRef{UID: "repo", Path: repo}
	a := types.NewRefCommit(rr, "sh010/anim", "aaaa")
	presentAt(t, repo, "sh010/anim/snapshots/snapshot-a", a)

	if err := RemovePointer(context.Background(), repo, filepath.Join(repo, "sh010/anim/snapshots/snapshot-a")); err != nil {
		t.Fatal(err)
	}
	if _, ok := resolves(t, repo, a); ok {
		t.Fatal("still resolves")
	}
	reverse, err := fsutil.NewJSONHandlerFromFile[RefPointers](refPointersPath(repo, a.AssetPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reverse.Data.Workspaces[a.ObjectPath()]; ok {
		t.Fatalf("reverse entry left: %v", reverse.Data.Workspaces)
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
			if err := writePointer(context.Background(), fsutil.NewJSONHandlerPool(), repo, ws, refs[i]); err != nil {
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
