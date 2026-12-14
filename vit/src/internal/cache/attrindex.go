package cache

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// AttrIndexes keeps, for a vit.Client, the attribute index of each repo its operations queried. A shard
// handed out is never changed: the operations reading it share it, and catching up on the history makes
// a new version of each shard that changed. One mutex guards the map, one per repo the catching up, so
// catching up a repo never waits for another.
type AttrIndexes struct {
	mu    sync.Mutex
	repos map[string]*attrIndex
}

// attrIndex is the attribute index of one repo, loaded lazily, key by key.
// build: the build marker (_build.json), read once; nil until the first get.
// shards: the current version of each shard already loaded, by key.
type attrIndex struct {
	mu       sync.Mutex
	repoPath string
	build    *attrIndexBuild
	shards   map[string]*AttrShard
}

// AttrShard is the inverted index of one attribute key; read only once handed out.
// Cursor: the history position the shard is up to date at.
// Values: value of that key -> sorted uids of the assets having it.
type AttrShard struct {
	Cursor history.Cursor      `json:"cursor"`
	Values map[string][]string `json:"values"`

	followed  bool // caught up in memory at least once since read from its file
	unwritten int  // history entries followed in memory since its file was last read or written
}

// attrIndexBuild is what the last full build of the index left: its history cursor and the keys it
// wrote a shard for.
type attrIndexBuild struct {
	Cursor history.Cursor
	Keys   []string
}

const attrIndexFormat = 1

func NewAttrIndexes() *AttrIndexes {
	return &AttrIndexes{repos: map[string]*attrIndex{}}
}

// Shards returns the shards of keys in repoPath, up to date with the history, to read only.
func (c *AttrIndexes) Shards(ctx context.Context, repoPath string, keys []string) (map[string]*AttrShard, error) {
	c.mu.Lock()
	index := c.repos[repoPath]
	if index == nil {
		index = newAttrIndex(repoPath)
		c.repos[repoPath] = index
	}
	c.mu.Unlock()

	index.mu.Lock()
	defer index.mu.Unlock()
	return index.get(ctx, keys)
}

func InitAttrIndex(repoPath string) error {
	if err := writeAttrIndexBuild(repoPath, &attrIndexBuild{Cursor: history.Cursor{}}); err != nil {
		return newErrInternal(err, "failed to write the attribute index build")
	}
	return nil
}

