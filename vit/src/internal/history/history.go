// Package history records an append-only activity log of every mutating operation
// on a repo
//
// Layout: per site, streamCount append streams, an entry going to the stream of its asset path (the
// entries of an asset keep their order), each stream with its own lock,
//
//	.vit/history/<siteKey>/<NN>/seg-NNNNNN-<uid>.jsonl
//
// The uid makes each segment unique: a history reset writes segments of other names, so a cursor into
// the former one is lost (ErrCursorLost), never read on into a new segment of the same number.
package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

const (
	maxSegmentBytes = 256 << 10
	dirName         = "history"
	lockName        = ".lock"
	segmentPrefix   = "seg-"
	segmentSuffix   = ".jsonl"
	segmentFormat   = "seg-%06d-%s.jsonl"
	streamCount     = 16
	streamFormat    = "%02d"
)

func Record(ctx context.Context, repoPath, siteUID string, e types.HistoryEntry) error {
	if e.UID == "" {
		e.UID = fsutil.GenerateUID(8)
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now()
	}

	dir := streamDir(repoPath, siteUID, e.AssetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	for attempt := 1; ; attempt++ {
		err := appendLocked(ctx, dir, e)
		if err == nil && e.IsOutcome() {
			touchMarker(repoPath, siteUID)
		}
		if !errors.Is(err, fsutil.ErrLockLost) || attempt == maxRecordAttempts {
			return err
		}
	}
}

const maxRecordAttempts = 3

var holdsLock = fsutil.HoldsExclusiveLock

func appendLocked(ctx context.Context, dir string, e types.HistoryEntry) error {
	lock, err := fsutil.AcquireExclusiveLock(ctx, fsutil.PathOS(dir, lockName))
	if err != nil {
		return err
	}
	defer fsutil.ReleaseExclusiveLock(lock)
	return appendEntry(dir, e, func() bool { return holdsLock(lock) })
}

func appendEntry(dir string, e types.HistoryEntry, held func() bool) error {
	seg, size, err := findActiveSegment(dir)
	if err != nil {
		return err
	}
	if seg == "" || size >= maxSegmentBytes {
		seg = fsutil.PathOS(dir, nextSegmentName(seg))
	}

	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if !held() {
		return fsutil.ErrLockLost
	}
	return fsutil.AppendLine(seg, line)
}

func ReadAll(repoPath, siteUID string) ([]types.HistoryEntry, error) {
	return readStreams(repoPath, func(site string) bool { return site == siteKey(siteUID) })
}

func ReadAllSites(repoPath string) ([]types.HistoryEntry, error) {
	return readStreams(repoPath, func(string) bool { return true })
}

// Cursor is a position on every stream of every site: <site>/<stream> -> (segment id, line number
// on that segment).
type Cursor map[string]Position

type Position struct {
	Segment string `json:"segment"`
	Line    int    `json:"line"`
	Offset  int64  `json:"offset,omitempty"` // bytes of the segment read: a reader reads on from there
}

// Located is an entry with its stream (a Cursor key) and position: At is the cursor that would read
// it next.
type Located struct {
	Entry  types.HistoryEntry
	Stream string
	At     Position
}

// ReadSinceAt reads every entry after cursor, each with its position. A cursor pointing to a stream or
// a segment that no longer exists, or past the end of a segment, is ErrCursorLost: the history it
// followed was reset or lost.
func ReadSinceAt(repoPath string, c Cursor) ([]Located, Cursor, error) {
	return walkStreams(repoPath, c, func(st stream) (Position, []Located, error) {
		var out []Located
		pos := c[st.key]
		isSegmentListed := pos.Segment == "" || slices.Contains(st.segs, pos.Segment)
		if !isSegmentListed && !st.confirmSegment(pos.Segment) {
			return Position{}, nil, ErrCursorLost
		}
		for _, seg := range st.segs {
			if seg < pos.Segment {
				continue
			}
			read, err := readSegmentAfter(fsutil.PathOS(st.dir, seg), seg, pos)
			if err != nil {
				return Position{}, nil, err
			}
			for _, l := range read.lines {
				if e, ok := parseLine(l.text); ok {
					out = append(out, Located{Entry: e, Stream: st.key, At: l.at})
				}
			}
			pos = read.end
		}
		return pos, out, nil
	})
}

// -- FILE LOCAL -------------------------------------------------------------

// ErrCursorLost reports a cursor into a history that no longer holds what it pointed to: the caches
// following it are rebuilt.
var ErrCursorLost = errors.New("history cursor lost")

type stream struct {
	key  string
	dir  string
	segs []string
}

// walkStreams visits every stream holding a segment, in parallel, in the order of their keys.
func walkStreams(
	repoPath string,
	c Cursor,
	visit func(st stream) (Position, []Located, error),
) ([]Located, Cursor, error) {
	streams, err := listStreams(repoPath, func(string) bool { return true })
	if err != nil {
		return nil, nil, err
	}
	for key := range c {
		isStreamListed := slices.ContainsFunc(streams, func(st stream) bool { return st.key == key })
		if isStreamListed {
			continue
		}
		st, isThere := confirmStream(repoPath, key)
		if !isThere {
			return nil, nil, ErrCursorLost
		}
		streams = append(streams, st)
	}
	pos := make([]Position, len(streams))
	found := make([][]Located, len(streams))
	err = fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(streams)), func(i int) error {
		var verr error
		pos[i], found[i], verr = visit(streams[i])
		return verr
	})
	if err != nil {
		return nil, nil, err
	}
	next := Cursor{}
	for k, p := range c {
		next[k] = p
	}
	for i, st := range streams {
		next[st.key] = pos[i]
	}
	return slices.Concat(found...), next, nil
}

