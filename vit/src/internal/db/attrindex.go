package db

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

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

type attrIndexBuild struct {
	Cursor history.Cursor `json:"cursor"`
	Format int            `json:"format"`
	Keys   []string       `json:"keys"`
}

const attrIndexFormat = 2

// attrShardRewriteLag is how many history entries a shard file may lag behind before it is rewritten
// though none of its values changed.
var attrShardRewriteLag = 1000

type attrShardFile struct {
	Cursor history.Cursor `json:"cursor"`
	Values [][]string     `json:"values"`
}

func NewAttrIndex(repoPath string) *AttrIndex {
	return &AttrIndex{repoPath: repoPath, shards: map[string]*attrShard{}}
}

func InitAttrIndex(repoPath string) error {
	build := &attrIndexBuild{Cursor: history.Cursor{}, Format: attrIndexFormat}
	if err := fsutil.NewJSONHandlerFromPath(pathAttrIndexBuild(repoPath), build).Write(); err != nil {
		return newErrDBInternal(err, "failed to write the attribute index build")
	}
	return nil
}

// get resolve shards for given set of attr keys.
func (i *AttrIndex) get(ctx context.Context, keys []string) (map[string]*attrShard, error) {
	if i.build == nil {
		build, err := readAttrIndexFile[attrIndexBuild](pathAttrIndexBuild(i.repoPath))
		if err != nil {
			return nil, err
		}
		if build == nil || build.Format != attrIndexFormat {
			if build, err = buildAttrIndex(ctx, i.repoPath); err != nil {
				return nil, err
			}
		}
		i.build = build
	}
	out := make(map[string]*attrShard, len(keys))
	for _, k := range keys {
		s := i.shards[k]
		if s == nil {
			built := slices.Contains(i.build.Keys, k)
			var err error
			if s, err = readAttrShard(i.repoPath, k, readTries(built)); err != nil {
				return nil, err
			}
			if s == nil && built {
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
	// 1. read the history once from the oldest cursor.
	located, next, err := history.ReadSinceAt(i.repoPath, oldestCursor(shards))
	if err != nil {
		return newErrDBInternal(err, "failed to read the history")
	}

	// 2. keep the cursor before an entry whose transaction still runs: its node may not be written yet.
	live, err := liveTransactionTokens(context.Background(), i.repoPath, located)
	if err != nil {
		return err
	}
	held := map[string]bool{}
	for _, l := range located {
		if l.Entry.Tx != "" && live[l.Entry.Tx] && !held[l.Stream] {
			held[l.Stream] = true
			next[l.Stream] = l.At
		}
	}

	changedKeys := map[string]bool{}

	// 3. collect each touched uid with the asked keys it touches
	touched := map[string][]string{}
	for _, l := range located {
		e := l.Entry
		if len(e.NodeID) < 2 {
			continue
		}
		for _, c := range e.Attrs {
			if shards[c.Key] != nil && !slices.Contains(touched[e.NodeID], c.Key) {
				touched[e.NodeID] = append(touched[e.NodeID], c.Key)
			}
		}
	}

	// 4. read each relevant tree node, side by side
	uids := slices.Sorted(maps.Keys(touched))
	nodes := make([]*types.TreeNode, len(uids))
	err = fsutil.ForEach(context.Background(), fsutil.IOWorkers, fsutil.Indices(len(uids)), func(at int) error {
		node, err := readAttrIndexFileTries[types.TreeNode](treeNodeJSONPath(i.repoPath, uids[at]), readTries(true))
		nodes[at] = node
		return err
	})
	if err != nil {
		return err
	}

	for at, uid := range uids {
		node := nodes[at]
		keys := touched[uid]

		// a deleted asset (nil) or a removed key (tombstone) has no live value
		live := map[string]types.AttrValue{}
		if node != nil && node.Type == types.TreeNodeTypeAsset {
			live = node.LiveAttrs()
		}

		// 5. update with live value.
		for _, k := range keys {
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

	// 6. move every asked shard to the same cursor; write it only when its values changed or when the
	//    history to replay behind its file grew too long.
	historyBehindIsLong := len(located) >= attrShardRewriteLag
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

// liveTransactionTokens lists the shards of the transactions the entries were recorded by: a token
// is live while a file of it is kept alive there.
func liveTransactionTokens(ctx context.Context, repoPath string, located []history.Located) (map[string]bool, error) {
	shards := map[string]bool{}
	for _, l := range located {
		if l.Entry.Tx != "" {
			shards[types.TransactionShardPrefix(l.Entry.AssetPath)] = true
		}
	}
	dirs := slices.Collect(maps.Keys(shards))
	tokens := make([][]string, len(dirs))
	err := fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(dirs)), func(i int) error {
		dir := fsutil.PathOS(repoPath, ".vit", "transaction", types.TransactionShardName(dirs[i]))
		entries, err := os.ReadDir(dir)
		if fsutil.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, e := range entries {
			token := types.TransactionFileToken(e.Name())
			if token == "" {
				continue
			}
			if info, err := e.Info(); err == nil && fsutil.NowOn(dir, info).Sub(info.ModTime()) > fsutil.LockAcquireTimeout {
				continue
			}
			tokens[i] = append(tokens[i], token)
		}
		return nil
	})
	if err != nil {
		return nil, newErrDBInternal(err, "failed to list the transactions")
	}
	live := map[string]bool{}
	for _, t := range slices.Concat(tokens...) {
		live[t] = true
	}
	return live, nil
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
	if build, err := readAttrIndexFile[attrIndexBuild](pathAttrIndexBuild(repoPath)); err != nil || build != nil && build.Format == attrIndexFormat {
		return build, err
	}

	cursor, err := history.Head(repoPath)
	if err != nil {
		return nil, newErrDBInternal(err, "failed to read the history head")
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
	build := &attrIndexBuild{Cursor: cursor, Format: attrIndexFormat, Keys: slices.Sorted(maps.Keys(shards))}
	if err := fsutil.NewJSONHandlerFromPath(pathAttrIndexBuild(repoPath), build).Write(); err != nil {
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

func readAttrShard(repoPath, key string, tries int) (*attrShard, error) {
	var data []byte
	err := retryRead(tries, func() error {
		var rerr error
		data, rerr = os.ReadFile(pathAttrShard(repoPath, key))
		return rerr
	})
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	var f attrShardFile
	if err == nil {
		err = json.Unmarshal(data, &f)
	}
	if err != nil {
		return nil, newErrDBInternal(err, "failed to read attribute shard "+key)
	}
	s := &attrShard{Cursor: f.Cursor, Values: make(map[string][]string, len(f.Values))}
	for _, row := range f.Values {
		if len(row) > 1 {
			s.Values[row[0]] = row[1:]
		}
	}
	return s, nil
}

func writeAttrShard(repoPath, key string, s *attrShard) error {
	f := attrShardFile{Cursor: s.Cursor, Values: make([][]string, 0, len(s.Values))}
	for _, v := range slices.Sorted(maps.Keys(s.Values)) {
		f.Values = append(f.Values, append([]string{v}, s.Values[v]...))
	}
	return fsutil.WriteFileAtomic(pathAttrShard(repoPath, key), 0o644, func(file *os.File) error {
		return json.NewEncoder(file).Encode(f)
	})
}

func readAttrIndexFile[T any](path string) (*T, error) {
	return readAttrIndexFileTries[T](path, 1)
}

func readAttrIndexFileTries[T any](path string, tries int) (*T, error) {
	var data *T
	err := retryRead(tries, func() error {
		h, rerr := fsutil.NewJSONHandlerFromFile[T](path)
		if rerr == nil {
			data = h.Data
		}
		return rerr
	})
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, newErrDBInternal(err, "failed to read "+path)
	}
	return data, nil
}

func readTries(confirm bool) int {
	if confirm {
		return 3
	}
	return 1
}

func retryRead(tries int, read func() error) error {
	var err error
	for attempt := range tries {
		if attempt > 0 {
			time.Sleep(time.Duration(20*attempt*attempt) * time.Millisecond)
		}
		if err = read(); err == nil || !fsutil.IsNotExist(err) && !fsutil.IsTransient(err) {
			return err
		}
	}
	return err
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
