package vit

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"vit/internal/cache"
	"vit/internal/fsutil"
	"vit/internal/history"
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
// created later included. Every change written to them calls notify: at once for the changes this client
// writes, within WatchInterval for those of any other process. A repo is watched only while a
// subscription follows it.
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

// Unsubscribe stops a subscription; a repo no subscription follows anymore stops being watched.
func (c *Client) Unsubscribe(id int) {
	c.watch.unsubscribe(id)
}

// UnsubscribeAll stops every subscription of the client: its repos stop being watched.
func (c *Client) UnsubscribeAll() {
	c.watch.unsubscribeAll()
}

// WatchInterval is how often a watched repo is checked for what other processes wrote.
var WatchInterval = 2 * time.Second

// -- FILE LOCAL -------------------------------------------------------------

// watcher holds the subscriptions of a client and watches the repos they follow, one goroutine per repo.
type watcher struct {
	caches *cache.ClientCaches
	logger *slog.Logger

	mu       sync.Mutex
	nextID   int
	subs     map[int]*subscription
	watches  map[string]context.CancelFunc // repo watched -> the cancel of its goroutine
	notified *recentUIDs                   // intents notified already: written by this client, or read again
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
		caches:   caches,
		logger:   logger,
		subs:     map[int]*subscription{},
		watches:  map[string]context.CancelFunc{},
		notified: newRecentUIDs(4096),
	}
}

func (w *watcher) subscribe(targets []watchTarget, notify func(Change)) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextID++
	w.subs[w.nextID] = &subscription{id: w.nextID, targets: targets, notify: notify}
	for _, t := range targets {
		if _, isWatched := w.watches[t.repo]; !isWatched {
			ctx, cancel := context.WithCancel(context.Background())
			w.watches[t.repo] = cancel
			go w.watchRepo(ctx, t.repo, WatchInterval)
		}
	}
	return w.nextID
}

func (w *watcher) unsubscribe(id int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.subs, id)
	for repo, cancel := range w.watches {
		if !w.isFollowed(repo) {
			cancel()
			delete(w.watches, repo)
		}
	}
}

func (w *watcher) unsubscribeAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	clear(w.subs)
	for repo, cancel := range w.watches {
		cancel()
		delete(w.watches, repo)
	}
}

// written notifies at once what this client just wrote, and remembers it so that the watch of its repo
// does not notify it again.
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

// watchRepo checks the repo every interval, one check at a time: a check still running at the next tick
// (a file system that hangs) is waited for, and reported once it runs past checkStuckAfter.
func (w *watcher) watchRepo(ctx context.Context, repoPath string, interval time.Duration) {
	repo := w.newRepoWatch(repoPath)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var running chan struct{}
	var started time.Time
	isReported := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if running != nil {
			select {
			case <-running:
				running = nil
			default:
				isStuck := time.Since(started) > checkStuckAfter
				if isStuck && !isReported {
					w.logger.Warn("subscriptions: a check of the repo is stuck, changes are not notified until it ends", "repo", repoPath, "since", started)
					isReported = true
				}
				continue
			}
		}
		running, started, isReported = make(chan struct{}), time.Now(), false
		go func(done chan struct{}) {
			defer close(done)
			repo.check(ctx)
		}(running)
	}
}

// checkStuckAfter is how long a check of a repo runs before it is reported stuck.
const checkStuckAfter = 30 * time.Second

// repoWatch is where the watch of a repo is in its history; only one check uses it at a time.
type repoWatch struct {
	w        *watcher
	repoPath string
	cursor   history.Cursor
	sites    []string
	stamps   map[string]time.Time
	checks   int
}

// newRepoWatch starts at the end of the history: what was written before is not notified.
func (w *watcher) newRepoWatch(repoPath string) *repoWatch {
	cursor, _ := history.Head(repoPath)
	sites, _ := history.Sites(repoPath)
	stamps, _ := history.Stamps(repoPath, sites)
	return &repoWatch{w: w, repoPath: repoPath, cursor: cursor, sites: sites, stamps: stamps}
}

