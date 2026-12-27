package vit

import (
	"context"

	"vit/internal/config"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// ClassAdd declares a class of files of the repo with its versioning policy (copy, move or ignore), or
// gives an existing class, default included, that policy. The assets' rules map their files to classes.
func (c *Client) ClassAdd(ctx context.Context, repoPath, name string, policy types.VersioningPolicy) (*types.ClassResult, error) {
	c.logger.Info("ClassAdd", "repo", repoPath, "name", name, "policy", policy)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	var result *types.ClassResult
	err := c.withConfigWrite(ctx, repoPath, func(opctx *opcontext.OperationContext, _ string) error {
		if err := config.SetClass(opctx.Config(), name, policy); err != nil {
			return err
		}
		opctx.RecordConfigChange(types.CommandClassAdd, "class "+name+" "+string(policy))
		result = &types.ClassResult{Classes: []types.AssetClass{{Name: name, Policy: policy}}}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ClassLs lists the classes of the repo with their versioning policies, default first.
func (c *Client) ClassLs(ctx context.Context, repoPath string) (*types.ClassResult, error) {
	c.logger.Info("ClassLs", "repo", repoPath)
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	var result *types.ClassResult
	err := c.withOperation(ctx, repoPath, func(opctx *opcontext.OperationContext, _ string) error {
		result = &types.ClassResult{Classes: opctx.Config().ClassList()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