// listStreams lists the segments of every stream of the sites kept, in parallel.
func listStreams(repoPath string, keep func(site string) bool) ([]stream, error) {
	base := fsutil.PathOS(repoPath, ".vit", dirName)
	sites, err := readDirRetry(base)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var all []stream
	for _, s := range sites {
		if !s.IsDir() || !keep(s.Name()) {
			continue
		}
		siteDir := fsutil.PathOS(base, s.Name())
		entries, err := readDirRetry(siteDir)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() {
				all = append(all, stream{key: s.Name() + "/" + e.Name(), dir: fsutil.PathOS(siteDir, e.Name())})
			}
		}
	}
	err = fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(all)), func(i int) error {
		var lerr error
		all[i].segs, lerr = listSegments(all[i].dir)
		return lerr
	})
	if err != nil {
		return nil, err
	}
	all = slices.DeleteFunc(all, func(st stream) bool { return len(st.segs) == 0 })
	slices.SortFunc(all, func(a, b stream) int { return strings.Compare(a.key, b.key) })
	return all, nil
}

func readStreams(repoPath string, keep func(site string) bool) ([]types.HistoryEntry, error) {
	streams, err := listStreams(repoPath, keep)
	if err != nil {
		return nil, err
	}
	found := make([][]types.HistoryEntry, len(streams))
	err = fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(streams)), func(i int) error {
		for _, seg := range streams[i].segs {
			es, err := readSegment(fsutil.PathOS(streams[i].dir, seg))
			if err != nil {
				return err
			}
			found[i] = append(found[i], es...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	all := slices.Concat(found...)
	sortDesc(all)
	return all, nil
}

// readSegmentAfter reads the complete lines of a segment after the position of a cursor in it (from its
// start for a later segment): each line with the position before it, and the position after the last.
// A segment whose size is the offset read already is not read again; a cursor without offset reads the
// segment from its start and skips its lines.
func readSegmentAfter(path, seg string, pos Position) (*segmentRead, error) {
	isCursorSegment := seg == pos.Segment
	offset, line, skip := int64(0), 0, 0
	if isCursorSegment {
		hasOffset := pos.Offset > 0
		if hasOffset {
			offset, line = pos.Offset, pos.Line
		} else {
			skip = pos.Line
		}
	}

	if offset > 0 {
		size, err := segmentSize(path, offset)
		if err != nil {
			return nil, err
		}
		isPastTheEnd := size < offset
		if isPastTheEnd {
			return nil, ErrCursorLost
		}
		isReadAlready := size == offset
		if isReadAlready {
			return &segmentRead{end: Position{Segment: seg, Line: line, Offset: offset}}, nil
		}
	}

	data, err := readFileFrom(path, offset)
	if err != nil {
		return nil, err
	}
	// a line's position is the end of the line before it: the empty lines between are skipped alike.
	read := &segmentRead{}
	consumed := offset
	afterLastLine := offset
	for {
		n := strings.IndexByte(string(data), '\n')
		isIncomplete := n < 0
		if isIncomplete {
			break
		}
		text := string(data[:n])
		data = data[n+1:]
		consumed += int64(n + 1)
		isEmpty := strings.TrimSpace(text) == ""
		if isEmpty {
			continue
		}
		at := Position{Segment: seg, Line: line, Offset: afterLastLine}
		afterLastLine = consumed
		line++
		if skip > 0 {
			skip--
			continue
		}
		read.lines = append(read.lines, segmentLine{text: text, at: at})
	}
	read.end = Position{Segment: seg, Line: line, Offset: afterLastLine}
	return read, nil
}

type segmentRead struct {
	lines []segmentLine
	end   Position
}

type segmentLine struct {
	text string
	at   Position
}

// segmentSize is the size of a segment, one stat. A size below offset is confirmed by opening the file:
// the attribute cache of a network filesystem may show an older size, opening it revalidates it.
func segmentSize(path string, offset int64) (int64, error) {
	var size int64
	err := fsutil.RetryTransient(func() error {
		info, serr := os.Stat(path)
		if serr == nil {
			size = info.Size()
		}
		return serr
	})
	isBelowOffset := err == nil && size < offset
	if !isBelowOffset {
		return size, err
	}
	err = fsutil.RetryTransient(func() error {
		f, oerr := os.Open(path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		info, serr := f.Stat()
		if serr == nil {
			size = info.Size()
		}
		return serr
	})
	return size, err
}

func readFileFrom(path string, offset int64) ([]byte, error) {
	var data []byte
	err := fsutil.RetryTransient(func() error {
		f, oerr := os.Open(path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		if _, serr := f.Seek(offset, io.SeekStart); serr != nil {
			return serr
		}
		var rerr error
		data, rerr = io.ReadAll(f)
		return rerr
	})
	return data, err
}

func parseLines(lines []string) []types.HistoryEntry {
	var out []types.HistoryEntry
	for _, line := range lines {
		if e, ok := parseLine(line); ok {
			out = append(out, e)
		}
	}
	return out
}

func parseLine(line string) (types.HistoryEntry, bool) {
	var e types.HistoryEntry
	return e, json.Unmarshal([]byte(line), &e) == nil
}

func streamDir(repoPath, siteUID, assetPath string) string {
	h := fnv.New32a()
	h.Write([]byte(assetPath))
	return fsutil.PathOS(repoPath, ".vit", dirName, siteKey(siteUID), fmt.Sprintf(streamFormat, h.Sum32()%streamCount))
}

func siteKey(siteUID string) string {
	if siteUID == "" {
		return "local"
	}
	return url.QueryEscape(siteUID)
}

// DropOutcomes keeps what happened: the outcomes and the intents that were aborted are dropped.
func DropOutcomes(es []types.HistoryEntry) []types.HistoryEntry {
	aborted := map[string]bool{}
	for _, e := range es {
		if e.Aborted != "" {
			aborted[e.Aborted] = true
		}
	}
	return slices.DeleteFunc(es, func(e types.HistoryEntry) bool {
		if e.IsOutcome() {
			return true
		}
		return aborted[e.UID]
	})
}

func sortDesc(es []types.HistoryEntry) {
	sort.Slice(es, func(i, j int) bool { return es[i].Timestamp.After(es[j].Timestamp) })
}

func findActiveSegment(dir string) (string, int64, error) {
	segs, err := listSegments(dir)
	if err != nil || len(segs) == 0 {
		return "", 0, err
	}
	active := fsutil.PathOS(dir, segs[len(segs)-1])
	info, err := os.Stat(active)
	if fsutil.IsNotExist(err) {
		return active, 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	return active, info.Size(), nil
}

// confirmStream looks the stream key up by its path, for a cursor that names a stream the listing of
// the history missed: on NFS a listing can miss a directory another client just created. A stream
// found is returned with its segments.
func confirmStream(repoPath, key string) (stream, bool) {
	dir := fsutil.PathOS(repoPath, ".vit", dirName, key)
	info, err := statRetry(dir)
	if err != nil || !info.IsDir() {
		return stream{}, false
	}
	segs, err := listSegments(dir)
	if err != nil {
		return stream{}, false
	}
	return stream{key: key, dir: dir, segs: segs}, true
}

// confirmSegment looks the segment seg of the stream up by its path, for a cursor that names a segment
// the listing missed (another client just rotated the stream), and adds it to the stream's segments when
// it is there.
func (st *stream) confirmSegment(seg string) bool {
	if _, err := statRetry(fsutil.PathOS(st.dir, seg)); err != nil {
		return false
	}
	st.segs = append(st.segs, seg)
	sort.Strings(st.segs)
	return true
}

// confirmTries is how many lookups confirm a stream or a segment missing.
const confirmTries = 3

func statRetry(path string) (os.FileInfo, error) {
	var info os.FileInfo
	err := fsutil.RetryRead(confirmTries, func() error {
		var serr error
		info, serr = os.Stat(path)
		return serr
	})
	return info, err
}

func listSegments(dir string) ([]string, error) {
	entries, err := readDirRetry(dir)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var segs []string
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, segmentPrefix) && strings.HasSuffix(n, segmentSuffix) {
			segs = append(segs, n)
		}
	}
	sort.Strings(segs)
	return segs, nil
}

func nextSegmentName(currentPath string) string {
	n := 0
	if currentPath != "" {
		base := fsutil.BaseOS(currentPath)
		base = strings.TrimPrefix(base, segmentPrefix)
		base = strings.TrimSuffix(base, segmentSuffix)
		fmt.Sscanf(base, "%d", &n)
	}
	return fmt.Sprintf(segmentFormat, n+1, fsutil.GenerateUID(8))
}

func readSegment(path string) ([]types.HistoryEntry, error) {
	data, err := readFileRetry(path)
	if err != nil {
		return nil, err
	}
	return parseLines(strings.Split(string(data), "\n")), nil
}

func readDirRetry(dir string) ([]os.DirEntry, error) {
	var entries []os.DirEntry
	err := fsutil.RetryTransient(func() error {
		var rerr error
		entries, rerr = os.ReadDir(dir)
		return rerr
	})
	return entries, err
}

func readFileRetry(path string) ([]byte, error) {
	var data []byte
	err := fsutil.RetryTransient(func() error {
		var rerr error
		data, rerr = os.ReadFile(path)
		return rerr
	})
	return data, err
}
