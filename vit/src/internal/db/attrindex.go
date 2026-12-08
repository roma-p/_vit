package db

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// AttrIndex is the attribute index of one repo, held in memory and loaded lazily, key by key.
// build: the build marker (_build.json), read once; nil until the first get.
// shards: the shards already loaded, by key; a CLI command drops them on exit, a session keeps them.
type AttrIndex struct {
	repoPath string
	build    *attrIndexBuild
	shards   map[string]*attrShard
}

// attrShard is the inverted index of one attribute key.
// Cursor: the history position the shard is up to date at.
// Values: value of that key -> sorted uids of the assets having it.
type attrShard struct {
	Cursor history.Cursor      `json:"cursor"`
	Values map[string][]string `json:"values"`
}

// attrIndexBuild is what the last full build of the index left: its history cursor and the keys it
// wrote a shard for.
type attrIndexBuild struct {
	Cursor history.Cursor
	Keys   []string
}

const attrIndexFormat = 1

// attrShardRewriteLag is how many history entries a shard file may lag behind before it is rewritten
// though none of its values changed.
var attrShardRewriteLag = 1000

func NewAttrIndex(repoPath string) *AttrIndex {
	return &AttrIndex{repoPath: repoPath, shards: map[string]*attrShard{}}
}

func InitAttrIndex(repoPath string) error {
	if err := writeAttrIndexBuild(repoPath, &attrIndexBuild{Cursor: history.Cursor{}}); err != nil {
		return newErrDBInternal(err, "failed to write the attribute index build")
	}
	return nil
}

// get resolve shards for given set of attr keys.
func (i *AttrIndex) get(ctx context.Context, keys []string) (map[string]*attrShard, error) {
	if i.build == nil {
		build, err := readAttrIndexBuild(i.repoPath)
		if errors.Is(err, errCacheToRebuild) {
			build, err = buildAttrIndex(ctx, i.repoPath)
		}
		if err != nil {
			return nil, err
		}
		i.build = build
	}
	out := make(map[string]*attrShard, len(keys))
	for _, k := range keys {
		s := i.shards[k]
		if s == nil {
			built := slices.Contains(i.build.Keys, k)
			var err error
			s, err = readAttrShard(i.repoPath, k, readTries(built))
			isUnreadable := errors.Is(err, errCacheToRebuild)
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
				s = &attrShard{Cursor: i.build.Cursor, Values: map[string][]string{}}
			}
			i.shards[k] = s
		}
		out[k] = s
	}
	if err := i.refreshShardsFromHistory(out); err != nil {
		return nil, err
	}
	return out, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func (i *AttrIndex) rebuild(ctx context.Context, keys []string) (map[string]*attrShard, error) {
	if err := os.Remove(pathAttrIndexBuild(i.repoPath)); err != nil && !fsutil.IsNotExist(err) {
		return nil, newErrDBInternal(err, "failed to invalidate the attribute index")
	}
	build, err := buildAttrIndex(ctx, i.repoPath)
	if err != nil {
		return nil, err
	}
	i.build, i.shards = build, map[string]*attrShard{}
	for _, k := range keys {
		s, err := readAttrShard(i.repoPath, k, readTries(true))
		if err != nil {
			return nil, err
		}
		if s == nil && slices.Contains(build.Keys, k) {
			return nil, newErrDBInternal(nil, "attribute shard "+k+" missing right after a rebuild")
		}
		if s == nil {
			s = &attrShard{Cursor: build.Cursor, Values: map[string][]string{}}
		}
		i.shards[k] = s
	}
	out := maps.Clone(i.shards)
	if err := i.refreshShardsFromHistory(out); err != nil {
		return nil, err
	}
	return out, nil
}

func (i *AttrIndex) refreshShardsFromHistory(shards map[string]*attrShard) error {
	// 1. the tree nodes intents changed since the oldest cursor, read again: each is updated for every
	//    asked key; a node gone has no value anymore.
	changed, err := changedTreeNodes(context.Background(), i.repoPath, oldestCursor(shards))
	if err != nil {
		return err
	}
	next := changed.Next

	changedKeys := map[string]bool{}
	askedKeys := slices.Sorted(maps.Keys(shards))
	uids := slices.Concat(slices.Collect(maps.Keys(changed.Nodes)), changed.Gone)
	slices.Sort(uids)

	for _, uid := range uids {
		node := changed.Nodes[uid]

		// a deleted asset (nil) or a removed key (tombstone) has no live value
		live := map[string]types.AttrValue{}
		if node != nil && node.Type == types.TreeNodeTypeAsset {
			live = node.LiveAttrs()
		}

		// 2. update with live value.
		for _, k := range askedKeys {
			oldValue, hadValue := shards[k].valueOf(uid)
			newValue, hasValue := live[k]
			isUnchanged := hadValue == hasValue && oldValue == newValue.Value
			if isUnchanged {
				continue
			}
			shards[k].drop(uid)
			if hasValue {
				shards[k].insert(newValue.Value, uid)
			}
			changedKeys[k] = true
		}
	}

	// 3. move every asked shard to the same cursor; write it only when its values changed or when the
	//    history to replay behind its file grew too long.
	historyBehindIsLong := changed.Read >= attrShardRewriteLag
	for k, s := range shards {
		if maps.Equal(s.Cursor, next) {
			continue
		}
		s.Cursor = next
		if changedKeys[k] || historyBehindIsLong {
			storeAttrShard(i.repoPath, k, s)
		}
	}
	return nil
}

