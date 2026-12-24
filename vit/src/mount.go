package vit

import (
	"context"
	"strings"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// MountAdd declares a mount point of the repo besides master: a directory, on another disk, that will
// hold the blob stores and workspaces of the assets created on it. The directory gets the mount's marker;
// the repo config records the mount under a new UID, the same on every site, at this site's path.
func (c *Client) MountAdd(ctx context.Context, repoPath, name, mountPath string) (*types.MountResult, error) {
	c.logger.Info("MountAdd", "repo", repoPath, "name", name, "path", mountPath)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	path, err := resolveUserPath(ctx, mountPath)
	if err != nil {
		return nil, err
	}
	var result *types.MountResult
	isMarked := false
	err = c.withConfigWrite(ctx, repoPath, func(opctx *opcontext.OperationContext, _ string) error {
		mount := types.Mount{UID: fsutil.GenerateUID(8), Name: name, Path: path}
		if err := config.AddMount(opctx.Config(), mount); err != nil {
			return err
		}
		opctx.RecordConfigChange(types.CommandMountAdd, "mount "+name+" ("+mount.UID+") at "+path)
		isMarked = true
		result = &types.MountResult{Mounts: []types.MountResultData{{Mount: mount, Status: types.MountOK}}}
		return nil
	})
	if err != nil && isMarked {
		config.RemoveMountMarker(path)
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

// MountLs lists the mount points of the repo on this site: master, the repo root, then the other ones by
// name, each with its status on this workstation.
func (c *Client) MountLs(ctx context.Context, repoPath string) (*types.MountResult, error) {
	c.logger.Info("MountLs", "repo", repoPath)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	var result *types.MountResult
	err := c.withOperation(ctx, repoPath, func(opctx *opcontext.OperationContext, _ string) error {
		cfg := opctx.Config()
		master := types.Mount{Name: types.MasterMount, Path: opctx.RepoPath()}
		result = &types.MountResult{Mounts: []types.MountResultData{{Mount: master, Status: types.MountOK}}}
		for _, m := range cfg.MountList() {
			result.Mounts = append(result.Mounts, types.MountResultData{Mount: m, Status: config.MountStatus(cfg, m)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// -- FILE LOCAL -------------------------------------------------------------

// mountToCreateOn returns the mount named name of the repo repoUID, for an asset created there: master for
// none. A name the repo does not declare, or a mount this workstation does not have, is refused.
func mountToCreateOn(opctx *opcontext.OperationContext, repoUID, name string) (types.Mount, error) {
	master, err := opctx.MountOf(&types.Asset{RepoUID: repoUID})
	isMaster := name == "" || name == types.MasterMount
	if err != nil || isMaster {
		return master, err
	}
	cfg := opctx.RefConfigs[repoUID]
	mounts := cfg.MountList()
	names := []string{types.MasterMount}
	for _, m := range mounts {
		names = append(names, m.Name)
		if m.Name != name {
			continue
		}
		status := config.MountStatus(cfg, m)
		if status != types.MountOK {
			return types.Mount{}, types.NewVitError(
				types.ErrPathNotFound,
				[]string{"the mount " + name + " is " + status + " on this workstation: " + m.Path},
				[]any{"mount", name, "path", m.Path, "status", status},
			)
		}
		return m, nil
	}
	return types.Mount{}, types.NewVitError(
		types.ErrInvalidInut,
		[]string{"no mount named " + name + " in the repo, its mounts: " + strings.Join(names, ", ")},
		[]any{"mount", name},
	)
}
