package cache

import (
	"os"
	"sync"
	"time"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/types"
)

// ConfigTTL is how long a repo config is served from memory before its file is checked again: a config
// changes rarely (a sister repo registered, a site renamed) and a delay is harmless.
const ConfigTTL = 60 * time.Second

var loadRepoConfig = config.LoadRepoConfig
var findVitRoot = fsutil.FindVitRootFromPath

// Repos keeps what was read about repos: their roots and their configs. A config it returns is shared:
// never modify it.
type Repos struct {
	mu      sync.Mutex
	entries map[string]*configEntry
	roots   map[string]string // a root found -> the repo it is: itself, or the repo a mount root is of
	now     func() time.Time
}

type configEntry struct {
	mu        sync.Mutex
	config    *config.RepoConfig
	checkedAt time.Time
	modTime   time.Time
	size      int64
}

func NewRepos() *Repos {
	return &Repos{entries: map[string]*configEntry{}, roots: map[string]string{}, now: time.Now}
}

// Root returns the root of the repo holding path, and path relative to it. A root found once is known
// without touching the disk again: vit refuses nested repos, so the first known root above path is the
// repo holding it. A path on a mount point of a repo is held by that repo, relative to the mount root: a
// workspace has the same path under any root.
func (c *Repos) Root(path string) (string, string, error) {
	absPath, err := fsutil.AbsOS(path)
	if err != nil {
		return "", "", err
	}

	for dir := absPath; ; {
		if repo, isKnown := c.knownRoot(dir); isKnown {
			return repo, fsutil.RelativeToRepo(dir, absPath), nil
		}
		parent := fsutil.DirOS(dir)
		isTop := parent == dir
		if isTop {
			break
		}
		dir = parent
	}

	root, rel, err := findVitRoot(path, true)
	if err != nil {
		return "", "", err
	}
	repo := root
	if fsutil.CheckPathIsVitMount(root) {
		repo, err = c.repoOfMount(root)
		if err != nil {
			return "", "", err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roots[root] = repo
	return repo, rel, nil
}

// Config returns the config of the repo at repoPath: from memory while it is fresh, else after checking
// that its file did not change, else read again. Two callers asking the same repo read it once.
func (c *Repos) Config(repoPath string) (*config.RepoConfig, error) {
	return c.load(repoPath, ConfigTTL)
}

func (c *Repos) ConfigForceRefresh(repoPath string) (*config.RepoConfig, error) {
	return c.load(repoPath, 0)
}

// Invalidate forgets the config of the repo at repoPath: vit wrote it.
func (c *Repos) Invalidate(repoPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.entries, repoPath)
}

// -- FILE LOCAL -------------------------------------------------------------

func (c *Repos) load(repoPath string, maxAge time.Duration) (*config.RepoConfig, error) {
	e := c.entry(repoPath)
	e.mu.Lock()
	defer e.mu.Unlock()

	now := c.now()
	isFresh := e.config != nil && now.Sub(e.checkedAt) < maxAge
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
		c.forgetRoot(repoPath)
		return nil, err
	}
	e.config, e.checkedAt = loaded, now
	if isStated {
		e.modTime, e.size = info.ModTime(), info.Size()
	}
	return loaded, nil
}

func (c *Repos) knownRoot(dir string) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	repo, isKnown := c.roots[dir]
	return repo, isKnown
}

func (c *Repos) forgetRoot(repoPath string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for root, repo := range c.roots {
		if repo == repoPath {
			delete(c.roots, root)
		}
	}
}

// repoOfMount returns the repo the mount at mountRoot is of: the one its marker names, which must declare
// that mount at that path on this site.
func (c *Repos) repoOfMount(mountRoot string) (string, error) {
	marker, err := config.ReadMountMarker(mountRoot)
	if err != nil {
		return "", newErrMountOfNoRepo(mountRoot, "its marker cannot be read: "+err.Error())
	}
	cfg, err := c.Config(marker.Master)
	if err != nil {
		return "", newErrMountOfNoRepo(mountRoot, "its repo "+marker.Master+" cannot be read: "+err.Error())
	}
	entry, isDeclared := cfg.Mounts[marker.MountUID]
	isOurs := cfg.RepoUID == marker.RepoUID && isDeclared && fsutil.PathOS(entry.Path) == fsutil.PathOS(mountRoot)
	if !isOurs {
		return "", newErrMountOfNoRepo(mountRoot, "the repo "+marker.Master+" does not declare it at this path")
	}
	return marker.Master, nil
}

func newErrMountOfNoRepo(mountRoot, reason string) error {
	return types.NewVitError(
		types.ErrNoRepo,
		[]string{"the mount at " + mountRoot + " is of no repo here: " + reason},
		[]any{"path", mountRoot},
	)
}

func (c *Repos) entry(repoPath string) *configEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[repoPath]
	if !ok {
		e = &configEntry{}
		c.entries[repoPath] = e
	}
	return e
}
