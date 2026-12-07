package fsutil

import (
	"context"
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

// StoreObject is what a file of a store holds: its repo, its kind and its id.
type StoreObject struct {
	RepoPath string
	Kind     types.StoreKind
	ID       string
}

// StoreObjectOf reads back a path built by StorePath: <repo>/.vit/store/<group>/<shard>/<kind>_<id><ext>.
func StoreObjectOf(path string) (StoreObject, bool) {
	fileName := BaseOS(path)
	shardDir := DirOS(path)
	groupDir := DirOS(shardDir)
	storeDir := DirOS(groupDir)
	vitDir := DirOS(storeDir)
	isInAStore := BaseOS(storeDir) == "store" && BaseOS(vitDir) == ".vit"
	if !isInAStore {
		return StoreObject{}, false
	}

	ext := ExtOS(fileName)
	for _, kind := range types.StoreKinds {
		isKindGroup := string(kind.Group()) == BaseOS(groupDir)
		if !isKindGroup {
			continue
		}
		id, ok := StoreIDOf(kind, fileName, ext)
		if !ok {
			continue
		}
		isInItsShard := len(id) >= 2 && storeShard(id) == BaseOS(shardDir)
		if !isInItsShard {
			continue
		}
		return StoreObject{RepoPath: DirOS(vitDir), Kind: kind, ID: id}, true
	}
	return StoreObject{}, false
}

// ReadStoreObjects reads the objects of a kind by id, in parallel, each absence confirmed by tries
// reads: the objects read, and the ids of those gone.
func ReadStoreObjects[T any](
	ctx context.Context,
	repoPath string,
	kind types.StoreKind,
	ids []string,
	tries int,
) (map[string]*T, []string, error) {
	objects := make([]*T, len(ids))
	err := ForEach(ctx, IOWorkers, Indices(len(ids)), func(at int) error {
		path := StorePath(repoPath, kind, ids[at], ".json")
		object, err := ReadJSONConfirmed[T](path, tries)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		objects[at] = object
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	read := map[string]*T{}
	var gone []string
	for at, id := range ids {
		if objects[at] == nil {
			gone = append(gone, id)
			continue
		}
		read[id] = objects[at]
	}
	return read, gone, nil
}

func StoreIDOf(kind types.StoreKind, fileName, ext string) (string, bool) {
	id, ok := strings.CutPrefix(fileName, StorePrefix(kind))
	if !ok || !strings.HasSuffix(id, ext) {
		return "", false
	}
	return strings.TrimSuffix(id, ext), true
}
