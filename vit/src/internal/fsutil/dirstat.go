package fsutil

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"vit/internal/types"
)

// NewDirStatFromDir walk given dir to build a DirStat object from it.
// DirStat only tracks files, not dir (like git)
//
// skipRootDirs names direct children of path to skip entirely
// (to not track dependencies)
func NewDirStatFromDir(ctx context.Context, path string, skipRootDirs ...string) (*types.DirStat, error) {
	ret := types.NewDirStat(path)

	path = PathOS(path)

	var files []string
	if err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if len(skipRootDirs) > 0 {
			if rel, rerr := RelInternal(path, p); rerr == nil && slices.Contains(skipRootDirs, rel) {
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