// check reads the intents done since the cursor when the marker of a site moved (and now and then
// anyway), brings the client's caches up to date, then notifies. The cursor moves only once they are
// notified: an intent that could not be is read again at the next check.
func (r *repoWatch) check(ctx context.Context) {
	r.checks++
	isSafetyRead := r.checks%streamsReadEvery == 0
	if isSafetyRead || len(r.sites) == 0 {
		r.sites, _ = history.Sites(r.repoPath)
	}
	now, err := history.Stamps(r.repoPath, r.sites)
	isQuiet := err == nil && maps.EqualFunc(now, r.stamps, time.Time.Equal)
	if isQuiet && !isSafetyRead {
		return
	}
	done, next, err := history.DoneSince(r.repoPath, r.cursor)
	if errors.Is(err, history.ErrCursorLost) {
		r.cursor, _ = history.Head(r.repoPath)
		r.stamps = now
		r.w.deliverAll(r.repoPath)
		return
	}
	if err != nil {
		r.w.logger.Warn("subscriptions: the history could not be read", "repo", r.repoPath, "err", err)
		return
	}
	if err := r.w.deliver(ctx, r.repoPath, done); err != nil {
		r.w.logger.Warn("subscriptions: changes could not be notified, read again next time", "repo", r.repoPath, "err", err)
		return
	}
	r.cursor, r.stamps = next, now
}

// streamsReadEvery is how many checks of the markers a watch makes before reading the streams anyway: a
// marker may not have moved (an older vit, a failed touch, a writer that died before its outcome).
const streamsReadEvery = 15

// deliver notifies the subscriptions following the assets intents changed, once per subscription and
// asset, after the client's caches were brought up to date: a reader notified reads the change. An intent
// is claimed before it is notified, so the client writing it and the watch of its repo reading it at the
// same time notify it once; a claim is given back when the intent cannot be notified.
func (w *watcher) deliver(ctx context.Context, repoPath string, intents []types.HistoryEntry) error {
	var fresh []types.HistoryEntry
	for _, e := range intents {
		if w.notified.claim(e.UID) {
			fresh = append(fresh, e)
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	index, err := w.caches.TreeIndexes.Get(ctx, repoPath)
	if err != nil {
		for _, e := range fresh {
			w.notified.forget(e.UID)
		}
		return err
	}
	type key struct {
		sub   int
		asset string
	}
	sent := map[key]bool{}
	subs := w.subscriptions()
	assetPaths := assetPathsByUID(index)
	for _, e := range fresh {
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

// deliverAll tells every subscription following the repo that anything may have changed: its watch lost
// the history it followed (a history reset).
func (w *watcher) deliverAll(repoPath string) {
	subs := w.subscriptions()
	for _, s := range subs {
		for _, t := range s.targets {
			if t.repo == repoPath {
				s.notify(Change{Subscription: s.id, Repo: repoPath, Asset: t.prefix, Command: "all"})
			}
		}
	}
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

// recentUIDs remembers the last uids added, at most max of them.
type recentUIDs struct {
	mu    sync.Mutex
	max   int
	set   map[string]bool
	order []string
}

func newRecentUIDs(max int) *recentUIDs {
	return &recentUIDs{max: max, set: map[string]bool{}}
}

// claim remembers uid and tells whether it was not remembered yet: only one of several callers claiming
// it at once gets true.
func (r *recentUIDs) claim(uid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.set[uid] {
		return false
	}
	r.set[uid] = true
	r.order = append(r.order, uid)
	if len(r.order) > r.max {
		delete(r.set, r.order[0])
		r.order = r.order[1:]
	}
	return true
}

// forget gives uid back: a later claim of it gets true.
func (r *recentUIDs) forget(uid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.set, uid)
}
