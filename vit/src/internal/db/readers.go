package db

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"
	"vit/internal/cache"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// Reader is an asset reading an asset of the store it is kept in, as a source or as the origin of a
// product. It is written there by source add and product add, which read that asset anyway: they are
// the only operations making a dependency point at another asset; pull, push, snapshot, tag and branch
// add only change which version of the same asset is read, and the reading asset holds that. An
// operation that one day points a dependency at another asset must write the reader too. A reader is
// never removed by an operation: one that no longer reads the asset only costs a useless read of it.
type Reader struct {
	Type     types.AssetDependencyType `json:"type"`
	RepoUID  string                    `json:"repo_uid"`
	AssetUID string                    `json:"asset_uid"`
}

// GetSourceConsumers finds the branches whose source follows spec, through the readers of its asset. The
// readers of a repo that cannot be reached are returned apart.
func GetSourceConsumers(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	spec *types.Ref,
) (*SourceConsumers, error) {
	readers, unreachable, err := readerAssets(ctx, opctx, spec, types.AssetDependencySource)
	if err != nil {
		return nil, err
	}
	found := &SourceConsumers{Unreachable: unreachable}
	for _, r := range readers {
		for _, branchName := range slices.Sorted(maps.Keys(r.asset.Branches)) {
			dependencies := r.asset.Branches[branchName].Dependencies
			for _, name := range slices.Sorted(maps.Keys(dependencies)) {
				dep := dependencies[name]
				followsSpec := dep.Type == types.AssetDependencySource && dep.RefSpec != nil && dep.RefSpec.Key() == spec.Key()
				if !followsSpec {
					continue
				}
				found.Branches = append(found.Branches, SourceConsumer{
					Branch: types.NewRefBranch(r.repo, r.asset.AssetPath, branchName),
					Name:   name,
				})
			}
		}
	}
	return found, nil
}

// SourceConsumers is what GetSourceConsumers found: the branches to move, and the readers it could not
// reach.
type SourceConsumers struct {
	Branches    []SourceConsumer
	Unreachable []types.UnreachableReaders
}

// SourceConsumer is a branch reading a spec as its source Name.
type SourceConsumer struct {
	Branch *types.Ref
	Name   string
}

// ListReaders returns the readers of the asset assetUID of repoPath, from the names of their files alone.
func ListReaders(repoPath, assetUID string) ([]Reader, error) {
	dir := fsutil.StoreShardDir(repoPath, types.StoreKindReader, assetUID)
	files, err := os.ReadDir(dir)
	if fsutil.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, newErrDBInternal(err, "could not list the readers of "+assetUID)
	}
	prefix := fsutil.StorePrefix(types.StoreKindReader) + assetUID + ","
	var readers []Reader
	for _, f := range files {
		id, isReaderOfTheAsset := fsutil.StoreIDOf(types.StoreKindReader, f.Name(), ".json")
		if !isReaderOfTheAsset || !strings.HasPrefix(f.Name(), prefix) {
			continue
		}
		parts := strings.Split(id, ",")
		isWellNamed := len(parts) == 4
		if !isWellNamed {
			continue
		}
		readers = append(readers, Reader{RepoUID: parts[1], AssetUID: parts[2], Type: types.AssetDependencyType(parts[3])})
	}
	return readers, nil
}

// addReader records, through the pool, that reader reads the asset of target, in the store of target. A
// reader recorded already is not written again: re-pinning a source writes nothing in the repo it reads.
func addReader(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	target *types.Ref,
	reader Reader,
) error {
	targetAsset, err := GetJSONAssetFromRef(ctx, opctx, target, false)
	if err != nil {
		return err
	}
	path := pathReader(target.RepoPath, targetAsset.Data.AssetUID, reader)
	_, err = os.Stat(path)
	isRecordedAlready := err == nil
	if isRecordedAlready {
		return nil
	}
	data, err := json.Marshal(&reader)
	if err != nil {
		return newErrDBInternal(err, "could not encode the reader "+reader.AssetUID)
	}
	opctx.JSONPool.WriteFileOnFlush(path, data)
	return nil
}

// readerOf is the reader that asset is, for a dependency of type t.
func readerOf(asset *types.Asset, t types.AssetDependencyType) Reader {
	return Reader{Type: t, RepoUID: asset.RepoUID, AssetUID: asset.AssetUID}
}

// -- FILE LOCAL -------------------------------------------------------------

// readerAssets reads again the assets reading the asset of target with a dependency of type t, since
// they are the truth of what they read: in parallel in each repo that can be reached, with their repo
// and path set. A reading asset gone, or out of its tree, is skipped. The readers of a repo that cannot
// be reached are returned apart.
func readerAssets(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	target *types.Ref,
	t types.AssetDependencyType,
) ([]readerAsset, []types.UnreachableReaders, error) {
	found, unreachable, err := readerAssetsOfAll(ctx, opctx, []*types.Ref{target}, t)
	if err != nil {
		return nil, nil, err
	}
	return found[0], unreachable, nil
}

