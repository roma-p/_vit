package db

import (
	"encoding/json"
	"maps"
	"os"
	"slices"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// metaInlineMax is max size metadata can be before beeing store in a separate file.
// (to keep asset json small enough)
const metaInlineMax = 512

// GetObjectMeta returns the meta of the object ref names on asset, inline or from their document.
func GetObjectMeta(repoPath string, a *types.Asset, ref *types.Ref) (types.Meta, error) {
	meta, inFile, err := objectMeta(a, ref)
	if err != nil {
		return nil, err
	}
	if !*inFile {
		return maps.Clone(*meta), nil
	}
	b, err := os.ReadFile(pathObjectMeta(repoPath, a, ref))
	if err != nil {
		return nil, newErrDBInternal(err, "could not read the meta of "+ref.ObjectPath())
	}
	var ret types.Meta
	if err := json.Unmarshal(b, &ret); err != nil {
		return nil, newErrDBInternal(err, "could not parse the meta of "+ref.ObjectPath())
	}
	return ret, nil
}

// SetObjectMeta sets and removes meta of the object ref names on asset (held for write), at time t.
// Small meta stay inline; bigger ones are written to their own document first.
func SetObjectMeta(
	repoPath string,
	a *types.Asset,
	ref *types.Ref,
	set map[string]json.RawMessage,
	rm []string,
	t int64,
) error {
	meta, inFile, err := objectMeta(a, ref)
	if err != nil {
		return err
	}
	cur, err := GetObjectMeta(repoPath, a, ref)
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
		if err := cur.Remove(k, t); err != nil {
			return err
		}
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return newErrDBInternal(err, "could not encode the meta of "+ref.ObjectPath())
	}
	if len(b) <= metaInlineMax {
		*meta, *inFile = cur, false
		return nil
	}
	if err := fsutil.WriteFileAtomic(pathObjectMeta(repoPath, a, ref), 0o644, func(f *os.File) error {
		_, err := f.Write(b)
		return err
	}); err != nil {
		return newErrDBInternal(err, "could not write the meta of "+ref.ObjectPath())
	}
	*meta, *inFile = nil, true
	return nil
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

func pathObjectMeta(repoPath string, a *types.Asset, ref *types.Ref) string {
	key := a.AssetUID + ref.ObjectPath()
	if ref.RefType == types.RefTypeTag {
		key += "@site=" + ref.Site
	}
	return fsutil.StorePath(repoPath, types.StoreKindMeta, fsutil.StoreID(key), ".json")
}
