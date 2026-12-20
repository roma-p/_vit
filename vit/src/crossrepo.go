package vit

import (
	"context"

	"vit/internal/config"
	"vit/internal/types"
)

func (c *Client) registerCrossRepo(ctx context.Context, a, b *types.Ref) {
	if a.RepoUID == b.RepoUID {
		return
	}
	if err := config.RegisterRepo(ctx, a.RepoPath, b.RepoUID, b.RepoPath); err != nil {
		c.logger.Warn("cross-repo: register mapping failed", "in", a.RepoPath, "uid", b.RepoUID, "err", err)
	}
	if err := config.RegisterRepo(ctx, b.RepoPath, a.RepoUID, a.RepoPath); err != nil {
		c.logger.Warn("cross-repo: register mapping failed", "in", b.RepoPath, "uid", a.RepoUID, "err", err)
	}
	c.caches.Repos.Invalidate(a.RepoPath)
	c.caches.Repos.Invalidate(b.RepoPath)
	c.caches.Assets.ForgetAll()
}
