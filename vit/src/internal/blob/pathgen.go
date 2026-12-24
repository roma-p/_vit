package blob

import (
	"fmt"
	"time"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/types"
)

// Root returns where the blobs of the assets of mount m are: the .vit of the repo for master, the marker
// folder of the mount otherwise.
func Root(m types.Mount) string {
	isMaster := m.Name == types.MasterMount
	if isMaster {
		return fsutil.PathOS(m.Path, ".vit", "blob")
	}
	return fsutil.PathOS(m.Path, config.MountMarkerDir, "blob")
}

func commitBlobPath(blobRoot, assetPath, branch, user string, timestamp time.Time) string {
	base := fsutil.BaseInternal(assetPath)
	filename := fmt.Sprintf("%s-%s-%s-%s-%s",
		base, branch, types.FormatTimestampLocal(timestamp), user, fsutil.GenerateUID(2))
	return fsutil.PathOS(blobRoot, assetPath, "commits", filename)
}

func branchBlobPath(blobRoot, assetPath, branchName string) string {
	base := fsutil.BaseInternal(assetPath)
	filename := fmt.Sprintf("%s-branch=%s", base, branchName)
	return fsutil.PathOS(blobRoot, assetPath, "branches", filename)
}

func manifestPath(blobPath string) string {
	return blobPath + "_manifest.json"
}
