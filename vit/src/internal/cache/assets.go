package cache

import (
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"sync"

	"vit/internal/types"
)

// Assets keeps, for a vit.Client, the assets its operations read, by repo and uid. A version handed out
// is never changed: the operations reading it share it. The catching up of the tree index forgets the
// assets the history says changed (TreeIndexes), so a version is read again at its next use. The
// versions kept are bounded by their size on disk (AssetsMaxBytes), the least recently used forgotten
// first.
type Assets struct {
	mu   sync.Mutex
	kept map[assetKey]*keptAsset
	lru  *list.List // of *keptAsset, the most recently used first
	used int64      // bytes of the versions kept, as read from their files

	// forgotten counts the times an asset, or a whole repo, was forgotten: a version read before it
	// was forgotten is handed out but not kept.
	forgotten     map[assetKey]uint64
	repoForgotten map[string]uint64
	allForgotten  uint64
}

// LoadAsset reads an asset from the truth: the asset, with what a reader fills on it, and the size
// of its file.
type LoadAsset func() (*types.Asset, int64, error)

func NewAssets() *Assets {
	return &Assets{
		kept:          map[assetKey]*keptAsset{},
		lru:           list.New(),
		forgotten:     map[assetKey]uint64{},
		repoForgotten: map[string]uint64{},
	}
}

// Get returns the version kept of the asset uid of repoPath, or reads it with load and keeps it. The
// asset is read only: it may be shared with other operations.
func (c *Assets) Get(repoPath, uid string, load LoadAsset) (*types.Asset, error) {
	key := assetKey{repo: repoPath, uid: uid}

	// 1. a version kept is the one handed out.
	c.mu.Lock()
	kept := c.kept[key]
	if kept != nil {
		c.lru.MoveToFront(kept.elem)
		c.mu.Unlock()
		kept.checkUnchanged()
		return kept.asset, nil
	}
	forgotten, repoForgotten, allForgotten := c.forgotten[key], c.repoForgotten[repoPath], c.allForgotten
	c.mu.Unlock()

	// 2. otherwise it is read, out of the lock: other assets are served meanwhile.
	asset, size, err := load()
	if err != nil {
		return nil, err
	}

	// 3. it is kept unless it was forgotten while it was read: the version read may be the former.
	c.mu.Lock()
	defer c.mu.Unlock()
	isForgottenMeanwhile := c.forgotten[key] != forgotten ||
		c.repoForgotten[repoPath] != repoForgotten ||
		c.allForgotten != allForgotten
	_, isKeptMeanwhile := c.kept[key]
	if isForgottenMeanwhile || isKeptMeanwhile {
		return asset, nil
	}
	c.keep(key, asset, size)
	return asset, nil
}

// Forget forgets the assets uids of repoPath: their next use reads them again.
func (c *Assets) Forget(repoPath string, uids []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, uid := range uids {
		key := assetKey{repo: repoPath, uid: uid}
		c.forgotten[key]++
		c.drop(key)
	}
}

// ForgetRepo forgets every asset of repoPath.
func (c *Assets) ForgetRepo(repoPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.repoForgotten[repoPath]++
	for key := range c.kept {
		if key.repo == repoPath {
			c.drop(key)
		}
	}
}

// ForgetAll forgets every asset kept: what a reader fills on them (the paths of their dependencies)
// depends on the repos known, which changed.
func (c *Assets) ForgetAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.allForgotten++
	for key := range c.kept {
		c.drop(key)
	}
}

// AssetsMaxBytes bounds the size on disk of the assets a client keeps.
var AssetsMaxBytes int64 = 256 << 20

// VerifyKeptAssets makes every use of a kept asset check that no reader changed it: a test sets it,
// a reader changing a shared version then panics.
var VerifyKeptAssets = false

// -- FILE LOCAL -------------------------------------------------------------

type assetKey struct {
	repo, uid string
}

type keptAsset struct {
	key         assetKey
	asset       *types.Asset
	size        int64
	elem        *list.Element
	fingerprint [sha256.Size]byte
}

// keep keeps a version, the least recently used ones forgotten past AssetsMaxBytes; the caller holds
// the mutex.
func (c *Assets) keep(key assetKey, asset *types.Asset, size int64) {
	kept := &keptAsset{key: key, asset: asset, size: size}
	if VerifyKeptAssets {
		kept.fingerprint = fingerprintOf(asset)
	}
	kept.elem = c.lru.PushFront(kept)
	c.kept[key] = kept
	c.used += size
	for c.used > AssetsMaxBytes && c.lru.Len() > 1 {
		oldest := c.lru.Back().Value.(*keptAsset)
		c.drop(oldest.key)
	}
}

// drop forgets the version kept of key, if any; the caller holds the mutex.
func (c *Assets) drop(key assetKey) {
	kept := c.kept[key]
	if kept == nil {
		return
	}
	c.lru.Remove(kept.elem)
	c.used -= kept.size
	delete(c.kept, key)
}

func (k *keptAsset) checkUnchanged() {
	if !VerifyKeptAssets {
		return
	}
	if fingerprintOf(k.asset) != k.fingerprint {
		panic("a kept asset was changed by a reader: " + k.key.repo + " " + k.key.uid)
	}
}

// fingerprintOf hashes the standard JSON of an asset: its own encoding orders its dependency table as a
// map iterates, so two encodings of the same asset differ.
func fingerprintOf(asset *types.Asset) [sha256.Size]byte {
	data, _ := json.Marshal((*plainAsset)(asset))
	return sha256.Sum256(data)
}

type plainAsset types.Asset
