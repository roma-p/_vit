package transaction

import (
	"slices"
	"testing"

	"vit/internal/types"
)

// The IDs of a transaction are factored: a duplicate goes, and so does an ID on or under a path whose
// tree the transaction changes; nothing else goes, nothing wider comes.
func TestTransactionIDsAreFactored(t *testing.T) {
	tree := func(path string) TransactionID {
		return newTransactionID(TransactionTreeChanged, types.NewRefEmpty("/repo", path))
	}
	on := func(op TransactionOperation, path string) TransactionID {
		return newTransactionID(op, &types.Ref{RepoPath: "/repo", AssetPath: path, RefType: types.RefTypeBranch, BranchName: "base"})
	}
	other := newTransactionID(TransactionTreeChanged, types.NewRefEmpty("/other", "seq10"))
	cases := []struct {
		label     string
		tids      []TransactionID
		wantKeeps []TransactionID
	}{
		{"a duplicate goes", []TransactionID{on(TransactionBranch, "seq10/lgt"), on(TransactionBranch, "seq10/lgt")}, []TransactionID{on(TransactionBranch, "seq10/lgt")}},
		{"an add and a source added to it", []TransactionID{tree("seq10/lgt"), on(TransactionBranch, "seq10/lgt"), on(TransactionBranch, "seq10/anim")}, []TransactionID{tree("seq10/lgt"), on(TransactionBranch, "seq10/anim")}},
		{"a tree change covers what is under it, in any order", []TransactionID{on(TransactionAttr, "seq10/sh010/lgt"), tree("seq10"), tree("seq10/sh010")}, []TransactionID{tree("seq10")}},
		{"a tree change does not cover above it", []TransactionID{tree("seq10/lgt"), on(TransactionAttr, "seq10")}, []TransactionID{tree("seq10/lgt"), on(TransactionAttr, "seq10")}},
		{"a sibling with a shared prefix stays", []TransactionID{tree("seq10/lgt"), on(TransactionBranch, "seq10/lgt2")}, []TransactionID{tree("seq10/lgt"), on(TransactionBranch, "seq10/lgt2")}},
		{"another repo stays", []TransactionID{tree("seq10"), other}, []TransactionID{tree("seq10"), other}},
		{"two edits of one object stay", []TransactionID{on(TransactionBranch, "seq10/lgt"), on(TransactionCommit, "seq10/lgt")}, []TransactionID{on(TransactionBranch, "seq10/lgt"), on(TransactionCommit, "seq10/lgt")}},
		{"200 fine locks stay 200", fineLocks(200), fineLocks(200)},
	}
	for _, c := range cases {
		got := mergeTIDs(c.tids)
		if !slices.EqualFunc(got, c.wantKeeps, sameTID) {
			t.Errorf("%s: kept %v, want %v", c.label, encodeAll(got), encodeAll(c.wantKeeps))
		}
	}
}

// Factoring is safe: an operation that conflicts with an ID that went still conflicts with one kept.
func TestFactoredTransactionIDsProtectAsMuch(t *testing.T) {
	paths := []string{"seq10", "seq10/sh010", "seq10/sh010/lgt", "seq10/sh010/lgt2", "seq20/sh010/anim"}
	ops := []TransactionOperation{TransactionTreeChanged, TransactionCommit, TransactionBranch, TransactionTag, TransactionAttr, TransactionMeta}
	var all []TransactionID
	for _, path := range paths {
		for _, op := range ops {
			ref := &types.Ref{RepoPath: "/repo", AssetPath: path, RefType: types.RefTypeBranch, BranchName: "base"}
			if op == TransactionTreeChanged {
				ref = types.NewRefEmpty("/repo", path)
			}
			all = append(all, newTransactionID(op, ref))
		}
	}
	for i := range all {
		for j := range all {
			tids := []TransactionID{all[i], all[j]}
			kept := mergeTIDs(tids)
			for _, x := range all {
				conflictedBefore := slices.ContainsFunc(tids, func(t TransactionID) bool { return checkConflict(x, t) })
				conflictsAfter := slices.ContainsFunc(kept, func(t TransactionID) bool { return checkConflict(x, t) })
				if conflictedBefore && !conflictsAfter {
					t.Errorf("%v factored to %v: %s no longer conflicts", encodeAll(tids), encodeAll(kept), x.Encode())
				}
			}
		}
	}
}

func fineLocks(n int) []TransactionID {
	tids := make([]TransactionID, n)
	for i := range tids {
		tids[i] = newTransactionID(TransactionBranch, &types.Ref{RepoPath: "/repo", AssetPath: "seq10/sh" + string(rune('a'+i%26)) + string(rune('a'+i/26)), RefType: types.RefTypeBranch, BranchName: "base"})
	}
	return tids
}

func sameTID(a, b TransactionID) bool {
	return a.Ref.RepoPath == b.Ref.RepoPath && a.Operation == b.Operation && a.Encode() == b.Encode()
}

func encodeAll(tids []TransactionID) []string {
	out := make([]string, len(tids))
	for i, t := range tids {
		out[i] = t.Ref.RepoPath + ":" + t.Encode()
	}
	return out
}
