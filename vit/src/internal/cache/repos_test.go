package cache

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"vit/internal/config"
)

func newConfigRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".vit"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := config.InitRepoConfig(repo, ""); err != nil {
		t.Fatal(err)
	}
	return repo
}

// countLoads counts the reads of a config file, and gives a clock the test moves.
func countLoads(t *testing.T, c *Repos) (*atomic.Int32, *time.Time) {
	t.Helper()
	var loads atomic.Int32
	load := loadRepoConfig
	loadRepoConfig = func(repoPath string) (*config.RepoConfig, error) {
		loads.Add(1)
		return load(repoPath)
	}
	t.Cleanup(func() { loadRepoConfig = load })
	clock := time.Now()
	c.now = func() time.Time { return clock }
	return &loads, &clock
}

func rewriteSite(t *testing.T, repo, site string) {
	t.Helper()
	path := config.RepoConfigPath(repo)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["current_site"] = site
	if raw, err = json.Marshal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(config.RepoConfigPath(repo), later, later); err != nil {
		t.Fatal(err)
	}
}

func TestReposConfigServeFromMemoryWhileFresh(t *testing.T) {
	repo := newConfigRepo(t)
	c := NewRepos()
	loads, _ := countLoads(t, c)
	first, err := c.Config(repo)
	if err != nil {
		t.Fatal(err)
	}
	rewriteSite(t, repo, "elsewhere")

	again, err := c.Config(repo)
	if err != nil || again != first || loads.Load() != 1 {
		t.Fatalf("a fresh config was read again (%d reads, %v)", loads.Load(), err)
	}
}

func TestReposConfigCheckTheFileOnceStale(t *testing.T) {
	repo := newConfigRepo(t)
	c := NewRepos()
	loads, clock := countLoads(t, c)
	if _, err := c.Config(repo); err != nil {
		t.Fatal(err)
	}

	*clock = clock.Add(ConfigTTL + time.Second)
	if _, err := c.Config(repo); err != nil || loads.Load() != 1 {
		t.Fatalf("an unchanged file was read again (%d reads, %v)", loads.Load(), err)
	}

	rewriteSite(t, repo, "elsewhere")
	*clock = clock.Add(ConfigTTL + time.Second)
	got, err := c.Config(repo)
	if err != nil || got.CurrentSite != "elsewhere" || loads.Load() != 2 {
		t.Fatalf("a changed file was not read again: %+v (%d reads, %v)", got, loads.Load(), err)
	}
}

func TestReposConfigInvalidateReadsAgain(t *testing.T) {
	repo := newConfigRepo(t)
	c := NewRepos()
	loads, _ := countLoads(t, c)
	if _, err := c.Config(repo); err != nil {
		t.Fatal(err)
	}
	rewriteSite(t, repo, "elsewhere")

	c.Invalidate(repo)
	got, err := c.Config(repo)
	if err != nil || got.CurrentSite != "elsewhere" || loads.Load() != 2 {
		t.Fatalf("invalidated config not read again: %+v (%d reads, %v)", got, loads.Load(), err)
	}
}

func TestReposConfigReadARepoOnceForParallelCallers(t *testing.T) {
	repo := newConfigRepo(t)
	c := NewRepos()
	loads, _ := countLoads(t, c)

	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Config(repo); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()

	if loads.Load() != 1 {
		t.Fatalf("%d reads for 50 parallel callers", loads.Load())
	}
}
