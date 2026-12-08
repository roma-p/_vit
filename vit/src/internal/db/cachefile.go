package db

import (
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
