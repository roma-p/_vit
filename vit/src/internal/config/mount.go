package config

import (
	"os"
	"regexp"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/types"
)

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

// AddMount adds the mount m to the config c: it checks the name and the directory, marks the directory and
// checks hard links work there (the workspaces are hard links). Whoever got c for write writes it, and
// removes the marker (RemoveMountMarker) when it cannot.
func AddMount(c *RepoConfig, m types.Mount) error {
	if err := checkMountName(c, m.Name); err != nil {
		return err
	}
	if err := checkMountPath(c, m.Path); err != nil {
		return err
	}
	markerDir := fsutil.PathOS(m.Path, fsutil.MountMarkerDir)
	if err := os.MkdirAll(markerDir, 0o755); err != nil {
		return newConfigWriteError(mountMarkerPath(m.Path), err)
	}
	if err := fsutil.CheckHardlinkIn(markerDir); err != nil {
		RemoveMountMarker(m.Path)
		return err
	}
	marker := &MountMarker{RepoUID: c.RepoUID, MountUID: m.UID, Name: m.Name, Master: c.RepoPath}
	if err := WriteMountMarker(m.Path, marker); err != nil {
		RemoveMountMarker(m.Path)
		return newConfigWriteError(mountMarkerPath(m.Path), err)
	}
	if c.Mounts == nil {
		c.Mounts = make(map[string]MountEntry)
	}
	c.Mounts[m.UID] = MountEntry{Name: m.Name, Path: m.Path}
	return nil
}

// RemoveMountMarker removes the marker of the mount at mountPath.
func RemoveMountMarker(mountPath string) {
	_ = os.RemoveAll(fsutil.PathOS(mountPath, fsutil.MountMarkerDir))
}

// MountStatus tells whether the mount m of c is at its path on this workstation, with its marker.
func MountStatus(c *RepoConfig, m types.Mount) string {
	if _, err := os.Stat(m.Path); err != nil {
		return types.MountMissing
	}
	marker, err := ReadMountMarker(m.Path)
	isOurs := err == nil && marker.RepoUID == c.RepoUID && marker.MountUID == m.UID
	if !isOurs {
		return types.MountUnmarked
	}
	return types.MountOK
}

func ReadMountMarker(mountPath string) (*MountMarker, error) {
	h, err := fsutil.NewJSONHandlerFromFile[MountMarker](mountMarkerPath(mountPath))
	if err != nil {
		return nil, err
	}
	return h.Data, nil
}

func WriteMountMarker(mountPath string, m *MountMarker) error {
	if err := os.MkdirAll(fsutil.PathOS(mountPath, fsutil.MountMarkerDir), 0o755); err != nil {
		return err
	}
	return fsutil.NewJSONHandlerFromPath(mountMarkerPath(mountPath), m).Write()
}

// -- FILE LOCAL -------------------------------------------------------------

func mountMarkerPath(mountPath string) string {
	return fsutil.PathOS(mountPath, fsutil.MountMarkerDir, "mount.json")
}

// namePattern is what the name of a mount or a class is made of.
var namePattern = regexp.MustCompile(`^[a-z0-9_-]+$`)

func checkMountName(c *RepoConfig, name string) error {
	if name == types.MasterMount {
		return newErrMountName(types.MasterMount+" is the repo root's mount: name the mount otherwise", name)
	}
	if !namePattern.MatchString(name) {
		return newErrMountName("a mount name is made of a-z, 0-9, _ and -: "+name, name)
	}
	for _, other := range c.Mounts {
		if other.Name == name {
			return newErrMountName("the repo has a mount named "+name+" already", name)
		}
	}
	return nil
}

// checkMountPath refuses a directory a mount cannot take: missing, not a directory, the mount of a repo
// already, a repo or a mount or within one, or holding the repo.
func checkMountPath(c *RepoConfig, path string) error {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return types.NewVitError(types.ErrPathNotFound, []string{"no directory at " + path}, []any{"path", path})
	}
	marker, err := ReadMountMarker(path)
	if err == nil && marker.RepoUID != c.RepoUID {
		return newErrMountTaken(path+" is a mount of another repo already", path)
	}
	if err == nil {
		return newErrMountTaken(path+" is the mount "+marker.Name+" of this repo already", path)
	}
	if root, _, err := fsutil.FindVitRootFromPath(path, false); err == nil {
		return newErrMountInARepo(path, root)
	}
	if fsutil.IsWithinOS(path, c.RepoPath) {
		return newErrMountInARepo(path, c.RepoPath)
	}
	return nil
}

func newErrMountName(message, name string) error {
	return types.NewVitError(types.ErrInvalidInut, []string{message}, []any{"name", name})
}

func newErrMountInARepo(path, repo string) error {
	return types.NewVitError(
		types.ErrNestedRepo,
		[]string{"a mount is a directory apart from every repo and mount: " + path},
		[]any{"path", path, "repo", repo},
	)
}

func newErrMountTaken(message, path string) error {
	return types.NewVitError(types.ErrPathTaken, []string{message}, []any{"path", path})
}
