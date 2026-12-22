package history

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

func TestReadSinceReturnsOnlyNewEntries(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a", "b")

	got, c := readSince(t, repo, nil)
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("first read = %v", got)
	}
	if got, _ := readSince(t, repo, c); len(got) != 0 {
		t.Fatalf("nothing new, got %v", got)
	}
	record(t, repo, "", "c")
	if got, _ := readSince(t, repo, c); !slices.Equal(got, []string{"c"}) {
		t.Fatalf("after c = %v", got)
	}
}

func TestReadSinceFollowsEverySite(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "paris", "p1")
	_, c := readSince(t, repo, nil)
	record(t, repo, "paris", "p2")
	record(t, repo, "tokyo", "t1")

	got, _ := readSince(t, repo, c)
	slices.Sort(got)
	if !slices.Equal(got, []string{"p2", "t1"}) {
		t.Fatalf("got %v", got)
	}
}

func TestReadSinceCrossesSegments(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	_, c := readSince(t, repo, nil)
	dir := streamDir(repo, "", "")
	if err := os.WriteFile(fsutil.PathOS(dir, nextSegmentName(activeSegment(t, dir))), []byte(`{"uid":"b"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	record(t, repo, "", "c")

	got, c := readSince(t, repo, c)
	if !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("got %v", got)
	}
	record(t, repo, "", "d")
	if got, _ := readSince(t, repo, c); !slices.Equal(got, []string{"d"}) {
		t.Fatalf("an older segment was reread: %v", got)
	}
}

func TestReadSinceSkipsATornLine(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	seg := activeSegment(t, streamDir(repo, "", ""))
	f, err := os.OpenFile(seg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"uid":"b"`)
	_ = f.Close()

	got, c := readSince(t, repo, nil)
	if !slices.Equal(got, []string{"a"}) || c["local/"+fsutil.BaseOS(streamDir(repo, "", ""))].Line != 1 {
		t.Fatalf("got %v, cursor %v", got, c)
	}
}

func TestHeadIsTheEndOfEveryStream(t *testing.T) {
	repo := t.TempDir()
	if c, err := Head(repo); err != nil || len(c) != 0 {
		t.Fatalf("empty repo: %v %v", c, err)
	}
	record(t, repo, "paris", "p1", "p2")
	record(t, repo, "", "a")

	head, err := Head(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := readSince(t, repo, head); len(got) != 0 {
		t.Fatalf("entries past the head: %v", got)
	}
	_, end := readSince(t, repo, nil)
	if !maps.Equal(head, end) {
		t.Fatalf("head %v, end of read %v", head, end)
	}
}

func TestReadSinceAtLocatesEachEntry(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "paris", "a")
	seg := activeSegment(t, streamDir(repo, "paris", ""))
	if err := fsutil.AppendLine(seg, []byte("not json")); err != nil {
		t.Fatal(err)
	}
	record(t, repo, "paris", "b", "c")

	located, _, err := ReadSinceAt(repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range located {
		got = append(got, fmt.Sprintf("%s@%s:%d", l.Entry.UID, l.Stream, l.At.Line))
	}
	key := "paris/" + fsutil.BaseOS(streamDir(repo, "paris", ""))
	if !slices.Equal(got, []string{"a@" + key + ":0", "b@" + key + ":2", "c@" + key + ":3"}) {
		t.Fatalf("located = %v", got)
	}
	if uids, _ := readSince(t, repo, Cursor{key: located[1].At}); !slices.Equal(uids, []string{"b", "c"}) {
		t.Fatalf("from b = %v", uids)
	}
}

func TestEntriesSpreadOverStreamsAndAreAllRead(t *testing.T) {
	repo := t.TempDir()
	var want []string
	for i := range 40 {
		asset := fmt.Sprintf("seq/s%02d/anim", i)
		for j := range 2 {
			uid := fmt.Sprintf("%s#%d", asset, j)
			if err := Record(context.Background(), repo, "", types.HistoryEntry{UID: uid, AssetPath: asset}); err != nil {
				t.Fatal(err)
			}
			want = append(want, uid)
		}
	}
	streams, err := listStreams(repo, func(string) bool { return true })
	if err != nil || len(streams) < 8 {
		t.Fatalf("%d streams for 40 assets (%v)", len(streams), err)
	}

	located, c, err := ReadSinceAt(repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	streamOf := map[string]string{}
	for _, l := range located {
		got = append(got, l.Entry.UID)
		asset := l.Entry.AssetPath
		if s, ok := streamOf[asset]; ok && s != l.Stream {
			t.Fatalf("%s in two streams: %s, %s", asset, s, l.Stream)
		}
		streamOf[asset] = l.Stream
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("read %d of %d entries", len(got), len(want))
	}
	if all, _ := ReadAll(repo, ""); len(all) != len(want) {
		t.Fatalf("ReadAll read %d of %d", len(all), len(want))
	}
	head, err := Head(repo)
	if err != nil || !maps.Equal(head, c) {
		t.Fatalf("head %v, end of read %v (%v)", head, c, err)
	}
	if err := Record(context.Background(), repo, "", types.HistoryEntry{UID: "late", AssetPath: "seq/s07/anim"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := readSince(t, repo, c); !slices.Equal(got, []string{"late"}) {
		t.Fatalf("after the end = %v", got)
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func record(t *testing.T, repo, site string, uids ...string) {
	t.Helper()
	for _, uid := range uids {
		if err := Record(context.Background(), repo, site, types.HistoryEntry{UID: uid}); err != nil {
			t.Fatal(err)
		}
	}
}

func readSince(t *testing.T, repo string, c Cursor) ([]string, Cursor) {
	t.Helper()
	located, next, err := ReadSinceAt(repo, c)
	if err != nil {
		t.Fatal(err)
	}
	var uids []string
	for _, l := range located {
		uids = append(uids, l.Entry.UID)
	}
	return uids, next
}

func TestDropOutcomesKeepsWhatHappened(t *testing.T) {
	es := []types.HistoryEntry{
		{UID: "aborted"}, {UID: "done"}, {UID: "running"},
		{UID: "o1", Aborted: "aborted"}, {UID: "o2", Done: "done"},
	}

	got := DropOutcomes(es)
	var uids []string
	for _, e := range got {
		uids = append(uids, e.UID)
	}
	if !slices.Equal(uids, []string{"done", "running"}) {
		t.Fatalf("got %v", uids)
	}
}

func TestAppendIsRefusedOnceTheLockIsLost(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	dir := streamDir(repo, "", "")

	err := appendEntry(dir, types.HistoryEntry{UID: "b"}, func() bool { return false })
	if err != fsutil.ErrLockLost {
		t.Fatalf("want ErrLockLost, got %v", err)
	}
	if got, _ := readSince(t, repo, nil); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("entries = %v", got)
	}
}

func TestASegmentRotatesOnceItReachesItsSize(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	dir := streamDir(repo, "", "")
	segs, err := listSegments(dir)
	if err != nil || len(segs) != 1 {
		t.Fatalf("segments %v %v", segs, err)
	}
	first := fsutil.PathOS(dir, segs[0])
	pad := strings.Repeat(`{"uid":"pad"}`+"\n", maxSegmentBytes/14+1)
	f, err := os.OpenFile(first, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(pad); err != nil {
		t.Fatal(err)
	}
	f.Close()

	record(t, repo, "", "b")
	if segs, _ := listSegments(dir); len(segs) != 2 {
		t.Fatalf("no rotation past %d bytes: %v", maxSegmentBytes, segs)
	}
	record(t, repo, "", "c")
	if segs, _ := listSegments(dir); len(segs) != 2 {
		t.Fatalf("rotated below the size: %v", segs)
	}
	got, _ := readSince(t, repo, nil)
	if got[0] != "a" || !slices.Equal(got[len(got)-2:], []string{"b", "c"}) {
		t.Fatalf("got %v...", got[:3])
	}
}

func TestALostLockIsTakenAgainAndTheEntryAppended(t *testing.T) {
	repo := t.TempDir()
	losses := 1
	holdsLock = func(l string) bool {
		if losses > 0 {
			losses--
			return false
		}
		return fsutil.HoldsExclusiveLock(l)
	}
	t.Cleanup(func() { holdsLock = fsutil.HoldsExclusiveLock })

	record(t, repo, "", "a")
	if got, _ := readSince(t, repo, nil); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("entries = %v", got)
	}

	losses = maxRecordAttempts
	err := Record(context.Background(), repo, "", types.HistoryEntry{UID: "b"})
	if !errors.Is(err, fsutil.ErrLockLost) {
		t.Fatalf("want ErrLockLost after %d losses, got %v", maxRecordAttempts, err)
	}
	if got, _ := readSince(t, repo, nil); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("entries = %v", got)
	}
}

// A crash in the middle of an append leaves a torn line: the entry appended after it stays whole.
func TestAnEntryAppendedAfterATornLineIsRead(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	seg := activeSegment(t, streamDir(repo, "", ""))
	f, err := os.OpenFile(seg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`{"uid":"torn"`)
	_ = f.Close()

	record(t, repo, "", "b")

	if got, _ := readSince(t, repo, nil); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
}

// A cursor up to date reads no segment: a stat tells nothing was appended.
func TestReadSinceDoesNotReadASegmentReadAlready(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	_, c := readSince(t, repo, nil)
	seg := activeSegment(t, streamDir(repo, "", ""))
	if err := os.Chmod(seg, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(seg, 0o644) })

	got, next := readSince(t, repo, c)
	if len(got) != 0 || !maps.Equal(next, c) {
		t.Fatalf("got %v, cursor %v, want %v", got, next, c)
	}
}

// After an append, only the entries appended are read, and a torn line counts once complete.
func TestReadSinceReadsOnlyWhatWasAppended(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a", "b")
	_, c := readSince(t, repo, nil)
	seg := activeSegment(t, streamDir(repo, "", ""))
	f, err := os.OpenFile(seg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n" + `{"uid":"c"`)

	got, c2 := readSince(t, repo, c)
	if len(got) != 0 || !maps.Equal(c2, c) {
		t.Fatalf("a torn line was read: %v, cursor %v", got, c2)
	}
	_, _ = f.WriteString("}\n")
	_ = f.Close()
	record(t, repo, "", "d")

	got, _ = readSince(t, repo, c2)
	if !slices.Equal(got, []string{"c", "d"}) {
		t.Fatalf("got %v", got)
	}
}

// A cursor without offset reads its segment from the start and skips the lines it counts.
func TestReadSinceFollowsACursorWithoutOffset(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a", "b", "c")
	_, c := readSince(t, repo, nil)
	old := Cursor{}
	for k, p := range c {
		old[k] = Position{Segment: p.Segment, Line: 1}
	}

	if got, _ := readSince(t, repo, old); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("got %v", got)
	}
}

// A cursor into a history reset or lost cannot be followed: its stream gone, its segment gone, or past
// the end of its segment.
func TestACursorIntoAHistoryResetIsLost(t *testing.T) {
	for name, lose := range map[string]func(repo string, c Cursor){
		"stream gone": func(repo string, c Cursor) {
			_ = os.RemoveAll(fsutil.PathOS(repo, ".vit", dirName))
			record(t, repo, "other-site", "b")
		},
		"segment gone": func(repo string, c Cursor) {
			for key, pos := range c {
				c[key] = Position{Segment: "seg-000009.jsonl", Line: pos.Line, Offset: pos.Offset}
			}
		},
		"past the end": func(repo string, c Cursor) {
			_ = os.RemoveAll(fsutil.PathOS(repo, ".vit", dirName))
			record(t, repo, "", "b")
		},
		"replaced by a longer one": func(repo string, c Cursor) {
			_ = os.RemoveAll(fsutil.PathOS(repo, ".vit", dirName))
			record(t, repo, "", "b", "b2", "b3", "b4", "b5")
		},
	} {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			record(t, repo, "", "a", "a2", "a3")
			_, c := readSince(t, repo, nil)
			lose(repo, c)

			if _, _, err := ReadSinceAt(repo, c); !errors.Is(err, ErrCursorLost) {
				t.Fatalf("err = %v, want ErrCursorLost", err)
			}
		})
	}
}

// activeSegment is the path of the segment a stream appends to.
func activeSegment(t *testing.T, dir string) string {
	t.Helper()
	path, _, err := findActiveSegment(dir)
	if err != nil || path == "" {
		t.Fatalf("no segment in %s: %v", dir, err)
	}
	return path
}

// The marker of a site moves at every entry recorded: two stamps differ only when something was
// recorded meanwhile.
func TestTheMarkerOfASiteMovesWithEveryOutcome(t *testing.T) {
	repo := t.TempDir()
	if sites, err := Sites(repo); err != nil || len(sites) != 0 {
		t.Fatalf("no history: sites %v %v", sites, err)
	}
	stamps := func() map[string]time.Time {
		t.Helper()
		sites, err := Sites(repo)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Stamps(repo, sites)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	outcome := func(uid string) {
		t.Helper()
		if err := Record(context.Background(), repo, "", types.HistoryEntry{Done: uid}); err != nil {
			t.Fatal(err)
		}
	}

	record(t, repo, "", "a")
	if got := stamps(); len(got) != 0 {
		t.Fatalf("moved with an intent: %v", got)
	}
	outcome("a")
	first := stamps()
	if len(first) != 1 {
		t.Fatalf("after an outcome: %v", first)
	}
	if again := stamps(); !maps.EqualFunc(first, again, time.Time.Equal) {
		t.Fatalf("moved without an entry: %v %v", first, again)
	}

	time.Sleep(10 * time.Millisecond)
	outcome("b")
	if moved := stamps(); maps.EqualFunc(first, moved, time.Time.Equal) {
		t.Fatalf("did not move with an outcome: %v", moved)
	}
}

// A stream or a segment a cursor names, missing from a listing (NFS may not list what another client
// just created), is looked up by its path before the cursor is called lost.
func TestAStreamOrSegmentMissingFromAListingIsLookedUp(t *testing.T) {
	repo := t.TempDir()
	record(t, repo, "", "a")
	head, err := Head(repo)
	if err != nil || len(head) != 1 {
		t.Fatalf("head %v %v", head, err)
	}
	var key string
	var pos Position
	for k, p := range head {
		key, pos = k, p
	}

	st, isThere := confirmStream(repo, key)
	if !isThere || !slices.Contains(st.segs, pos.Segment) {
		t.Fatalf("stream %s not found by its path: %+v", key, st)
	}
	if _, isThere := confirmStream(repo, "nosite/00"); isThere {
		t.Fatal("a stream that does not exist was found")
	}

	unlisted := stream{key: key, dir: st.dir}
	if !unlisted.confirmSegment(pos.Segment) || !slices.Contains(unlisted.segs, pos.Segment) {
		t.Fatalf("segment %s not found by its path", pos.Segment)
	}
	if unlisted.confirmSegment("seg-999999-nope.jsonl") {
		t.Fatal("a segment that does not exist was found")
	}
}
