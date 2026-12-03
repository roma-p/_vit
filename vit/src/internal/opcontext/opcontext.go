package opcontext

import (
	"context"
	"fmt"
	"os/user"
	"time"

	"vit/internal/cache"
	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/types"
)

// OperationContext bundles per-operation state:
// - info about the operation
// - JSONPool holding all json data used for that operation.
// - Repo config
type OperationContext struct {
	User        string
	TimeStamp   time.Time
	JSONPool    *fsutil.JSONHandlerPool
	CurrRepoUID string

	RefConfigs      map[string]config.RepoConfig // repo uid -> config of that repo.
	RefConfigsIndex map[string]string            // repo path -> repo uid

	configs *cache.Configs
}

func NewOperationContext(ctx context.Context, configs *cache.Configs, fullAssetPath string) (*OperationContext, string, error) {
	opctx := &OperationContext{
		RefConfigs:      make(map[string]config.RepoConfig),
		RefConfigsIndex: make(map[string]string),
		configs:         configs,
	}

	if err := ctx.Err(); err != nil {
		return nil, "", types.NewCancelledError(err)
	}

	userPath := fullAssetPath
	fullAssetPath, err := fsutil.ResolveUserPath(fullAssetPath)
	if err != nil {
		return nil, "", newErrNoRepo(userPath)
	}
	fullAssetPath = fsutil.PathInternal(fullAssetPath)
	repoPath, assetPath, err := fsutil.FindVitRepoFromPath(fullAssetPath, true)
	if err != nil {
		return nil, "", newErrNoRepo(userPath)
	}
	usr, err := user.Current()
	if err != nil {
		return nil, "", types.NewInternalVitError(
			types.ErrOperationContextInternal, err, []string{"could not tell the current user"}, nil,
		)
	}

	opctx.User = usr.Username
	opctx.TimeStamp = time.Now()
	opctx.JSONPool = fsutil.NewJSONHandlerPool()

	opctx.CurrRepoUID, err = opctx.AddRepoConfig(repoPath)
	if err != nil {
		return nil, "", err
	}

	return opctx, assetPath, nil
}

// Close releases all cached JSON handlers and any locks they hold.
func (o *OperationContext) Close() {
	o.JSONPool.ReleaseAll()
}

func (o *OperationContext) RepoPath() string {
	return o.RefConfigs[o.CurrRepoUID].RepoPath
}

func (o *OperationContext) Site() string {
	return o.RefConfigs[o.CurrRepoUID].CurrentSite
}

func (o *OperationContext) Repo() *types.RepoRef {
	return o.RepoRefFor(o.CurrRepoUID)
}

func (o *OperationContext) RepoRefFor(uid string) *types.RepoRef {
	if c, ok := o.RefConfigs[uid]; ok {
		return &types.RepoRef{UID: uid, Path: c.RepoPath, Site: c.CurrentSite}
	}
	var path string
	for _, c := range o.RefConfigs {
		if p, ok := c.Repos[uid]; ok && p != "" {
			path = p
			break
		}
	}
	if path != "" {
		if _, err := o.AddRepoConfig(path); err == nil {
			if c, ok := o.RefConfigs[uid]; ok {
				return &types.RepoRef{UID: uid, Path: c.RepoPath, Site: c.CurrentSite}
			}
		}
	}
	return &types.RepoRef{UID: uid}
}

func (o *OperationContext) AddRepoConfig(repoPath string) (string, error) {
	rConfig, err := o.configs.Get(repoPath)
	if err != nil {
		return "", err
	}
	o.RefConfigs[rConfig.RepoUID] = *rConfig
	o.RefConfigsIndex[repoPath] = rConfig.RepoUID
	return rConfig.RepoUID, nil
}

func (o *OperationContext) ResolveRepoUIDFromPath(repoPath string) (string, error) {
	rUID, ok := o.RefConfigsIndex[repoPath]
	if ok {
		return rUID, nil
	} else {
		rUID, err := o.AddRepoConfig(repoPath)
		if err != nil {
			return "", err
		}
		return rUID, nil
	}
}

// WithOperationContext create a context manager around operation context.
// calling this ensure json pool will be released.
func WithOperationContext(
	ctx context.Context,
	configs *cache.Configs,
	path string,
	fn func(*OperationContext, string) error,
) error {
	opctx, resolvedPath, err := NewOperationContext(ctx, configs, path)
	if err != nil {
		return err
	}
	defer opctx.Close()
	return fn(opctx, resolvedPath)
}

func newErrNoRepo(path string) error {
	return types.NewVitError(
		types.ErrNoRepo,
		[]string{fmt.Sprintf("no vit repo at or above %s", path)},
		[]any{"path", path},
	)
}