func (s *attrShard) insert(value, uid string) {
	uids := s.Values[value]
	if at, found := slices.BinarySearch(uids, uid); !found {
		s.Values[value] = slices.Insert(uids, at, uid)
	}
}

func (s *attrShard) valueOf(uid string) (string, bool) {
	for v, uids := range s.Values {
		if _, found := slices.BinarySearch(uids, uid); found {
			return v, true
		}
	}
	return "", false
}

func (s *attrShard) drop(uid string) {
	for v, uids := range s.Values {
		if at, found := slices.BinarySearch(uids, uid); found {
			if uids = slices.Delete(uids, at, at+1); len(uids) == 0 {
				delete(s.Values, v)
			} else {
				s.Values[v] = uids
			}
		}
	}
}

func oldestCursor(shards map[string]*attrShard) history.Cursor {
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

func storeAttrShard(repoPath, key string, s *attrShard) {
	_ = writeAttrShard(repoPath, key, s)
}

func buildAttrIndex(ctx context.Context, repoPath string) (*attrIndexBuild, error) {
	stop, err := fsutil.AcquireExclusiveLockWithKeepalive(ctx, pathAttrIndexRebuild(repoPath))
	if err != nil {
		return nil, newErrDBInternal(err, "failed to lock the attribute index rebuild")
	}
	defer stop()
	if build, err := readAttrIndexBuild(repoPath); !errors.Is(err, errCacheToRebuild) {
		return build, err
	}

	cursor, err := history.Head(repoPath)
	if err != nil {
		return nil, newErrHistoryRead(err)
	}
	nodePaths, err := scanAllTreeNodeFiles(repoPath)
	if err != nil {
		return nil, err
	}
	nodes, err := readTreeNodes(ctx, nodePaths)
	if err != nil {
		return nil, err
	}
	shards := map[string]*attrShard{}
	for _, n := range nodes {
		if n.Type != types.TreeNodeTypeAsset {
			continue
		}
		for k, v := range n.LiveAttrs() {
			if shards[k] == nil {
				shards[k] = &attrShard{Cursor: cursor, Values: map[string][]string{}}
			}
			shards[k].Values[v.Value] = append(shards[k].Values[v.Value], n.ID)
		}
	}

	for k, s := range shards {
		for _, uids := range s.Values {
			slices.Sort(uids)
		}
		if err := writeAttrShard(repoPath, k, s); err != nil {
			return nil, newErrDBInternal(err, "failed to write attribute shard "+k)
		}
	}
	if err := removeStaleAttrShards(repoPath, shards); err != nil {
		return nil, err
	}
	build := &attrIndexBuild{Cursor: cursor, Keys: slices.Sorted(maps.Keys(shards))}
	if err := writeAttrIndexBuild(repoPath, build); err != nil {
		return nil, newErrDBInternal(err, "failed to write the attribute index build")
	}
	return build, nil
}

func removeStaleAttrShards(repoPath string, keep map[string]*attrShard) error {
	entries, err := os.ReadDir(pathAttrIndex(repoPath))
	if err != nil && !fsutil.IsNotExist(err) {
		return newErrDBInternal(err, "failed to list the attribute index")
	}
	for _, e := range entries {
		key, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || keep[key] != nil || types.CheckAttrKey(key) != nil {
			continue
		}
		if err := os.Remove(pathAttrShard(repoPath, key)); err != nil && !fsutil.IsNotExist(err) {
			return newErrDBInternal(err, "failed to remove attribute shard "+key)
		}
	}
	return nil
}

// readAttrShard reads the shard of key, confirming a missing file by tries reads: a shard missing is
// nil, one unreadable or of another format errCacheToRebuild.
func readAttrShard(repoPath, key string, tries int) (*attrShard, error) {
	file, err := readCacheFile[[][]string](pathAttrShard(repoPath, key), attrIndexFormat, tries)
	if errors.Is(err, errCacheMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := &attrShard{Cursor: file.Cursor, Values: make(map[string][]string, len(file.Data))}
	for _, row := range file.Data {
		if len(row) > 1 {
			s.Values[row[0]] = row[1:]
		}
	}
	return s, nil
}

// writeAttrShard writes the shard of key: rows [value, uids...], sorted by value.
func writeAttrShard(repoPath, key string, s *attrShard) error {
	rows := make([][]string, 0, len(s.Values))
	for _, v := range slices.Sorted(maps.Keys(s.Values)) {
		rows = append(rows, append([]string{v}, s.Values[v]...))
	}
	return writeCacheFile(pathAttrShard(repoPath, key), &cacheFile[[][]string]{
		Format: attrIndexFormat,
		Cursor: s.Cursor,
		Data:   rows,
	})
}

// readAttrIndexBuild reads what the last full build left: missing, unreadable or of another format is
// errCacheToRebuild.
func readAttrIndexBuild(repoPath string) (*attrIndexBuild, error) {
	file, err := readCacheFile[[]string](pathAttrIndexBuild(repoPath), attrIndexFormat, 1)
	if err != nil {
		return nil, err
	}
	return &attrIndexBuild{Cursor: file.Cursor, Keys: file.Data}, nil
}

func writeAttrIndexBuild(repoPath string, build *attrIndexBuild) error {
	return writeCacheFile(pathAttrIndexBuild(repoPath), &cacheFile[[]string]{
		Format: attrIndexFormat,
		Cursor: build.Cursor,
		Data:   build.Keys,
	})
}

func readTries(confirm bool) int {
	if confirm {
		return 3
	}
	return 1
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
