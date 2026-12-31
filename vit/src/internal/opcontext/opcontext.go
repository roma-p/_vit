package opcontext

import (
	"context"
	"fmt"
	"os/user"
	"time"

	"vit/internal/cache"
	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/history"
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

	RefConfigs      map[string]*config.RepoConfig // repo uid -> config of that repo, read only (but Config)
	RefConfigsIndex map[string]string             // repo path -> repo uid

	caches           *cache.ClientCaches // the client's, shared by its operations
	configsRefreshed bool
	inTransaction    bool
	writesConfig     bool                // the config of the current repo is held for write and written at the end (WithOperationContext)
	configChange     *types.HistoryEntry // what the operation changes in the config, recorded when it is written

	usedTreeIndexes map[string]*opTreeIndex
	announced       announced
	createdAssets   map[string]bool // in the transaction, the assets it created so far
}

// opTreeIndex is the tree index of a repo for an operation: the shared version it got, or its own copy
// once it created a node there.
type opTreeIndex struct {
	index *cache.TreeIndex
	own   bool
}

func NewOperationContext(
	ctx context.Context,
	caches *cache.ClientCaches,
	fullAssetPath string,
) (*OperationContext, string, error) {
	opctx := &OperationContext{
		RefConfigs:      make(map[string]*config.RepoConfig),
		RefConfigsIndex: make(map[string]string),
		caches:          caches,
		usedTreeIndexes: make(map[string]*opTreeIndex),
	}

	if err := ctx.Err(); err != nil {
		return nil, "", types.NewCancelledError(err)
	}

	userPath := fullAssetPath
	fullAssetPath, err := fsutil.ResolveUserPath(ctx, fullAssetPath)
	if err != nil {
		return nil, "", newErrNoRepo(userPath)
	}
	fullAssetPath = fsutil.PathInternal(fullAssetPath)
	repoPath, assetPath, err := caches.Repos.Root(fullAssetPath)
	if types.IsErrCode(err, types.ErrNoRepo) {
		return nil, "", err
	}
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

// TreeIndex returns the tree index of a repo for this operation: the version the client's cache gives at
// its first use, then the same until its transaction starts, or the operation's own copy once it created
// a node.
func (o *OperationContext) TreeIndex(ctx context.Context, repoPath string) (*cache.TreeIndex, error) {
	used, err := o.usedTreeIndex(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	return used.index, nil
}

// TreeIndexToEdit returns the tree index of a repo the operation adds the nodes it creates to. The version
// it got may be shared with other operations: the first node created copies it, and the copy becomes the
// index of this operation, so that no other one sees a node before it is written.
func (o *OperationContext) TreeIndexToEdit(ctx context.Context, repoPath string) (*cache.TreeIndex, error) {
	used, err := o.usedTreeIndex(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	if !used.own {
		used.index = used.index.Clone()
		used.own = true
	}
	return used.index, nil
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

// StartTransaction starts the operation's transaction, dated now: the JSON and tree indexes read before
// may be stale and are forgotten, and from now on the operation reads its assets from their files, never
// from the client's cache: what it reads is what it decides on.
func (o *OperationContext) StartTransaction(now time.Time) {
	o.TimeStamp = now
	o.JSONPool.DropReadCache()
	o.usedTreeIndexes = make(map[string]*opTreeIndex)
	o.announced = announced{}
	o.createdAssets = map[string]bool{}
	o.inTransaction = true
}

// InTransaction tells whether the operation's transaction started (StartTransaction).
func (o *OperationContext) InTransaction() bool {
	return o.inTransaction
}

func (o *OperationContext) Config() *config.RepoConfig {
	return o.RefConfigs[o.CurrRepoUID]
}

// RecordConfigChange describes the change the operation makes to the config of its repo: recorded in the
// history around the config's write, an intent then its outcome.
func (o *OperationContext) RecordConfigChange(command types.VitCommand, details string) {
	o.configChange = &types.HistoryEntry{Command: command, Details: details}
}

// MountOf returns the mount holding the blobs and workspaces of asset, on this site: master, the asset's
// repo root, when the asset records none.
func (o *OperationContext) MountOf(asset *types.Asset) (types.Mount, error) {
	cfg, isKnown := o.RefConfigs[asset.RepoUID]
	if !isKnown {
		o.RepoRefFor(asset.RepoUID)
		cfg, isKnown = o.RefConfigs[asset.RepoUID]
	}
	if !isKnown {
		return types.Mount{}, types.NewVitError(types.ErrNoRepo, []string{"no repo " + asset.RepoUID + " known on this site"}, []any{"repo", asset.RepoUID})
	}
	if asset.Mount == "" {
		return types.Mount{Name: types.MasterMount, Path: cfg.RepoPath}, nil
	}
	entry, isDeclared := cfg.Mounts[asset.Mount]
	if !isDeclared {
		return types.Mount{}, types.NewVitError(
			types.ErrPathNotFound,
			[]string{"the mount " + asset.Mount + " of " + asset.AssetPath + " is not declared on this site"},
			[]any{"mount", asset.Mount, "asset", asset.AssetPath},
		)
	}
	return types.Mount{UID: asset.Mount, Name: entry.Name, Path: entry.Path}, nil
}

// Caches returns the caches of the client running the operation, shared with its other operations.
func (o *OperationContext) Caches() *cache.ClientCaches {
	return o.caches
}

// usedTreeIndex is the tree index of a repo for this operation, got from the client's cache at its first
// use.
func (o *OperationContext) usedTreeIndex(ctx context.Context, repoPath string) (*opTreeIndex, error) {
	used := o.usedTreeIndexes[repoPath]
	if used != nil {
		return used, nil
	}
	index, err := o.caches.TreeIndexes.Get(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	used = &opTreeIndex{index: index}
	o.usedTreeIndexes[repoPath] = used
	return used, nil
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
		rConfig, err := o.caches.Repos.ConfigForceRefresh(repoPath)
		if err != nil {
			continue
		}
		isHeldForWrite := o.writesConfig && rConfig.RepoUID == o.CurrRepoUID
		if isHeldForWrite {
			continue
		}
		o.RefConfigs[rConfig.RepoUID] = rConfig
	}
	o.caches.Assets.ForgetAll()
}

// RepoRoot returns the root of the repo holding path, and path relative to it.
func (o *OperationContext) RepoRoot(path string) (string, string, error) {
	return o.caches.Repos.Root(path)
}

func (o *OperationContext) AddRepoConfig(repoPath string) (string, error) {
	rConfig, err := o.caches.Repos.Config(repoPath)
	if err != nil {
		return "", err
	}
	o.RefConfigs[rConfig.RepoUID] = rConfig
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
// An operation made to write the config of its repo reads it for write first: its lock is taken and kept
// alive all along, and the config is written once fn succeeds (Config).
func WithOperationContext(
	ctx context.Context,
	caches *cache.ClientCaches,
	path string,
	writeConfig bool,
	fn func(*OperationContext, string) error,
) error {
	opctx, resolvedPath, err := NewOperationContext(ctx, caches, path)
	if err != nil {
		return err
	}
	defer opctx.Close()
	if writeConfig {
		if err := opctx.holdConfigForWrite(ctx); err != nil {
			return err
		}
	}
	if err := fn(opctx, resolvedPath); err != nil {
		return err
	}
	if opctx.writesConfig {
		return opctx.writeConfig(ctx)
	}
	return nil
}

func (o *OperationContext) holdConfigForWrite(ctx context.Context) error {
	repoPath := o.RepoPath()
	h, err := fsutil.ResolveHandler[config.RepoConfig](ctx, o.JSONPool, config.RepoConfigPath(repoPath), true, nil)
	if err != nil {
		return types.NewInternalVitError(
			types.ErrOperationContextInternal,
			err,
			[]string{"could not read the repo config for write"},
			[]any{"repo", repoPath},
		)
	}
	h.Data.RepoPath = repoPath
	o.RefConfigs[o.CurrRepoUID] = h.Data
	o.writesConfig = true
	return nil
}

// writeConfig writes the config held for write, its lock checked held all along, and makes the client
// read it again. The change described (RecordConfigChange) is recorded around the write: its intent
// before, its outcome after.
func (o *OperationContext) writeConfig(ctx context.Context) error {
	repoPath, site := o.RepoPath(), o.Site()
	var intent types.HistoryEntry
	if o.configChange != nil {
		intent = *o.configChange
		intent.UID, intent.User, intent.Timestamp = fsutil.GenerateUID(8), o.User, o.TimeStamp
		if err := history.Record(ctx, repoPath, site, intent); err != nil {
			return types.NewInternalVitError(
				types.ErrHistoryInternal,
				err,
				[]string{"could not record the config change"},
				[]any{"repo", repoPath},
			)
		}
	}
	err := o.JSONPool.FlushForWrite()
	if o.configChange != nil {
		outcome := types.HistoryEntry{Command: intent.Command, User: intent.User, Done: intent.UID}
		if err != nil {
			outcome.Done, outcome.Aborted = "", intent.UID
		}
		_ = history.Record(context.WithoutCancel(ctx), repoPath, site, outcome)
	}
	if err != nil {
		return types.NewInternalVitError(
			types.ErrOperationContextInternal,
			err,
			[]string{"could not write the repo config"},
			[]any{"repo", repoPath},
		)
	}
	o.caches.Repos.Invalidate(repoPath)
	return nil
}

func newErrNoRepo(path string) error {
	return types.NewVitError(
		types.ErrNoRepo,
		[]string{fmt.Sprintf("no vit repo at or above %s", path)},
		[]any{"path", path},
	)
}
