package vit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func TestAttrSetAndLs(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")

	env.must(env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod", "dcc": "maya"}))

	if got := attrPairs(t, env, env.abs("seq20/sh010")); !slices.Equal(got, []string{"dcc=maya", "task=mod"}) {
		t.Fatalf("attrs = %v", got)
	}
}

func TestAttrRefusesAPathThatIsNotAnAsset(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	asset := env.abs("seq20/sh010")

	cases := []struct {
		name, path, hint string
	}{
		{"directory", env.abs("seq20"), "is a directory"},
		{"repo root", env.repoPath, "no asset at"},
		{"missing", env.abs("seq30"), "no asset at"},
		{"ref", env.branch("seq20/sh010"), "give the asset itself: " + asset},
		{"workspace", env.workspaces["seq20/sh010"], "give the asset itself: " + asset},
		{"file in workspace", filepath.Join(env.workspaces["seq20/sh010"], "f.txt"), "give the asset itself: " + asset},
	}
	for _, c := range cases {
		for op, err := range map[string]error{
			"set": second(env.client.AttrSet(ctx(), c.path, map[string]string{"task": "mod"})),
			"ls":  second(env.client.AttrLs(ctx(), c.path)),
		} {
			if !types.IsErrCode(err, types.ErrNotAnAsset) || !strings.Contains(err.Error(), c.hint) {
				t.Errorf("%s %s: want %s with %q, got %v", op, c.name, types.ErrNotAnAsset, c.hint, err)
			}
		}
	}
}

func TestAttrSetKeepsThePreviousValue(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")

	env.must(env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mdo"}))
	res, err := env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Attrs) != 1 || res.Attrs[0].Value != "mod" || res.Attrs[0].User == "" || res.Attrs[0].TS.IsZero() {
		t.Fatalf("result = %+v", res.Attrs)
	}

	a := readTreeNode(t, env, "seq20/sh010").Attr["task"]
	if a.Value != "mod" || len(a.History) != 1 || a.History[0].Value != "mdo" {
		t.Fatalf("task = %+v", a)
	}
}

func TestAttrRm(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	path := env.abs("seq20/sh010")
	env.must(env.client.AttrSet(ctx(), path, map[string]string{"task": "mod", "dcc": "maya"}))

	env.must(env.client.AttrRm(ctx(), path, []string{"task"}))

	if got := attrPairs(t, env, path); !slices.Equal(got, []string{"dcc=maya"}) {
		t.Fatalf("attrs = %v", got)
	}
	if a := readTreeNode(t, env, "seq20/sh010").Attr["task"]; !a.Removed || len(a.History) != 1 {
		t.Fatalf("task = %+v, want a tombstone", a)
	}
	for _, key := range []string{"task", "variant"} {
		if _, err := env.client.AttrRm(ctx(), path, []string{key}); !types.IsErrCode(err, types.ErrAttr) {
			t.Fatalf("rm %s: want %s, got %v", key, types.ErrAttr, err)
		}
	}
}

func TestAttrRejectsBadInput(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	path := env.abs("seq20/sh010")

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"invalid key", second(env.client.AttrSet(ctx(), path, map[string]string{"ta sk": "mod"})), types.ErrAttr},
		{"nothing to set", second(env.client.AttrSet(ctx(), path, nil)), types.ErrAttr},
		{"nothing to remove", second(env.client.AttrRm(ctx(), path, nil)), types.ErrAttr},
	}
	for _, c := range cases {
		if !types.IsErrCode(c.err, c.want) {
			t.Errorf("%s: want %s, got %v", c.name, c.want, c.err)
		}
	}
	if got := attrPairs(t, env, path); len(got) != 0 {
		t.Fatalf("a rejected call wrote attrs: %v", got)
	}
}

// An attr set rewrites its node without changing its path: the tree index file is not written again.
func TestAttrSetDoesNotRewriteTheTreeIndex(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.AttrLs(ctx(), env.abs("seq20/sh010")))
	indexPath := filepath.Join(env.repoPath, ".vit", "cache", "tree_index.json")
	before, err := os.Stat(indexPath)
	if err != nil {
		t.Fatal(err)
	}

	env.must(env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod"}))
	env.must(env.client.AttrLs(ctx(), env.abs("seq20/sh010")))

	after, err := os.Stat(indexPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("attr set rewrote the tree index (%v)", err)
	}
}

