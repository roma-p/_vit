package db

import (
	"context"
	"encoding/json"
	"os"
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
	Type      types.AssetDependencyType `json:"type"`
	RepoUID   string                    `json:"repo_uid"`
	AssetUID  string                    `json:"asset_uid"`
	AssetPath string                    `json:"asset_path"`
}

// ListReaders returns the readers of the asset assetUID of repoPath.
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
		isReaderOfTheAsset := strings.HasPrefix(f.Name(), prefix)
		if !isReaderOfTheAsset {
			continue
		}
		h := fsutil.NewJSONHandlerFromPath(fsutil.PathOS(dir, f.Name()), &Reader{})
		if err := h.Read(); err != nil {
			return nil, newErrDBInternal(err, "could not read the reader "+f.Name())
		}
		readers = append(readers, *h.Data)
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
		return newErrDBInternal(err, "could not encode the reader "+reader.AssetPath)
	}
	opctx.JSONPool.WriteFileOnFlush(path, data)
	return nil
}

// readerOf is the reader that asset is, for a dependency of type t.
func readerOf(asset *types.Asset, t types.AssetDependencyType) Reader {
	return Reader{Type: t, RepoUID: asset.RepoUID, AssetUID: asset.AssetUID, AssetPath: asset.AssetPath}
}

// -- FILE LOCAL -------------------------------------------------------------

// pathReader is the file of a reader of an asset, in the shard of the asset read: listing one shard
// finds every reader of an asset.
func pathReader(repoPath, assetUID string, reader Reader) string {
	id := assetUID + "," + reader.RepoUID + "," + reader.AssetUID + "," + string(reader.Type)
	return fsutil.StorePath(repoPath, types.StoreKindReader, id, ".json")
}
