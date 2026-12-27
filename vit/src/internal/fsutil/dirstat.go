package fsutil

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"vit/internal/types"
)

// NewDirStatFromDir walk given dir to build a DirStat object from it.
// DirStat only tracks files, not dir (like git)
//
// isSkipped, when given, tells which paths (internal, relative to path) to leave out: a file left out
// is not tracked, a folder left out is not walked at all.
func NewDirStatFromDir(ctx context.Context, path string, isSkipped func(rel string, isDir bool) bool) (*types.DirStat, error) {
	ret := types.NewDirStat(path)

	path = PathOS(path)

	var files []string
	if err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		isRoot := p == path
		if isSkipped != nil && !isRoot {
			rel, err := RelInternal(path, p)
			if err != nil {
				return err
			}
			if isSkipped(rel, d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	stats := make([]types.FileStat, len(files))
	if err := ForEach(ctx, IOWorkers, Indices(len(files)), func(i int) error {
		info, err := os.Lstat(files[i])
		if err != nil {
			return err
		}
		stats[i] = types.FileStat{Size: info.Size(), MTime: info.ModTime()}
		return nil
	}); err != nil {
		return nil, err
	}
	for i, p := range files {
		rel, err := RelInternal(path, p) // path stored in FileStat are always internal!
		if err != nil {
			return nil, err
		}
		ret.Data[rel] = stats[i]
	}

	return ret, nil
}
