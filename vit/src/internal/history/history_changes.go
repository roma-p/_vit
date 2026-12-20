package history

import (
	"slices"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// ChangesSince reads the history after cursor and returns the store objects of the given kinds that
// intents changed, to read again, with the cursor a cache keeps along with what it read: an intent still
// writing (intentsSince) has its objects returned, and holds the cursor of its stream until its outcome
// comes; an intent changing none of the kinds asked never holds the cursor.
func ChangesSince(repoPath string, cursor Cursor, kinds ...types.StoreKind) (*Changes, error) {
	hasKinds := func(e types.HistoryEntry) bool { return len(changesOfKinds(e, kinds)) > 0 }
	intents, next, read, err := intentsSince(repoPath, cursor, hasKinds)
	if err != nil {
		return nil, err
	}
	seen := map[types.StoreChange]bool{}
	var objects []types.StoreChange
	for _, in := range intents {
		for _, c := range changesOfKinds(in.entry, kinds) {
			if seen[c] {
				continue
			}
			seen[c] = true
			objects = append(objects, c)
		}
	}
	return &Changes{Objects: objects, Next: next, Read: read}, nil
}

// DoneSince reads the history after cursor and returns the intents whose change was written, with the
// cursor to keep. An intent still writing (intentsSince) is returned once done; the intents after it in its
// stream may then come again: a reader drops them by uid.
func DoneSince(repoPath string, cursor Cursor) ([]types.HistoryEntry, Cursor, error) {
	all := func(types.HistoryEntry) bool { return true }
	intents, next, _, err := intentsSince(repoPath, cursor, all)
	if err != nil {
		return nil, nil, err
	}
	var done []types.HistoryEntry
	for _, in := range intents {
		if !in.isPending {
			done = append(done, in.entry)
		}
	}
	return done, next, nil
}

// Changes is what ChangesSince found: the objects to read again, once each, the cursor to keep, and how
// many entries were read.
type Changes struct {
	Objects []types.StoreChange
	Next    Cursor
	Read    int
}

// Head is the end of the history a cache can take as its cursor: the end of every stream, but held
// before an intent whose outcome has not come yet, as ChangesSince holds it, since its write may land
// after the cache read the store. Only the last two segments of each stream are read.
func Head(repoPath string) (Cursor, error) {
	start, err := tailCursor(repoPath, 2)
	if err != nil {
		return nil, err
	}
	changes, err := ChangesSince(repoPath, start, types.StoreKinds...)
	if err != nil {
		return nil, err
	}
	return changes.Next, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// intentsSince reads the history after cursor and returns the intents isWanted keeps, aborted ones
// skipped, with the cursor to keep and how many entries were read. An intent without outcome may still be
// writing: it is pending until its outcome comes, or until it is older than LockAcquireTimeout on the
// server clock (its writer died), and the cursor of its stream stays before the first one pending.
func intentsSince(repoPath string, cursor Cursor, isWanted func(types.HistoryEntry) bool) ([]intentRead, Cursor, int, error) {
	located, next, err := ReadSinceAt(repoPath, cursor)
	if err != nil {
		return nil, nil, 0, err
	}
	outcomes := outcomesOf(located)
	clock := intentClock{repoPath: repoPath}
	held := map[string]bool{}
	var intents []intentRead
	for _, l := range located {
		e := l.Entry
		if e.IsOutcome() || !isWanted(e) {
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
		intents = append(intents, intentRead{entry: e, isPending: isPending})
	}
	return intents, next, len(located), nil
}

type intentRead struct {
	entry     types.HistoryEntry
	isPending bool
}

// tailCursor is the cursor at the start of the last segments of every stream.
func tailCursor(repoPath string, segments int) (Cursor, error) {
	_, c, err := walkStreams(repoPath, nil, func(st stream) (Position, []Located, error) {
		first := st.segs[max(0, len(st.segs)-segments)]
		return Position{Segment: first, Line: 0}, nil, nil
	})
	return c, err
}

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
