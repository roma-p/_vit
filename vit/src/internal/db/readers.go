package db

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strings"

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

// GetSourceConsumers finds the branches whose source follows spec, through the readers of its asset: each
// reading asset is read again, since it is the truth of what it reads. The readers of a repo that cannot
// be reached are returned apart.
func GetSourceConsumers(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	spec *types.Ref,
) (*SourceConsumers, error) {
	// 1. the readers of the asset of spec reading it as a source, grouped by the repo they are in.
	specAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, spec, false)
	if err != nil {
		return nil, err
	}
	readers, err := ListReaders(spec.RepoPath, specAsset.Data.AssetUID)
	if err != nil {
		return nil, err
	}
	readersByRepo := map[string][]string{}
	for _, r := range readers {
		isSource := r.Type == types.AssetDependencySource
		if !isSource {
			continue
		}
		readersByRepo[r.RepoUID] = append(readersByRepo[r.RepoUID], r.AssetUID)
	}

	// 2. in each repo that can be reached, the branches of its reading assets that follow spec.
	found := &SourceConsumers{}
	for _, repoUID := range slices.Sorted(maps.Keys(readersByRepo)) {
		assetUIDs := readersByRepo[repoUID]
		repo := opctx.RepoRefFor(repoUID)
		if !isReachableRepo(repo.Path) {
			found.Unreachable = append(found.Unreachable, types.UnreachableReaders{
				Repo:    repoNameOf(repo),
				Readers: len(assetUIDs),
			})
			continue
		}
		consumers, err := sourceConsumersInRepo(ctx, opctx, dbClient, repo, assetUIDs, spec)
		if err != nil {
			return nil, err
		}
		found.Branches = append(found.Branches, consumers...)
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
	dbClient *Client,
	target *types.Ref,
	reader Reader,
) error {
	targetAsset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, target, false)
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

// sourceConsumersInRepo reads the reading assets of a repo, in parallel, and returns their branches whose
// source follows spec. A reading asset gone, or that no longer reads spec, gives none.
func sourceConsumersInRepo(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *Client,
	repo *types.RepoRef,
	assetUIDs []string,
	spec *types.Ref,
) ([]SourceConsumer, error) {
	assets, _, err := fsutil.ReadStoreObjects[types.Asset](ctx, repo.Path, types.StoreKindAsset, assetUIDs, readTries(true))
	if err != nil {
		return nil, newErrDBInternal(err, "could not read the readers of "+spec.RelativePath())
	}
	treeIndex, err := dbClient.GetTreeIndex(ctx, opctx, repo.Path)
	if err != nil {
		return nil, err
	}
	paths := assetPathsOf(treeIndex, assets)

	var consumers []SourceConsumer
	for _, uid := range slices.Sorted(maps.Keys(assets)) {
		path, isInTheTree := paths[uid]
		if !isInTheTree {
			continue
		}
		asset := assets[uid]
		for _, branchName := range slices.Sorted(maps.Keys(asset.Branches)) {
			dependencies := asset.Branches[branchName].Dependencies
			for _, name := range slices.Sorted(maps.Keys(dependencies)) {
				dep := dependencies[name]
				followsSpec := dep.Type == types.AssetDependencySource && dep.RefSpec != nil && dep.RefSpec.Key() == spec.Key()
				if !followsSpec {
					continue
				}
				consumers = append(consumers, SourceConsumer{
					Branch: types.NewRefBranch(repo, path, branchName),
					Name:   name,
				})
			}
		}
	}
	return consumers, nil
}

// assetPathsOf finds the path of each asset in the tree index of its repo.
func assetPathsOf(treeIndex *TreeIndex, assets map[string]*types.Asset) map[string]string {
	paths := make(map[string]string, len(assets))
	for _, entry := range treeIndex.IDToPath {
		_, isWanted := assets[entry.AssetUID]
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