// UIDs returns the uids of the assets having the key, sorted.
func (s *AttrShard) UIDs() []string {
	var out []string
	for _, uids := range s.Values {
		out = append(out, uids...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ValueByUID returns the value of the key of each asset having it.
func (s *AttrShard) ValueByUID() map[string]string {
	out := map[string]string{}
	for v, uids := range s.Values {
		for _, uid := range uids {
			out[uid] = v
		}
	}
	return out
}

// ValuesOf returns the values the key has among uids, sorted.
func (s *AttrShard) ValuesOf(uids []string) []string {
	in := make(map[string]bool, len(uids))
	for _, uid := range uids {
		in[uid] = true
	}
	var out []string
	for v, us := range s.Values {
		if slices.ContainsFunc(us, func(uid string) bool { return in[uid] }) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// -- FILE LOCAL -------------------------------------------------------------

func newAttrIndex(repoPath string) *attrIndex {
	return &attrIndex{repoPath: repoPath, shards: map[string]*AttrShard{}}
}

// get returns the shards of keys, up to date with the history; the caller holds the index's mutex.
func (i *attrIndex) get(ctx context.Context, keys []string) (map[string]*AttrShard, error) {
	if i.build == nil {
		build, err := readAttrIndexBuild(i.repoPath)
		if errors.Is(err, ErrToRebuild) {
			build, err = buildAttrIndex(ctx, i.repoPath)
		}
		if err != nil {
			return nil, err
		}
		i.build = build
	}
	out := make(map[string]*AttrShard, len(keys))
	for _, k := range keys {
		s := i.shards[k]
		if s == nil {
			built := slices.Contains(i.build.Keys, k)
			var err error
			s, err = readAttrShard(i.repoPath, k, ReadTries(built))
			isUnreadable := errors.Is(err, ErrToRebuild)
			if isUnreadable {
				return i.rebuild(ctx, keys)
			}
			if err != nil {
				return nil, err
			}
			isLost := s == nil && built
			if isLost {
				return i.rebuild(ctx, keys)
			}
			if s == nil {
				s = &AttrShard{Cursor: i.build.Cursor, Values: map[string][]string{}}
			}
			i.shards[k] = s
		}
		out[k] = s
	}
	refreshed, err := i.refreshShardsFromHistory(ctx, out)
	isCursorLost := errors.Is(err, history.ErrCursorLost)
	if isCursorLost {
		return i.rebuild(ctx, keys)
	}
	if err != nil {
		return nil, err
	}
	maps.Copy(i.shards, refreshed)
	return refreshed, nil
}

func (i *attrIndex) rebuild(ctx context.Context, keys []string) (map[string]*AttrShard, error) {
	if err := ForgetFile(pathAttrIndexBuild(i.repoPath)); err != nil {
		return nil, err
	}
	build, err := buildAttrIndex(ctx, i.repoPath)
	if err != nil {
		return nil, err
	}
	i.build, i.shards = build, map[string]*AttrShard{}
	for _, k := range keys {
		s, err := readAttrShard(i.repoPath, k, ReadTries(true))
		if err != nil {
			return nil, err
		}
		if s == nil && slices.Contains(build.Keys, k) {
			return nil, newErrInternal(nil, "attribute shard "+k+" missing right after a rebuild")
		}
		if s == nil {
			s = &AttrShard{Cursor: build.Cursor, Values: map[string][]string{}}
		}
		i.shards[k] = s
	}
	refreshed, err := i.refreshShardsFromHistory(ctx, maps.Clone(i.shards))
	if err != nil {
		return nil, err
	}
	maps.Copy(i.shards, refreshed)
	return refreshed, nil
}

// refreshShardsFromHistory returns the shards caught up with the history: a new version of each shard
// that changed or moved its cursor, the shards given are never changed.
func (i *attrIndex) refreshShardsFromHistory(ctx context.Context, shards map[string]*AttrShard) (map[string]*AttrShard, error) {
	// 1. the tree nodes intents changed since the oldest cursor, read again: each is updated for every
	//    asked key; a node gone has no value anymore.
	changed, err := ChangedTreeNodes(ctx, i.repoPath, oldestCursor(shards))
	if err != nil {
		return nil, err
	}
	next := changed.Next

	out := maps.Clone(shards)
	changedKeys := map[string]bool{}
	askedKeys := slices.Sorted(maps.Keys(out))
	uids := slices.Concat(slices.Collect(maps.Keys(changed.Nodes)), changed.Gone)
	slices.Sort(uids)

	for _, uid := range uids {
		node := changed.Nodes[uid]

		// a deleted asset (nil) or a removed key (tombstone) has no live value
		live := map[string]types.AttrValue{}
		if node != nil && node.Type == types.TreeNodeTypeAsset {
			live = node.LiveAttrs()
		}

		// 2. update with live value, in a new version of the shard made at its first change.
		for _, k := range askedKeys {
			oldValue, hadValue := out[k].valueOf(uid)
			newValue, hasValue := live[k]
			isUnchanged := hadValue == hasValue && oldValue == newValue.Value
			if isUnchanged {
				continue
			}
			if !changedKeys[k] {
				out[k] = out[k].newVersion()
				changedKeys[k] = true
			}
			out[k].drop(uid)
			if hasValue {
				out[k].insert(newValue.Value, uid)
			}
		}
	}

	// 3. move every asked shard to the same cursor. A shard just read from its file is written back
	//    when its values changed; a shard already followed in memory (a long-lived client) only when the
	//    history to replay behind its file grew too long, else every client following the repo would
	//    write it again after each change.
	for k, s := range out {
		if maps.Equal(s.Cursor, next) {
			continue
		}
		if !changedKeys[k] {
			s = s.newVersion()
			out[k] = s
		}
		s.Cursor = next
		s.unwritten += changed.Read
		isJustReadFromFile := !s.followed
		mustWrite := changedKeys[k] && isJustReadFromFile || s.unwritten >= RewriteLag
		s.followed = true
		if mustWrite {
			storeAttrShard(i.repoPath, k, s)
			s.unwritten = 0
		}
	}
	return out, nil
}

// newVersion returns a version of the shard to change: its own map of values, the uid lists still shared
// until insert or drop copies the one it changes.
func (s *AttrShard) newVersion() *AttrShard {
	next := *s
	next.Values = maps.Clone(s.Values)
	return &next
}

func (s *AttrShard) insert(value, uid string) {
	uids := s.Values[value]
	if at, found := slices.BinarySearch(uids, uid); !found {
		s.Values[value] = slices.Insert(slices.Clone(uids), at, uid)
	}
}

func (s *AttrShard) valueOf(uid string) (string, bool) {
	for v, uids := range s.Values {
		if _, found := slices.BinarySearch(uids, uid); found {
			return v, true
		}
	}
	return "", false
}

func (s *AttrShard) drop(uid string) {
	for v, uids := range s.Values {
		if at, found := slices.BinarySearch(uids, uid); found {
			if uids = slices.Delete(slices.Clone(uids), at, at+1); len(uids) == 0 {
				delete(s.Values, v)
			} else {
				s.Values[v] = uids
			}
		}
	}
}

func oldestCursor(shards map[string]*AttrShard) history.Cursor {
	sites := map[string]bool{}
	for _, s := range shards {
		for site := range s.Cursor {
			sites[site] = true
		}
	}
	out := history.Cursor{}
	for site := range sites {
		var oldest *history.Position
		for _, s := range shards {
			p := s.Cursor[site]
			if oldest == nil || p.Segment < oldest.Segment || p.Segment == oldest.Segment && p.Line < oldest.Line {
				oldest = &p
			}
		}
		out[site] = *oldest
	}
	return out
}

func storeAttrShard(repoPath, key string, s *AttrShard) {
	_ = writeAttrShard(repoPath, key, s)
}

// buildAttrIndex rebuilds every shard of the index from the tree nodes, and the build record.
func buildAttrIndex(ctx context.Context, repoPath string) (*attrIndexBuild, error) {
	return Rebuild(ctx, repoPath, pathAttrIndexRebuild(repoPath),
		func() (*attrIndexBuild, error) { return readAttrIndexBuild(repoPath) },
		func(head history.Cursor) (*attrIndexBuild, error) { return scanAttrIndex(ctx, repoPath, head) },
	)
}

// scanAttrIndex writes every shard of the index from the tree nodes of the store, up to date with
// cursor, then the build record.
func scanAttrIndex(ctx context.Context, repoPath string, cursor history.Cursor) (*attrIndexBuild, error) {
	nodePaths, err := ScanTreeNodeFiles(repoPath)
	if err != nil {
		return nil, err
	}
	nodes, err := ReadTreeNodes(ctx, nodePaths)
	if err != nil {
		return nil, err
	}
	shards := map[string]*AttrShard{}
	for _, n := range nodes {
		if n.Type != types.TreeNodeTypeAsset {
			continue
		}
		for k, v := range n.LiveAttrs() {
			if shards[k] == nil {
				shards[k] = &AttrShard{Cursor: cursor, Values: map[string][]string{}}
			}
			shards[k].Values[v.Value] = append(shards[k].Values[v.Value], n.ID)
		}
	}

	for k, s := range shards {
		for _, uids := range s.Values {
			slices.Sort(uids)
		}
		if err := writeAttrShard(repoPath, k, s); err != nil {
			return nil, newErrInternal(err, "failed to write attribute shard "+k)
		}
	}
	if err := removeStaleAttrShards(repoPath, shards); err != nil {
		return nil, err
	}
	build := &attrIndexBuild{Cursor: cursor, Keys: slices.Sorted(maps.Keys(shards))}
	if err := writeAttrIndexBuild(repoPath, build); err != nil {
		return nil, newErrInternal(err, "failed to write the attribute index build")
	}
	return build, nil
}

func removeStaleAttrShards(repoPath string, keep map[string]*AttrShard) error {
	entries, err := os.ReadDir(pathAttrIndex(repoPath))
	if err != nil && !fsutil.IsNotExist(err) {
		return newErrInternal(err, "failed to list the attribute index")
	}
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || keep[key] != nil || types.CheckAttrKey(key) != nil {
			continue
		}
		if err := os.Remove(pathAttrShard(repoPath, key)); err != nil && !fsutil.IsNotExist(err) {
			return newErrInternal(err, "failed to remove attribute shard "+key)
		}
	}
	return nil
}

// readAttrShard reads the shard of key, confirming a missing file by tries reads: a shard missing is
// nil, one unreadable or of another format ErrToRebuild.
func readAttrShard(repoPath, key string, tries int) (*AttrShard, error) {
	file, err := ReadFile[[][]string](pathAttrShard(repoPath, key), attrIndexFormat, tries)
	if errors.Is(err, ErrMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &AttrShard{Cursor: file.Cursor, Values: make(map[string][]string, len(file.Data))}
	for _, row := range file.Data {
		if len(row) > 1 {
			s.Values[row[0]] = row[1:]
		}
	}
	return s, nil
}

// writeAttrShard writes the shard of key: rows [value, uids...], sorted by value.
func writeAttrShard(repoPath, key string, s *AttrShard) error {
	rows := make([][]string, 0, len(s.Values))
	for _, v := range slices.Sorted(maps.Keys(s.Values)) {
		rows = append(rows, append([]string{v}, s.Values[v]...))
	}
	return WriteFile(pathAttrShard(repoPath, key), &File[[][]string]{
		Format: attrIndexFormat,
		Cursor: s.Cursor,
		Data:   rows,
	})
}

// readAttrIndexBuild reads what the last full build left: missing, unreadable or of another format is
// ErrToRebuild.
func readAttrIndexBuild(repoPath string) (*attrIndexBuild, error) {
	file, err := ReadFile[[]string](pathAttrIndexBuild(repoPath), attrIndexFormat, 1)
	if err != nil {
		return nil, err
	}
	return &attrIndexBuild{Cursor: file.Cursor, Keys: file.Data}, nil
}

func writeAttrIndexBuild(repoPath string, build *attrIndexBuild) error {
	return WriteFile(pathAttrIndexBuild(repoPath), &File[[]string]{
		Format: attrIndexFormat,
		Cursor: build.Cursor,
		Data:   build.Keys,
	})
}

func pathAttrIndex(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", "attrindex")
}

func pathAttrShard(repoPath, key string) string {
	return fsutil.PathOS(pathAttrIndex(repoPath), key+".json")
}

func pathAttrIndexBuild(repoPath string) string {
	return fsutil.PathOS(pathAttrIndex(repoPath), "_build.json")
}

func pathAttrIndexRebuild(repoPath string) string {
	return fsutil.PathOS(repoPath, ".vit", "cache", ".attrindex_rebuild")
}
