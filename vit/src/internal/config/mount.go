package config

import (
	"context"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// MountMarkerDir is where extra mount point config is written
const MountMarkerDir = ".vit-mount"

// MountEntry is how Mount are recorded in config.json
type MountEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// MountMarker is the minimal config written in MountMarkderDir
// to connect it to the master mount.
type MountMarker struct {
	RepoUID  string `json:"repo_uid"`
	MountUID string `json:"mount_uid"`
	Name     string `json:"name"`
	Master   string `json:"master"`
}

// MountList returns the mounts the config records besides master, by name.
func (c *RepoConfig) MountList() []types.Mount {
	mounts := make([]types.Mount, 0, len(c.Mounts))
	for uid, e := range c.Mounts {
		mounts = append(mounts, types.Mount{UID: uid, Name: e.Name, Path: e.Path})
	}
	slices.SortFunc(mounts, func(a, b types.Mount) int { return strings.Compare(a.Name, b.Name) })
	return mounts
}

func AddMount(ctx context.Context, repoPath string, m types.Mount) error {
	configPath := RepoConfigPath(repoPath)
	return fsutil.WithExclusiveLock(ctx, configPath, func() error {
		cfg, err := LoadRepoConfig(repoPath)
		if err != nil {
			return err
		}
		for _, other := range cfg.Mounts {
			if other.Name == m.Name {
				return newErrMountNameTaken(m.Name)
			}
		}
		if cfg.Mounts == nil {
			cfg.Mounts = make(map[string]MountEntry)
		}
		cfg.Mounts[m.UID] = MountEntry{Name: m.Name, Path: m.Path}
		if err := fsutil.NewJSONHandlerFromPath(configPath, cfg).Write(); err != nil {
			return newConfigWriteError(configPath, err)
		}
		return nil
	})
}

func ReadMountMarker(mountPath string) (*MountMarker, error) {
	h, err := fsutil.NewJSONHandlerFromFile[MountMarker](mountMarkerPath(mountPath))
	if err != nil {
		return nil, err
	}
	return h.Data, nil
}

func WriteMountMarker(mountPath string, m *MountMarker) error {
	if err := os.MkdirAll(fsutil.PathOS(mountPath, MountMarkerDir), 0o755); err != nil {
		return err
	}
	return fsutil.NewJSONHandlerFromPath(mountMarkerPath(mountPath), m).Write()
}

// -- FILE LOCAL -------------------------------------------------------------

func mountMarkerPath(mountPath string) string {
	return fsutil.PathOS(mountPath, MountMarkerDir, "mount.json")
}

func newErrMountNameTaken(name string) error {
	return types.NewVitError(types.ErrMount, []string{"the repo has a mount named " + name + " already"}, []any{"name", name})
}
