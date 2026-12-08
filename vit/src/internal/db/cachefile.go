package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"vit/internal/fsutil"
	"vit/internal/history"
)

// cacheFile is a cache file kept up to date from the history: its data, with its format and the history
// cursor it is up to date with, written together.
type cacheFile[T any] struct {
	Format int            `json:"format"`
	Cursor history.Cursor `json:"cursor"`
	Data   T              `json:"data"`
}

// errCacheToRebuild reports a cache file to rebuild from the store: missing, unreadable or of another
// format. errCacheMissing is the missing case, for a cache whose files may lawfully not exist yet.
var (
	errCacheToRebuild = errors.New("cache to rebuild")
	errCacheMissing   = fmt.Errorf("%w: missing", errCacheToRebuild)
)

// readCacheFile reads a cache file of format, confirming a missing file by tries reads: one missing is
// errCacheMissing, one unreadable or of another format errCacheToRebuild.
func readCacheFile[T any](path string, format int, tries int) (*cacheFile[T], error) {
	var data []byte
	err := fsutil.RetryRead(tries, func() error {
		var rerr error
		data, rerr = os.ReadFile(path)
		return rerr
	})
	if fsutil.IsNotExist(err) {
		return nil, errCacheMissing
	}
	if err != nil {
		return nil, err
	}
	var file cacheFile[T]
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, errCacheToRebuild
	}
	isOtherFormat := file.Format != format
	if isOtherFormat {
		return nil, errCacheToRebuild
	}
	return &file, nil
}

// writeCacheFile writes a cache file atomically: a reader sees the former one or this one, whole.
func writeCacheFile[T any](path string, file *cacheFile[T]) error {
	return fsutil.WriteFileAtomic(path, 0o644, func(f *os.File) error {
		return json.NewEncoder(f).Encode(file)
	})
}

// forgetCacheFile removes a cache file, so that it is rebuilt by the next reader.
func forgetCacheFile(path string) error {
	err := os.Remove(path)
	isGoneAlready := fsutil.IsNotExist(err)
	if err != nil && !isGoneAlready {
		return newErrDBInternal(err, "failed to remove the cache file "+path)
	}
	return nil
}

// rebuildCache rebuilds a cache from the store, once: under the rebuild lock, the cache is read again,
// since another process may have rebuilt it while this one waited, and built only when it is still to
// rebuild. The history head is taken before build reads the store: what changes during the read is
// replayed after.
func rebuildCache[T any](
	ctx context.Context,
	repoPath string,
	lockPath string,
	readBack func() (T, error),
	build func(head history.Cursor) (T, error),
) (T, error) {
	var none T
	stop, err := fsutil.AcquireExclusiveLockWithKeepalive(ctx, lockPath)
	if err != nil {
		return none, newErrDBInternal(err, "failed to lock the cache rebuild "+lockPath)
	}
	defer stop()

	rebuilt, err := readBack()
	isStillToRebuild := errors.Is(err, errCacheToRebuild)
	if !isStillToRebuild {
		if err != nil {
			return none, newErrDBInternal(err, "failed to read the cache of "+lockPath)
		}
		return rebuilt, nil
	}

	head, err := history.Head(repoPath)
	if err != nil {
		return none, newErrHistoryRead(err)
	}
	return build(head)
}

// cacheRewriteLag is how many history entries a cache file may lag behind before it is rewritten though
// none of its data changed.
var cacheRewriteLag = 1000

// cacheMustBeWritten tells whether a cache file is written after following the history: when its data
// changed, or when the history to read again behind it grew too long.
func cacheMustBeWritten(dataChanged bool, entriesRead int) bool {
	historyBehindIsLong := entriesRead >= cacheRewriteLag
	return dataChanged || historyBehindIsLong
}