func TestAttrSetIsRecordedInTheLog(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod"}))
	env.must(env.client.AttrRm(ctx(), env.abs("seq20/sh010"), []string{"task"}))

	res, err := env.client.Log(ctx(), env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range res.Entries {
		if e.AssetPath == "seq20/sh010" && (e.Command == types.CommandAttrSet || e.Command == types.CommandAttrRm) {
			got = append(got, string(e.Command)+" "+e.Details)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"attr-rm -task", "attr-set task=mod"}) {
		t.Fatalf("log = %v", got)
	}
}

func TestAttrHistoryCarriesTheChanges(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	path := env.abs("seq20/sh010")
	env.must(env.client.AttrSet(ctx(), path, map[string]string{"task": "mod", "dcc": "maya"}))
	env.must(env.client.AttrRm(ctx(), path, []string{"task"}))
	nodeID := readTreeNode(t, env, "seq20/sh010").ID

	res, err := env.client.Log(ctx(), env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	want := map[types.VitCommand][]types.AttrChange{
		types.CommandAttrSet: {{Key: "dcc", Value: "maya"}, {Key: "task", Value: "mod"}},
		types.CommandAttrRm:  {{Key: "task", Removed: true}},
	}
	for _, e := range res.Entries {
		changes, ok := want[e.Command]
		if !ok {
			if e.NodeID != "" || e.Attrs != nil {
				t.Errorf("%s carries attr changes: %s %+v", e.Command, e.NodeID, e.Attrs)
			}
			continue
		}
		if e.NodeID != nodeID || !slices.Equal(e.Attrs, changes) {
			t.Errorf("%s: node %q attrs %+v, want %q %+v", e.Command, e.NodeID, e.Attrs, nodeID, changes)
		}
		delete(want, e.Command)
	}
	if len(want) != 0 {
		t.Fatalf("missing entries: %v", want)
	}
}

func TestAttrSetWritesOneLogEntry(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod"}))

	if got := rawAttrEntries(t, env); len(got) != 1 || got[0].Attrs[0].Value != "mod" {
		t.Fatalf("raw entries = %+v", got)
	}
}

func TestAttrSetFailsWhenTheLogCannotBeWritten(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.must(env.client.AttrLs(ctx(), env.abs("seq20/sh010")))
	logDir := filepath.Join(env.repoPath, ".vit", "history")
	if err := os.RemoveAll(logDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logDir, nil, 0o444); err != nil {
		t.Fatal(err)
	}

	if _, err := env.client.AttrSet(ctx(), env.abs("seq20/sh010"), map[string]string{"task": "mod"}); !types.IsErrCode(err, types.ErrHistoryInternal) {
		t.Fatalf("want %s, got %v", types.ErrHistoryInternal, err)
	}
	if err := os.Remove(logDir); err != nil {
		t.Fatal(err)
	}
	if got := attrPairs(t, env, env.abs("seq20/sh010")); len(got) != 0 {
		t.Fatalf("attrs written without a log entry: %v", got)
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func attrPairs(t *testing.T, env *locksEnv, path string) []string {
	t.Helper()
	res, err := env.client.AttrLs(ctx(), path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range res.Attrs {
		out = append(out, a.Key+"="+a.Value)
	}
	return out
}

func readTreeNode(t *testing.T, env *locksEnv, treePath string) *types.TreeNode {
	t.Helper()
	var node *types.TreeNode
	withCommitContext(t, env.client, env.branch(treePath), func(ctx context.Context, opctx *opcontext.OperationContext, _ *types.Ref) error {
		h, err := db.GetTreeNode(ctx, opctx, opctx.RepoPath(), treePath, false)
		if err != nil {
			return err
		}
		node = h.Data
		return nil
	})
	return node
}

func rawAttrEntries(t *testing.T, env *locksEnv) []types.HistoryEntry {
	t.Helper()
	entries, err := history.ReadAllSites(env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(entries, func(e types.HistoryEntry) bool {
		if e.IsOutcome() {
			return true
		}
		return e.Command != types.CommandAttrSet
	})
}

func second[T any](_ T, err error) error { return err }

func TestAddSetsTheAttributesOfTheNewAsset(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/sh010")
	env.must(env.client.AttrSet(ctx(), env.abs("seq10/sh010"), map[string]string{"task": "lay"}))
	if _, err := env.client.Query(ctx(), env.repoPath, types.QueryRequest{Eq: map[string]string{"task": "lay"}, Asset: true}); err != nil {
		t.Fatal(err)
	}

	src := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte("anim"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.must(env.client.Add(ctx(), env.abs("seq20/sh010"), types.AddRequest{Src: src, Attrs: map[string]string{"task": "anim", "seq": "20"}}))

	if got := attrPairs(t, env, env.abs("seq20/sh010")); !slices.Equal(got, []string{"seq=20", "task=anim"}) {
		t.Fatalf("attrs = %v", got)
	}
	res, err := env.client.Query(ctx(), env.repoPath, types.QueryRequest{Eq: map[string]string{"task": "anim"}, Asset: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 1 || res.Rows[0].Asset != "seq20/sh010" {
		t.Fatalf("the index misses the attributes of the add: %+v", res.Rows)
	}
	var adds []types.HistoryEntry
	entries, err := history.ReadAllSites(env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range history.DropOutcomes(entries) {
		if e.Command == types.CommandAdd && e.AssetPath == "seq20/sh010" {
			adds = append(adds, e)
		}
	}
	if len(adds) != 1 || adds[0].NodeID == "" || len(adds[0].Attrs) != 2 {
		t.Fatalf("add entries = %+v", adds)
	}
}

func TestAddWithoutAttributesRecordsAnIntentWithoutAttributes(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")

	entries, err := history.ReadAllSites(env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	intents := history.DropOutcomes(entries)
	if len(entries) != 2 || len(intents) != 1 {
		t.Fatalf("want an intent and its outcome: %+v", entries)
	}
	add := intents[0]
	if add.Command != types.CommandAdd || add.NodeID != "" || len(add.Attrs) != 0 || len(add.Changes) == 0 {
		t.Fatalf("intent = %+v", add)
	}
}

func TestAddRefusesAnInvalidAttributeKey(t *testing.T) {
	env := newLocksEnv(t)
	src := filepath.Join(t.TempDir(), "f.txt")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := env.client.Add(ctx(), env.abs("seq20/sh010"), types.AddRequest{Src: src, Attrs: map[string]string{"Ta sk": "anim"}})
	if !types.IsErrCode(err, types.ErrAttr) {
		t.Fatalf("want %s, got %v", types.ErrAttr, err)
	}
	if _, err := env.client.AttrLs(ctx(), env.abs("seq20/sh010")); err == nil {
		t.Fatal("the asset was created")
	}
}

// A tree node file gone while the operation's tree index still names it is a PathNotFound, not a raw
// read error.
func TestATreeNodeFileGoneDuringAnOperationIsPathNotFound(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")

	withCommitContext(t, env.client, env.branch("seq20/sh010"), func(ctx context.Context, opctx *opcontext.OperationContext, _ *types.Ref) error {
		idx, err := opctx.TreeIndex(ctx, opctx.RepoPath())
		if err != nil {
			return err
		}
		uid := idx.PathToID["seq20/sh010"].Data
		if err := os.Remove(fsutil.StorePath(opctx.RepoPath(), types.StoreKindTreeNode, uid, ".json")); err != nil {
			return err
		}

		_, err = db.GetTreeNode(ctx, opctx, opctx.RepoPath(), "seq20/sh010", false)

		if !types.IsErrCode(err, types.ErrPathNotFound) {
			t.Errorf("node file gone: %v, want %s", err, types.ErrPathNotFound)
		}
		return nil
	})
}

// An asset file gone while its tree node still names it is an internal error naming the asset, after the
// reads that let NFS show a file being replaced.
func TestAnAssetFileGoneIsAnInternalErrorNamingTheAsset(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")

	withCommitContext(t, env.client, env.branch("seq20/sh010"), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		node, err := db.GetTreeNode(ctx, opctx, opctx.RepoPath(), "seq20/sh010", false)
		if err != nil {
			return err
		}
		if err := os.Remove(fsutil.StorePath(opctx.RepoPath(), types.StoreKindAsset, node.Data.AssetID, ".json")); err != nil {
			return err
		}

		_, err = db.GetJSONAssetFromRef(ctx, opctx, ref, false)

		var verr *types.VitError
		isAssetNamed := errors.As(err, &verr) && verr.Name == types.ErrDBInternal && strings.Contains(err.Error(), "seq20/sh010")
		if !isAssetNamed {
			t.Errorf("asset file gone: %v", err)
		}
		return nil
	})
}
