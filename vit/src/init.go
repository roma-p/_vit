package vit

import (
	"context"
	"fmt"
	"os"
	"vit/internal/cache"

	"vit/internal/config"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/types"
)

func (c *Client) InitRepo(ctx context.Context, path string) (*types.StringResult, error) {
	c.logger.Info("InitRepo", "path", path)
	path, err := resolveUserPath(ctx, path)
	if err != nil {
		return nil, err
	}

	// Check if directory already exists
	if _, err := os.Stat(path); err == nil {
		return nil, types.NewVitError(
			types.ErrPathTaken, []string{"directory already exists: " + path}, []any{"path", path},
		)
	} else if !fsutil.IsNotExist(err) {
		return nil, newRepoInitFailed(path, err, "can't access directory")
	}

	// Check if parent directory exists
	parentDir := fsutil.DirOS(path)
	if _, err := os.Stat(parentDir); fsutil.IsNotExist(err) {
		return nil, types.NewVitError(
			types.ErrPathNotFound, []string{"parent directory does not exist: " + parentDir}, []any{"path", path},
		)
	}

	// Check if trying to create repo within an existing repo
	// Use ignoreNonExisting=true since path doesn't exist yet
	if existingRepo, _, err := fsutil.FindVitRepoFromPath(path, true); err == nil {
		return nil, types.NewVitError(
			types.ErrNestedRepo,
			[]string{
				fmt.Sprintf("a repo already exists at: %s", existingRepo),
				"cannot create a vit repo within another vit repo",
			},
			[]any{"path", path, "repo", existingRepo},
		)
	}

	dirs := []string{
		fsutil.PathOS(path, ".vit", "cache"),
		fsutil.PathOS(path, ".vit", "blob"),
		fsutil.PathOS(path, ".vit", "transaction"),
	}
	dirs = append(dirs, fsutil.StoreShardDirs(path)...)

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			// Clean up partially created repo
			os.RemoveAll(path)
			return nil, newRepoInitFailed(path, err, "failed to create directory: "+dir)
		}
	}

	if err := config.InitRepoConfig(path, ""); err != nil {
		return nil, err
	}
	if err := cache.InitTreeIndex(path); err != nil {
		return nil, err
	}
	if err := db.InitAttrIndex(path); err != nil {
		return nil, err
	}

	return &types.StringResult{String: path}, nil
}

func newRepoInitFailed(path string, err error, message string) error {
	return types.NewInternalVitError(types.ErrRepoInitFailed, err, []string{message}, []any{"path", path})
}
