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

	repos            *cache.Repos
	configsRefreshed bool

	treeIndexes map[string]*cache.TreeIndex
}

func NewOperationContext(ctx context.Context, repos *cache.Repos, fullAssetPath string) (*OperationContext, string, error) {
	opctx := &OperationContext{
		RefConfigs:      make(map[string]config.RepoConfig),
		RefConfigsIndex: make(map[string]string),
		repos:           repos,
		treeIndexes:     make(map[string]*cache.TreeIndex),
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
	repoPath, assetPath, err := repos.Root(fullAssetPath)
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

// FillRepoPath gives ref the path of its repo, which a stored ref does not hold, from its repo uid. A ref
// that has one keeps it; a nil ref is left alone.
func (o *OperationContext) FillRepoPath(ref *types.Ref) {
	hasNoRepoPath := ref != nil && ref.RepoPath == ""
	if hasNoRepoPath {
		ref.RepoPath = o.RepoRefFor(ref.RepoUID).Path
	}
}

// TreeIndex returns the tree index of a repo for this operation: read at its first use, then the same
// until DropTreeIndexes.
func (o *OperationContext) TreeIndex(ctx context.Context, repoPath string) (*cache.TreeIndex, error) {
	treeIndex, isRead := o.treeIndexes[repoPath]
	if isRead {
		return treeIndex, nil
	}
	treeIndex, err := cache.GetTreeIndex(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	o.treeIndexes[repoPath] = treeIndex
	return treeIndex, nil
}

// DropTreeIndexes forgets the tree indexes read: the next use reads them again, up to date.
func (o *OperationContext) DropTreeIndexes() {
	o.treeIndexes = make(map[string]*cache.TreeIndex)
}

// RepoRefFor returns the repo of uid. A uid no loaded config knows makes the loaded configs be checked
// again once per operation: another process may have registered that repo since they were cached.
func (o *OperationContext) RepoRefFor(uid string) *types.RepoRef {
	ref, found := o.knownRepoRef(uid)
	if found {
		return ref
	}
	if o.configsRefreshed {
		return &types.RepoRef{UID: uid}
	}
	o.configsRefreshed = true
	o.refreshConfigs()
	ref, found = o.knownRepoRef(uid)
	if found {
		return ref
	}
	return &types.RepoRef{UID: uid}
}

// knownRepoRef finds the repo of uid in the loaded configs, or at the path another repo registered for
// it. A repo registered at a path holding no repo anymore (not mounted, moved) is returned with that
// path and no config loaded.
func (o *OperationContext) knownRepoRef(uid string) (*types.RepoRef, bool) {
	if c, ok := o.RefConfigs[uid]; ok {
		return &types.RepoRef{UID: uid, Path: c.RepoPath, Site: c.CurrentSite}, true
	}
	var path string
	for _, c := range o.RefConfigs {
		if p, ok := c.Repos[uid]; ok && p != "" {
			path = p
			break
		}
	}
	if path == "" {
		return nil, false
	}
	isMounted := fsutil.CheckPathIsVitRepo(path)
	if !isMounted {
		return &types.RepoRef{UID: uid, Path: path}, true
	}
	if _, err := o.AddRepoConfig(path); err == nil {
		if c, ok := o.RefConfigs[uid]; ok {
			return &types.RepoRef{UID: uid, Path: c.RepoPath, Site: c.CurrentSite}, true
		}
	}
	return nil, false
}

func (o *OperationContext) refreshConfigs() {
	for repoPath := range o.RefConfigsIndex {
		rConfig, err := o.repos.ConfigForceRefresh(repoPath)
		if err != nil {
			continue
		}
		o.RefConfigs[rConfig.RepoUID] = *rConfig
	}
}

// RepoRoot returns the root of the repo holding path, and path relative to it.
func (o *OperationContext) RepoRoot(path string) (string, string, error) {
	return o.repos.Root(path)
}

func (o *OperationContext) AddRepoConfig(repoPath string) (string, error) {
	rConfig, err := o.repos.Config(repoPath)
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
	repos *cache.Repos,
	path string,
	fn func(*OperationContext, string) error,
) error {
	opctx, resolvedPath, err := NewOperationContext(ctx, repos, path)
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
