package transaction

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// scanForConflicts checks every tid against the in-progress transactions of its OWN
// repo (tids are grouped by repo, so a multi-repo transaction is validated across
// all involved repos). Conflict rules:
//   - an Attr tid conflicts with a TreeChanged on its node or an ancestor, never
//     with one on a descendant;
//   - a TreeChanged tid conflicts with ANY other overlapping transaction;
//   - an edit (Commit/Branch/Tag/Attr) conflicts with another edit on the SAME object.
func scanForConflicts(tids []TransactionID, token string) error {
	byRepo := map[string][]TransactionID{}
	for i := range tids {
		p := tids[i].Ref.RepoPath
		byRepo[p] = append(byRepo[p], tids[i])
	}

	for repoPath, group := range byRepo {
		existing, err := scanExistingTransactions(repoPath, group, token)
		if err != nil {
			return err
		}
		for _, t := range group {
			for i := range existing {
				e := &existing[i]
				if e.Ref != nil && checkConflict(t, *e) {
					return newConflictErrorFromRef(t.Ref, e)
				}
			}
		}
	}
	return nil
}

// -- FILE LOCAL -------------------------------------------------------------

func checkConflict(t, e TransactionID) bool {
	if !pathsOverlap(t.Ref.AssetPath, e.Ref.AssetPath) {
		return false
	}
	if isNodeEdit(t.Operation) && e.Operation == TransactionTreeChanged {
		return isAncestorOrSelf(e.Ref.AssetPath, t.Ref.AssetPath)
	}
	if isNodeEdit(e.Operation) && t.Operation == TransactionTreeChanged {
		return isAncestorOrSelf(t.Ref.AssetPath, e.Ref.AssetPath)
	}
	if isNodeEdit(t.Operation) || isNodeEdit(e.Operation) {
		return t.Operation == e.Operation && t.Ref.AssetPath == e.Ref.AssetPath && t.Ref.ObjectPath() == e.Ref.ObjectPath()
	}
	if t.Operation == TransactionTreeChanged || e.Operation == TransactionTreeChanged {
		return true
	}
	return t.Ref.AssetPath == e.Ref.AssetPath && t.Ref.ObjectPath() == e.Ref.ObjectPath()
}

// isNodeEdit check is an existing asset or object is beeing edited. Meaning: no attr change or meta change.
// an snapshot / tag / branch is not considered an edit (we create objects, we don't edit them)
func isNodeEdit(op TransactionOperation) bool {
	return op == TransactionAttr || op == TransactionMeta
}

// scanExistingTransactions reads the shards where a transaction conflicting with tids can be: those
// of their ancestors (a shard holds one path shallower than the shard depth, or every path under a
// prefix of that depth), and, for a path shallower than the depth, every shard under it.
func scanExistingTransactions(repoPath string, tids []TransactionID, ownToken string) ([]TransactionID, error) {
	shards, err := conflictShards(repoPath, tids)
	if err != nil {
		return nil, err
	}
	found := make([][]TransactionID, len(shards))
	err = fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(shards)), func(i int) error {
		var rerr error
		found[i], rerr = readShard(repoPath, shardDir(repoPath, shards[i]), ownToken)
		return rerr
	})
	if err != nil {
		return nil, newErrTransactionScan(err)
	}
	return slices.Concat(found...), nil
}

func conflictShards(repoPath string, tids []TransactionID) ([]string, error) {
	seen := map[string]bool{}
	var shallow []string
	for _, t := range tids {
		p := t.Ref.AssetPath
		for n := range min(types.PathDepth(p), types.TransactionShardDepth) + 1 {
			seen[types.PathPrefix(p, n)] = true
		}
		if types.PathDepth(p) < types.TransactionShardDepth {
			shallow = append(shallow, strings.Trim(p, "/"))
		}
	}
	if len(shallow) > 0 {
		entries, err := os.ReadDir(transactionRoot(repoPath))
		if err != nil && !fsutil.IsNotExist(err) {
			return nil, newErrTransactionScan(err)
		}
		for _, e := range entries {
			prefix, ok := types.TransactionShardOfName(e.Name())
			if !ok || !e.IsDir() {
				continue
			}
			for _, p := range shallow {
				if p == "" || isAncestorOrSelf(p, prefix) {
					seen[prefix] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(seen)), nil
}

// readShard lists the transactions of a shard, reaping those their owner stopped keeping alive.
func readShard(repoPath, dir, ownToken string) ([]TransactionID, error) {
	entries, err := os.ReadDir(dir)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tids []TransactionID
	var now time.Time
	for _, entry := range entries {
		if entry.IsDir() || types.TransactionFileToken(entry.Name()) == ownToken {
			continue
		}
		if info, err := entry.Info(); err == nil {
			if now.IsZero() {
				now = fsutil.NowOn(dir, info)
			}
			if now.Sub(info.ModTime()) > fsutil.LockAcquireTimeout {
				path := fsutil.PathOS(dir, entry.Name())
				if stale, _ := fsutil.IsStaleAt(path, now, fsutil.LockAcquireTimeout); stale {
					_ = os.Remove(path)
					continue
				}
			}
		}
		tid, err := newTransactionIDFromName(repoPath, entry.Name())
		if err != nil {
			continue
		}
		tids = append(tids, *tid)
	}
	return tids, nil
}

func transactionRoot(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "transaction")
}

func shardDir(repoPath, prefix string) string {
	return fsutil.PathOS(transactionRoot(repoPath), types.TransactionShardName(prefix))
}

func newErrTransactionScan(err error) error {
	return types.NewInternalVitError(
		types.ErrTransactionFailed, err,
		[]string{"failed to read transaction directory"},
		nil,
	)
}

// pathsOverlap returns true if a is a prefix of b, b is a prefix of a,
// or they are equal. Prefix checks use "/" boundary to avoid
// "foo/bar" matching "foo/barbaz".
func pathsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	return strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func isAncestorOrSelf(anc, p string) bool {
	return anc == p || strings.HasPrefix(p, anc+"/")
}

func newConflictErrorFromRef(ref *types.Ref, existing *TransactionID) error {
	return types.NewVitError(
		types.ErrTransactionConflict,
		[]string{
			fmt.Sprintf("conflict with in-progress operation (%s) on: %s",
				existing.Operation, existing.Ref.AssetPath),
		},
		[]any{
			"ref", ref.RelativePath(),
			"existingOperation", existing.Operation,
			"existingAssetPath", existing.Ref.AssetPath,
		},
	)
}
