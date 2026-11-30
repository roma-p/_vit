package fsutil

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"vit/internal/types"
)

const storeShards = 256

func StoreDir(repoPath string) string {
	return PathOS(repoPath, ".vit", "store")
}

func StorePath(repoPath string, kind types.StoreKind, id, ext string) string {
	return PathOS(StoreShardDir(repoPath, kind, id), storeFileName(kind, id, ext))
}

func StoreShardDir(repoPath string, kind types.StoreKind, id string) string {
	return PathOS(StoreGroupDir(repoPath, kind), storeShard(id))
}

func StoreGroupDir(repoPath string, kind types.StoreKind) string {
	return PathOS(StoreDir(repoPath), string(kind.Group()))
}

func storeShard(id string) string {
	return id[:2]
}

func storeFileName(kind types.StoreKind, id, ext string) string {
	return StorePrefix(kind) + id + ext
}

func StorePrefix(kind types.StoreKind) string {
	return string(kind) + "_"
}

func StoreID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:16])
}

func StoreShardDirs(repoPath string) []string {
	var dirs []string
	for _, g := range types.StoreGroups {
		for i := range storeShards {
			dirs = append(dirs, PathOS(StoreDir(repoPath), string(g), fmt.Sprintf("%02x", i)))
		}
	}
	return dirs
}

func StoreIDOf(kind types.StoreKind, fileName, ext string) (string, bool) {
	id, ok := strings.CutPrefix(fileName, StorePrefix(kind))
	if !ok || !strings.HasSuffix(id, ext) {
		return "", false
	}
	return strings.TrimSuffix(id, ext), true
}
