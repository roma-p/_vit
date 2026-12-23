package types

// MasterMount names the mount of the repo root, which holds the whole .vit: an asset with no mount
// recorded is there.
// MasterMount is the name of the master mount point.
// master mount point:
// - has a .vit subfolder (not a vit-mount)
// - holds the entire database of the repo.
// - holds assets blobs and workspace by default (can be overwrite to be hold by other mount point).
const MasterMount = "master"

// Mount is the description of a mount point. UID is cross site, Name and Path can be tweak per site.
type Mount struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
	Path string `json:"path"`
}