// readerAssetsOfAll is readerAssets for many targets at once, the reading assets of each sorted by repo
// then path: the readers of every target are listed in parallel, then the reading assets of them all are
// read in one parallel pass per repo, each once.
func readerAssetsOfAll(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	targets []*types.Ref,
	t types.AssetDependencyType,
) ([][]readerAsset, []types.UnreachableReaders, error) {
	// 1. the asset of each target, then the readers of each, listed in parallel.
	assetUIDs := make([]string, len(targets))
	for at, target := range targets {
		asset, err := GetJSONAssetFromRef(ctx, opctx, target, false)
		if err != nil {
			return nil, nil, err
		}
		assetUIDs[at] = asset.Data.AssetUID
	}
	readers := make([][]Reader, len(targets))
	err := fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(targets)), func(at int) error {
		listed, err := ListReaders(targets[at].RepoPath, assetUIDs[at])
		readers[at] = listed
		return err
	})
	if err != nil {
		return nil, nil, err
	}

	// 2. the reading assets of type t, grouped by the repo they are in, each read once.
	uidsByRepo := map[string]map[string]bool{}
	readersInRepo := map[string]int{}
	for _, listed := range readers {
		for _, r := range listed {
			if r.Type != t {
				continue
			}
			if uidsByRepo[r.RepoUID] == nil {
				uidsByRepo[r.RepoUID] = map[string]bool{}
			}
			uidsByRepo[r.RepoUID][r.AssetUID] = true
			readersInRepo[r.RepoUID]++
		}
	}
	read := map[readerKey]readerAsset{}
	var unreachable []types.UnreachableReaders
	for _, repoUID := range slices.Sorted(maps.Keys(uidsByRepo)) {
		repo := opctx.RepoRefFor(repoUID)
		if !isReachableRepo(repo.Path) {
			unreachable = append(unreachable, types.UnreachableReaders{Repo: repoNameOf(repo), Readers: readersInRepo[repoUID]})
			continue
		}
		inRepo, err := readerAssetsInRepo(ctx, opctx, repo, slices.Sorted(maps.Keys(uidsByRepo[repoUID])))
		if err != nil {
			return nil, nil, err
		}
		for _, r := range inRepo {
			read[readerKey{repoUID: repoUID, assetUID: r.asset.AssetUID}] = r
		}
	}

	// 3. for each target, its reading assets.
	found := make([][]readerAsset, len(targets))
	for at, listed := range readers {
		for _, r := range listed {
			asset, isRead := read[readerKey{repoUID: r.RepoUID, assetUID: r.AssetUID}]
			if r.Type == t && isRead {
				found[at] = append(found[at], asset)
			}
		}
		slices.SortFunc(found[at], func(a, b readerAsset) int {
			return cmp.Or(strings.Compare(a.repo.UID, b.repo.UID), strings.Compare(a.asset.AssetPath, b.asset.AssetPath))
		})
	}
	return found, unreachable, nil
}

type readerAsset struct {
	asset *types.Asset
	repo  *types.RepoRef
}

type readerKey struct {
	repoUID, assetUID string
}

// readerAssetsInRepo reads the assets of a repo, in parallel, sorted by path.
func readerAssetsInRepo(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repo *types.RepoRef,
	assetUIDs []string,
) ([]readerAsset, error) {
	treeIndex, err := opctx.TreeIndex(ctx, repo.Path)
	if err != nil {
		return nil, err
	}
	paths := assetPathsOf(treeIndex, assetUIDs)
	uids := slices.Sorted(maps.Keys(paths))
	assets := make([]*types.Asset, len(uids))
	err = fsutil.ForEach(ctx, fsutil.IOWorkers, fsutil.Indices(len(uids)), func(at int) error {
		asset, err := readAsset(opctx, repo, paths[uids[at]], uids[at])
		isGone := fsutil.IsNotExist(err)
		if isGone {
			return nil
		}
		assets[at] = asset
		return err
	})
	if err != nil {
		return nil, newErrDBInternal(err, "could not read the readers in "+repo.Path)
	}
	var found []readerAsset
	for _, asset := range assets {
		if asset != nil {
			found = append(found, readerAsset{asset: asset, repo: repo})
		}
	}
	slices.SortFunc(found, func(a, b readerAsset) int { return strings.Compare(a.asset.AssetPath, b.asset.AssetPath) })
	return found, nil
}

// assetPathsOf returns the path of each of uids in the tree index: an asset not in the tree has none.
func assetPathsOf(treeIndex *cache.TreeIndex, uids []string) map[string]string {
	wanted := make(map[string]bool, len(uids))
	for _, uid := range uids {
		wanted[uid] = true
	}
	paths := make(map[string]string, len(uids))
	for _, entry := range treeIndex.IDToPath {
		isWanted := wanted[entry.AssetUID]
		if entry.Type == types.TreeNodeTypeAsset && isWanted {
			paths[entry.AssetUID] = entry.Data
		}
	}
	return paths
}

// isReachableRepo tells whether a repo is on this machine: its path is known and holds a repo.
func isReachableRepo(repoPath string) bool {
	if repoPath == "" {
		return false
	}
	_, err := os.Stat(fsutil.PathOS(repoPath, ".vit"))
	return err == nil
}

// repoNameOf names a repo for the user: its path when known, its uid otherwise.
func repoNameOf(repo *types.RepoRef) string {
	if repo.Path != "" {
		return repo.Path
	}
	return repo.UID
}

// pathReader is the file of a reader of an asset, in the shard of the asset read: listing one shard
// finds every reader of an asset.
func pathReader(repoPath, assetUID string, reader Reader) string {
	id := assetUID + "," + reader.RepoUID + "," + reader.AssetUID + "," + string(reader.Type)
	return fsutil.StorePath(repoPath, types.StoreKindReader, id, ".json")
}
