package vit

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"vit/internal/cache"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// Change is a change written to an asset (or a directory node) a subscription follows.
type Change struct {
	Subscription int    `json:"subscription"`
	Repo         string `json:"repo"`
	Asset        string `json:"asset"` // path in the repo of the asset or directory changed
	Command      string `json:"command"`
	By           string `json:"by"`
}

// Subscribe follows the assets under paths: an asset, or a directory and everything under it, assets
// created later included. Every change this client writes to them calls notify, at once.
func (c *Client) Subscribe(ctx context.Context, paths []string, notify func(Change)) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, types.NewCancelledError(err)
	}
	var targets []watchTarget
	for _, path := range paths {
		err := c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, rel string) error {
			prefix, _, _ := strings.Cut(rel, "@")
			prefix = strings.Trim(prefix, "/")
			if prefix == "." {
				prefix = ""
			}
			targets = append(targets, watchTarget{repo: opctx.RepoPath(), prefix: prefix})
			return nil
		})
		if err != nil {
			return 0, err
		}
	}
	return c.watch.subscribe(targets, notify), nil
}

// Unsubscribe stops a subscription.
func (c *Client) Unsubscribe(id int) {
	c.watch.unsubscribe(id)
}

// UnsubscribeAll stops every subscription of the client.
func (c *Client) UnsubscribeAll() {
	c.watch.unsubscribeAll()
}

// -- FILE LOCAL -------------------------------------------------------------

// watcher holds the subscriptions of a client.
type watcher struct {
	caches *cache.ClientCaches
	logger *slog.Logger

	mu     sync.Mutex
	nextID int
	subs   map[int]*subscription
}

type subscription struct {
	id      int
	targets []watchTarget
	notify  func(Change)
}

type watchTarget struct {
	repo, prefix string
}

func newWatcher(caches *cache.ClientCaches, logger *slog.Logger) *watcher {
	return &watcher{
		caches: caches,
		logger: logger,
		subs:   map[int]*subscription{},
	}
}

func (w *watcher) subscribe(targets []watchTarget, notify func(Change)) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextID++
	w.subs[w.nextID] = &subscription{id: w.nextID, targets: targets, notify: notify}
	return w.nextID
}

func (w *watcher) unsubscribe(id int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.subs, id)
}

func (w *watcher) unsubscribeAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	clear(w.subs)
}

// written notifies at once what this client just wrote.
func (w *watcher) written(repoPath string, intent types.HistoryEntry) {
	w.mu.Lock()
	isFollowed := w.isFollowed(repoPath)
	w.mu.Unlock()
	if !isFollowed {
		return
	}
	if err := w.deliver(context.Background(), repoPath, []types.HistoryEntry{intent}); err != nil {
		w.logger.Warn("subscriptions: a change written could not be notified", "repo", repoPath, "err", err)
	}
}

// deliver notifies the subscriptions following the assets intents changed, once per subscription and
// asset, after the client's caches were brought up to date: a reader notified reads the change.
func (w *watcher) deliver(ctx context.Context, repoPath string, intents []types.HistoryEntry) error {
	index, err := w.caches.TreeIndexes.Get(ctx, repoPath)
	if err != nil {
		return err
	}
	type key struct {
		sub   int
		asset string
	}
	sent := map[key]bool{}
	subs := w.subscriptions()
	assetPaths := assetPathsByUID(index)
	for _, e := range intents {
		for _, path := range changedPaths(index, assetPaths, e) {
			for _, s := range subs {
				isSent := sent[key{s.id, path}]
				if isSent || !s.follows(repoPath, path) {
					continue
				}
				sent[key{s.id, path}] = true
				s.notify(Change{Subscription: s.id, Repo: repoPath, Asset: path, Command: string(e.Command), By: e.User})
			}
		}
	}
	return nil
}

// subscriptions returns the subscriptions now, to notify out of the mutex.
func (w *watcher) subscriptions() []*subscription {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Collect(maps.Values(w.subs))
}

// isFollowed tells whether a subscription follows repoPath; the caller holds the mutex.
func (w *watcher) isFollowed(repoPath string) bool {
	for _, s := range w.subs {
		for _, t := range s.targets {
			if t.repo == repoPath {
				return true
			}
		}
	}
	return false
}

func (s *subscription) follows(repoPath, path string) bool {
	for _, t := range s.targets {
		isUnder := t.prefix == "" || path == t.prefix || strings.HasPrefix(path, t.prefix+"/")
		if t.repo == repoPath && isUnder {
			return true
		}
	}
	return false
}

// changedPaths lists the paths an intent changed in its repo: its assets and tree nodes, its subject.
func changedPaths(index *cache.TreeIndex, assetPaths map[string]string, e types.HistoryEntry) []string {
	seen := map[string]bool{}
	var paths []string
	add := func(path string) {
		if path != "" && !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	for _, c := range e.Changes {
		switch c.Kind {
		case types.StoreKindAsset:
			add(assetPaths[c.ID])
		case types.StoreKindTreeNode:
			add(index.IDToPath[c.ID].Data)
		}
	}
	add(fsutil.PathInternal(e.AssetPath))
	if e.Ref != nil {
		add(e.Ref.AssetPath)
	}
	return paths
}

// assetPathsByUID maps the uid of every asset of the tree index to its path.
func assetPathsByUID(index *cache.TreeIndex) map[string]string {
	paths := make(map[string]string, len(index.PathToID))
	for path, entry := range index.PathToID {
		if entry.AssetUID != "" {
			paths[entry.AssetUID] = path
		}
	}
	return paths
}
