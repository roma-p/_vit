package history

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

func intentOn(kind types.StoreKind, ids ...string) types.HistoryEntry {
	e := types.HistoryEntry{UID: fsutil.GenerateUID(8)}
	for _, id := range ids {
		e.Changes = append(e.Changes, types.StoreChange{Kind: kind, ID: id})
	}
	return e
}

func recordEntry(t *testing.T, repo string, e types.HistoryEntry) {
	t.Helper()
	if err := Record(context.Background(), repo, "", e); err != nil {
		t.Fatal(err)
	}
}

func changedIDs(t *testing.T, repo string, c Cursor, kinds ...types.StoreKind) ([]string, *Changes) {
	t.Helper()
	changes, err := ChangesSince(repo, c, kinds...)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, o := range changes.Objects {
		ids = append(ids, o.ID)
	}
	slices.Sort(ids)
	return ids, changes
}

func TestChangesSinceReturnsTheObjectsOfTheAskedKindsOnce(t *testing.T) {
	repo := t.TempDir()
	for _, e := range []types.HistoryEntry{
		intentOn(types.StoreKindTreeNode, "n1", "n2"),
		intentOn(types.StoreKindTreeNode, "n2"),
		intentOn(types.StoreKindAsset, "a1"),
	} {
		recordEntry(t, repo, e)
		recordEntry(t, repo, types.HistoryEntry{Done: e.UID})
	}

	ids, changes := changedIDs(t, repo, nil, types.StoreKindTreeNode)
	head, _ := Head(repo)
	if !slices.Equal(ids, []string{"n1", "n2"}) || !maps.Equal(changes.Next, head) || changes.Read != 6 {
		t.Fatalf("ids %v, next %v at head %v, read %d", ids, changes.Next, head, changes.Read)
	}
}

func TestChangesSinceHoldsTheCursorBeforeAnIntentWithoutOutcome(t *testing.T) {
	repo := t.TempDir()
	before := intentOn(types.StoreKindTreeNode, "n0")
	recordEntry(t, repo, before)
	recordEntry(t, repo, types.HistoryEntry{Done: before.UID})
	start, _ := Head(repo)
	pending := intentOn(types.StoreKindTreeNode, "n1")
	recordEntry(t, repo, pending)

	ids, changes := changedIDs(t, repo, start, types.StoreKindTreeNode)
	if !slices.Equal(ids, []string{"n1"}) || !maps.Equal(changes.Next, start) {
		t.Fatalf("pending: ids %v, next %v, want held at %v", ids, changes.Next, start)
	}

	recordEntry(t, repo, types.HistoryEntry{Done: pending.UID})
	ids, changes = changedIDs(t, repo, changes.Next, types.StoreKindTreeNode)
	head, _ := Head(repo)
	if !slices.Equal(ids, []string{"n1"}) || !maps.Equal(changes.Next, head) {
		t.Fatalf("done: ids %v, next %v, want the head %v", ids, changes.Next, head)
	}
}

func TestChangesSincePassesAnOldIntentWithoutOutcome(t *testing.T) {
	repo := t.TempDir()
	old := intentOn(types.StoreKindTreeNode, "n1")
	old.Timestamp = time.Now().Add(-2 * fsutil.LockAcquireTimeout)
	recordEntry(t, repo, old)

	ids, changes := changedIDs(t, repo, nil, types.StoreKindTreeNode)
	head, _ := Head(repo)
	if !slices.Equal(ids, []string{"n1"}) || !maps.Equal(changes.Next, head) {
		t.Fatalf("ids %v, next %v, want the head %v", ids, changes.Next, head)
	}
}

func TestChangesSinceSkipsAnAbortedIntent(t *testing.T) {
	repo := t.TempDir()
	e := intentOn(types.StoreKindTreeNode, "n1")
	recordEntry(t, repo, e)
	recordEntry(t, repo, types.HistoryEntry{Aborted: e.UID})

	if ids, _ := changedIDs(t, repo, nil, types.StoreKindTreeNode); len(ids) != 0 {
		t.Fatalf("an aborted intent: %v", ids)
	}
}

func TestChangesSinceIsNotHeldByAnIntentOfAnotherKind(t *testing.T) {
	repo := t.TempDir()
	recordEntry(t, repo, intentOn(types.StoreKindAsset, "a1"))

	ids, changes := changedIDs(t, repo, nil, types.StoreKindTreeNode)
	head := endOfStreams(t, repo)
	if len(ids) != 0 || !maps.Equal(changes.Next, head) {
		t.Fatalf("ids %v, next %v, want the head %v", ids, changes.Next, head)
	}
}

func TestHeadHoldsBeforeAnIntentWithoutOutcome(t *testing.T) {
	repo := t.TempDir()
	done := intentOn(types.StoreKindTreeNode, "n0")
	recordEntry(t, repo, done)
	recordEntry(t, repo, types.HistoryEntry{Done: done.UID})
	before, _ := Head(repo)
	pending := intentOn(types.StoreKindAsset, "a1")
	recordEntry(t, repo, pending)

	if got, err := Head(repo); err != nil || !maps.Equal(got, before) {
		t.Fatalf("Head = %v (%v), want held at %v", got, err, before)
	}

	recordEntry(t, repo, types.HistoryEntry{Done: pending.UID})
	head, _ := Head(repo)
	if got, err := Head(repo); err != nil || !maps.Equal(got, head) {
		t.Fatalf("Head = %v (%v), want the head %v", got, err, head)
	}
}

// endOfStreams is the end of every stream, held before nothing.
func endOfStreams(t *testing.T, repo string) Cursor {
	t.Helper()
	_, c, err := walkStreams(repo, nil, func(st stream) (Position, []Located, error) {
		last := st.segs[len(st.segs)-1]
		read, err := readSegmentAfter(fsutil.PathOS(st.dir, last), last, Position{Segment: last})
		if err != nil {
			return Position{}, nil, err
		}
		return read.end, nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
