package history

import (
	"slices"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// ChangesSince reads the history after cursor and returns the store objects of the given kinds that
// intents changed, to read again, with the cursor a cache keeps along with what it read:
//   - an aborted intent is skipped;
//   - an intent without outcome may still be writing: its objects are returned, but the cursor of its
//     stream stays before it until its outcome comes, or until it is older than LockAcquireTimeout on
//     the server clock (its writer died);
//   - an intent changing none of the kinds asked never holds the cursor.
func ChangesSince(repoPath string, cursor Cursor, kinds ...types.StoreKind) (*Changes, error) {
	located, next, err := ReadSinceAt(repoPath, cursor)
	if err != nil {
		return nil, err
	}
	outcomes := outcomesOf(located)
	clock := intentClock{repoPath: repoPath}
	held := map[string]bool{}
	seen := map[types.StoreChange]bool{}
	var objects []types.StoreChange
	for _, l := range located {
		e := l.Entry
		if e.IsOutcome() {
			continue
		}
		changes := changesOfKinds(e, kinds)
		if len(changes) == 0 {
			continue
		}
		outcome, hasOutcome := outcomes[e.UID]
		isAborted := hasOutcome && outcome.Aborted != ""
		if isAborted {
			continue
		}
		isPending := !hasOutcome && clock.isRecent(e.Timestamp)
		if isPending && !held[l.Stream] {
			held[l.Stream] = true
			next[l.Stream] = l.At
		}
		for _, c := range changes {
			if seen[c] {
				continue
			}
			seen[c] = true
			objects = append(objects, c)
		}
	}
	return &Changes{Objects: objects, Next: next, Read: len(located)}, nil
}

// Changes is what ChangesSince found: the objects to read again, once each, the cursor to keep, and how
// many entries were read.
type Changes struct {
	Objects []types.StoreChange
	Next    Cursor
	Read    int
}

// -- FILE LOCAL -------------------------------------------------------------

func changesOfKinds(e types.HistoryEntry, kinds []types.StoreKind) []types.StoreChange {
	var changes []types.StoreChange
	for _, c := range e.Changes {
		isAsked := slices.Contains(kinds, c.Kind)
		if !isAsked {
			continue
		}
		changes = append(changes, c)
	}
	return changes
}

// outcomesOf maps the uid of each intent to its outcome, among the entries read.
func outcomesOf(located []Located) map[string]types.HistoryEntry {
	outcomes := map[string]types.HistoryEntry{}
	for _, l := range located {
		e := l.Entry
		switch {
		case e.Done != "":
			outcomes[e.Done] = e
		case e.Aborted != "":
			outcomes[e.Aborted] = e
		}
	}
	return outcomes
}

// intentClock tells whether an intent is recent, on the server clock its entries are dated with. The
// clock is probed only when an intent without outcome asks.
type intentClock struct {
	repoPath string
	now      time.Time
}

func (c *intentClock) isRecent(t time.Time) bool {
	if c.now.IsZero() {
		c.now = fsutil.NowAt(fsutil.PathOS(c.repoPath, ".vit"))
	}
	return c.now.Sub(t) < fsutil.LockAcquireTimeout
}
