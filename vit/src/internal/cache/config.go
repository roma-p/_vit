package cache

import (
	"os"
	"sync"
	"time"

	"vit/internal/config"
)

// ConfigTTL is how long a repo config is served from memory before its file is checked again: a config
// changes rarely (a sister repo registered, a site renamed) and a delay is harmless.
const ConfigTTL = 60 * time.Second

var loadRepoConfig = config.LoadRepoConfig

// Configs keeps the configs of the repos already read. A config it returns is shared: never modify it.
type Configs struct {
	mu      sync.Mutex
	entries map[string]*configEntry
	now     func() time.Time
}

type configEntry struct {
	mu        sync.Mutex
	config    *config.RepoConfig
	checkedAt time.Time
	modTime   time.Time
	size      int64
}

func NewConfigs() *Configs {
	return &Configs{entries: map[string]*configEntry{}, now: time.Now}
}

// Get returns the config of the repo at repoPath: from memory while it is fresh, else after checking
// that its file did not change, else read again. Two callers asking the same repo read it once.
func (c *Configs) Get(repoPath string) (*config.RepoConfig, error) {
	e := c.entry(repoPath)
	e.mu.Lock()
	defer e.mu.Unlock()

	now := c.now()
	isFresh := e.config != nil && now.Sub(e.checkedAt) < ConfigTTL
	if isFresh {
		return e.config, nil
	}

	info, statErr := os.Stat(config.RepoConfigPath(repoPath))
	isStated := statErr == nil
	isSameFile := isStated && info.ModTime().Equal(e.modTime) && info.Size() == e.size
	fileUnchanged := e.config != nil && isSameFile
	if fileUnchanged {
		e.checkedAt = now
		return e.config, nil
	}

	loaded, err := loadRepoConfig(repoPath)
	if err != nil {
		return nil, err
	}
	e.config, e.checkedAt = loaded, now
	if isStated {
		e.modTime, e.size = info.ModTime(), info.Size()
	}
	return loaded, nil
}

// Invalidate forgets the config of the repo at repoPath: vit wrote it.
func (c *Configs) Invalidate(repoPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, repoPath)
}

// -- FILE LOCAL -------------------------------------------------------------

func (c *Configs) entry(repoPath string) *configEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[repoPath]
	if !ok {
		e = &configEntry{}
		c.entries[repoPath] = e
	}
	return e
}
