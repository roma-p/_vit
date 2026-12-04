package db

import (
	"encoding/json"
	"maps"
	"os"
	"slices"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// metaInlineMax is max size metadata can be before beeing store in a separate file.
// (to keep asset json small enough)
const metaInlineMax = 512

// GetObjectMeta returns the meta of the object ref names on asset, inline or from their document.
func GetObjectMeta(opctx *opcontext.OperationContext, repoPath string, a *types.Asset, ref *types.Ref) (types.Meta, error) {
	meta, inFile, err := objectMeta(a, ref)
	if err != nil {
		return nil, err
	}
	if !*inFile {
		return maps.Clone(*meta), nil
	}
	b, err := readMetaDoc(opctx, pathObjectMeta(repoPath, a, ref))
	if err != nil {
		return nil, newErrDBInternal(err, "could not read the meta of "+ref.ObjectPath())
	}
	var ret types.Meta
	if err := json.Unmarshal(b, &ret); err != nil {
		return nil, newErrDBInternal(err, "could not parse the meta of "+ref.ObjectPath())
	}
	return ret, nil
}

// SetObjectMeta sets and removes meta of the object ref names on asset (held for write), at the
// operation time.
// Small meta stay inline; bigger ones go to their own document, held by the pool to be written with
// the asset.
func SetObjectMeta(
	opctx *opcontext.OperationContext,
	repoPath string,
	a *types.Asset,
	ref *types.Ref,
	set map[string]json.RawMessage,
	rm []string,
) error {
	t := opctx.TimeStamp.UnixMilli()
	cur, err := GetObjectMeta(opctx, repoPath, a, ref)
	if err != nil {
		return err
	}
	if cur == nil {
		cur = types.Meta{}
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		if err := cur.Set(k, set[k], t); err != nil {
			return err
		}
	}
	for _, k := range rm {
		cur.Remove(k, t)
	}
	return putObjectMeta(opctx, repoPath, a, ref, cur)
}

// CopyObjectMeta gives the object to the live meta of the object from, as read, with their dates.
func CopyObjectMeta(opctx *opcontext.OperationContext, repoPath string, a *types.Asset, from, to *types.Ref) error {
	from, err := ResolveMetaRef(a, from)
	if err != nil {
		return err
	}
	m, err := GetVisibleMeta(opctx, repoPath, a, from)
	if err != nil {
		return err
	}
	live := types.Meta{}
	for k, v := range m {
		if !v.Rm {
			live[k] = v
		}
	}
	if len(live) == 0 {
		return nil
	}
	return putObjectMeta(opctx, repoPath, a, to, live)
}

func putObjectMeta(opctx *opcontext.OperationContext, repoPath string, a *types.Asset, ref *types.Ref, cur types.Meta) error {
	meta, inFile, err := objectMeta(a, ref)
	if err != nil {
		return err
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return newErrDBInternal(err, "could not encode the meta of "+ref.ObjectPath())
	}
	if len(b) <= metaInlineMax {
		*meta, *inFile = cur, false
		return nil
	}
	opctx.JSONPool.WriteFileOnFlush(pathObjectMeta(repoPath, a, ref), b)
	*meta, *inFile = nil, true
	return nil
}

// ResolveMetaRef returns the object ref names on asset: a snapshot is its commit, a floating tag its
// latest version.
func ResolveMetaRef(a *types.Asset, ref *types.Ref) (*types.Ref, error) {
	switch ref.RefType {
	case types.RefTypeCommit:
		if ref.CommitID == "" && ref.SnapshotKey != "" {
			id, err := resolveSnapshotKey(a, ref.SnapshotKey)
			if err != nil {
				return nil, err
			}
			return types.NewRefCommit(ref.RepoRef(), ref.AssetPath, id), nil
		}
	case types.RefTypeTag:
		_, name, err := GetTag(a, ref)
		if err != nil {
			return nil, err
		}
		return types.NewRefTag(ref.RepoRef(), ref.AssetPath, ref.TagFamily, name, ref.Site), nil
	}
	return ref, nil
}

// GetVisibleMeta returns the meta of the object ref names as read: a tag shows the meta of its commit,
// overlaid by its own.
func GetVisibleMeta(opctx *opcontext.OperationContext, repoPath string, a *types.Asset, ref *types.Ref) (types.Meta, error) {
	own, err := GetObjectMeta(opctx, repoPath, a, ref)
	if err != nil || ref.RefType != types.RefTypeTag {
		return own, err
	}
	tag, _, err := GetTag(a, ref)
	if err != nil {
		return nil, err
	}
	base, err := GetObjectMeta(opctx, repoPath, a, types.NewRefCommit(ref.RepoRef(), ref.AssetPath, tag.Commit))
	if err != nil {
		return nil, err
	}
	return base.Overlay(own), nil
}

// -- FILE LOCAL -------------------------------------------------------------

func objectMeta(a *types.Asset, ref *types.Ref) (*types.Meta, *bool, error) {
	switch ref.RefType {
	case types.RefTypeCommit:
		if c, ok := a.Commits[ref.CommitID]; ok {
			return &c.Meta, &c.MetaFile, nil
		}
	case types.RefTypeBranch:
		if b, ok := a.Branches[ref.BranchName]; ok {
			return &b.Meta, &b.MetaFile, nil
		}
	case types.RefTypeTag:
		if ref.TagName == "" {
			return nil, nil, types.NewVitError(
				types.ErrMeta,
				[]string{"meta are set on a tag version, not on a floating tag: " + ref.ObjectPath()},
				[]any{"ref", ref},
			)
		}
		if tag := a.Tags[ref.TagFamily][ref.Site][ref.TagName]; tag != nil {
			return &tag.Meta, &tag.MetaFile, nil
		}
	}
	return nil, nil, newErrObjectNotFound(ref)
}

func readMetaDoc(opctx *opcontext.OperationContext, path string) ([]byte, error) {
	if pending, ok := opctx.JSONPool.FileToFlush(path); ok {
		return pending, nil
	}
	return os.ReadFile(path)
}

func pathObjectMeta(repoPath string, a *types.Asset, ref *types.Ref) string {
	key := a.AssetUID + ref.ObjectPath()
	if ref.RefType == types.RefTypeTag {
		key += "@site=" + ref.Site
	}
	return fsutil.StorePath(repoPath, types.StoreKindMeta, fsutil.StoreID(key), ".json")
}
