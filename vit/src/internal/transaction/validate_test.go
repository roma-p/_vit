package transaction

import (
	"os"
	"path/filepath"
	"testing"

	"vit/internal/types"
)

func TestCheckConflict(t *testing.T) {
	cases := []struct {
		a, b TransactionID
		want bool
	}{
		{tid(TransactionAttr, "seq/010"), tid(TransactionAttr, "seq/010"), true},
		{tid(TransactionAttr, "seq/010"), tid(TransactionAttr, "seq/020"), false},
		{tid(TransactionAttr, "seq/010"), branchTid("seq/010", "base"), false},
		{tid(TransactionAttr, "seq/010"), tid(TransactionTreeChanged, "seq/010"), true},
		{tid(TransactionAttr, "seq/010"), tid(TransactionTreeChanged, "seq"), true},
		{tid(TransactionAttr, "seq/010"), tid(TransactionTreeChanged, "seq/010/sh020"), false},
		{tid(TransactionAttr, "seq/010"), tid(TransactionTreeChanged, "seq/0100"), false},
		{tid(TransactionTreeChanged, "seq"), branchTid("seq/010", "base"), true},
		{tid(TransactionTreeChanged, "seq"), tid(TransactionTreeChanged, "seq/010"), true},
		{metaTid("seq/010", "base"), metaTid("seq/010", "base"), true},
		{metaTid("seq/010", "base"), metaTid("seq/010", "wip"), false},
		{metaTid("seq/010", "base"), branchTid("seq/010", "base"), false},
		{metaTid("seq/010", "base"), tid(TransactionAttr, "seq/010"), false},
		{metaTid("seq/010", "base"), tid(TransactionTreeChanged, "seq"), true},
		{metaTid("seq/010", "base"), tid(TransactionTreeChanged, "seq/0100"), false},
		{branchTid("x", "base"), branchTid("x", "wip"), false},
		{branchTid("x", "base"), branchTid("x", "base"), true},
	}
	for _, c := range cases {
		if got := checkConflict(c.a, c.b); got != c.want {
			t.Errorf("checkConflict(%s, %s) = %v, want %v", c.a.Encode(), c.b.Encode(), got, c.want)
		}
		if got := checkConflict(c.b, c.a); got != c.want {
			t.Errorf("checkConflict(%s, %s) = %v, want %v", c.b.Encode(), c.a.Encode(), got, c.want)
		}
	}
}

func TestATransactionIsSeenAcrossShards(t *testing.T) {
	cases := []struct {
		running, ours TransactionID
		want          bool
	}{
		{tid(TransactionTreeChanged, "seq"), tid(TransactionAttr, "seq/s10/sh010/anim"), true},
		{tid(TransactionAttr, "seq/s10/sh010/anim"), tid(TransactionTreeChanged, "seq"), true},
		{tid(TransactionTreeChanged, "seq/s10/sh010"), tid(TransactionAttr, "seq/s10/sh010/anim"), true},
		{tid(TransactionAttr, "seq/s10/sh010/anim"), tid(TransactionTreeChanged, "seq/s10/sh010"), true},
		{tid(TransactionAttr, "seq/s20/sh010/anim"), tid(TransactionTreeChanged, "seq/s10"), false},
		{tid(TransactionTreeChanged, "lib"), tid(TransactionAttr, "seq/s10/sh010/anim"), false},
		{tid(TransactionTreeChanged, "seq/s20"), tid(TransactionTreeChanged, "seq"), true},
		{tid(TransactionTreeChanged, "lib/char"), tid(TransactionAttr, "lib/char/c01"), true},
		{tid(TransactionAttr, "lib/char/c01"), tid(TransactionTreeChanged, "lib"), true},
	}
	for _, c := range cases {
		repo := t.TempDir()
		for _, other := range []TransactionID{tid(TransactionAttr, "seq/s30/sh010/lgt"), tid(TransactionAttr, "lib/prop/p01")} {
			plant(t, repo, other, "bystander")
		}
		plant(t, repo, c.running, "running")
		ours := c.ours
		ours.Ref = types.NewRefEmpty(repo, ours.Ref.AssetPath)
		err := scanForConflicts([]TransactionID{ours}, "ours")
		if got := err != nil; got != c.want {
			t.Errorf("%s running, %s starting: conflict = %v (%v), want %v", c.running.Encode(), c.ours.Encode(), got, err, c.want)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

const conflictRepo = "/repo"

func tid(op TransactionOperation, path string) TransactionID {
	return newTransactionID(op, types.NewRefEmpty(conflictRepo, path))
}

func branchTid(path, branch string) TransactionID {
	return newTransactionID(TransactionBranch, types.NewRefBranch(&types.RepoRef{Path: conflictRepo}, path, branch))
}

func plant(t *testing.T, repo string, tid TransactionID, token string) {
	t.Helper()
	f := filepath.Join(shardDir(repo, types.TransactionShardPrefix(tid.Ref.AssetPath)), tid.fileName(token))
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func metaTid(assetPath, branch string) TransactionID {
	return newTransactionID(TransactionMeta, types.NewRefBranch(&types.RepoRef{Path: conflictRepo}, assetPath, branch))
}
