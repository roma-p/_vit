package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// Pointer are objects that map worksapce -> reference
// reference -> workspace path is handled by workspace.pathgen
// but without poitner,  we would have to rely on path logic (like shotgrid sgtk)
// which is exactly what we are trying to avoid in vit
type Pointer struct {
	WorkspacePath string    `json:"workspace_path"` // relative to the root of its asset's mount
	Ref           types.Ref `json:"ref"`
}

type PointerJSON = fsutil.JSONHandler[Pointer]

// RefPointers is the reverse index of an asset's Pointers: where each of its objects is presented.
// The Pointer it names stays the truth.
type RefPointers struct {
	Mount      string            `json:"mount,omitempty"` // UID of the asset's mount, none for master
	Workspaces map[string]string `json:"workspaces"`      // object path -> workspace path relative to the mount root
}

func writePointer(
	ctx context.Context,
	pool *fsutil.JSONHandlerPool,
	repoPath string,
	mount types.Mount,
	wsPath string,
	ref *types.Ref,
) error {
	rel, err := fsutil.RelInternal(mount.Path, wsPath)
	if err != nil {
		return newErrWorkspaceInternal(err, "pointer: workspace path outside its mount: "+wsPath)
	}

	path := pointerPath(repoPath, rel)
	pool.Release(path)
	setWorkspace := func(r *RefPointers) {
		r.Mount = mount.UID
		r.Workspaces[ref.ObjectPath()] = rel
	}
	if err := editRefPointers(ctx, repoPath, ref.AssetPath, setWorkspace); err != nil {
		return newErrWorkspaceInternal(err, "pointer: reverse write failed for "+rel)
	}
	h := fsutil.NewJSONHandlerFromPath(path, &Pointer{WorkspacePath: rel, Ref: *ref})
	if err := h.Write(); err != nil {
		return newErrWorkspaceInternal(err, "pointer: write failed for "+rel)
	}
	return nil
}

// ResolveRefFromPath resolves a user-given path to a ref: first as a ref string
// (@type=value), else by walking up from the workspace path to the nearest pointer. A part of an object
// (# or ::) is refused: the command takes the whole object.
func ResolveRefFromPath(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	path string,
) (*types.Ref, error) {
	return resolveRef(ctx, opctx, path, false)
}

// ResolveRefWithInner is ResolveRefFromPath that reads a part of an object (# or ::) into the ref: for ls
// and resolve only.
func ResolveRefWithInner(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	path string,
) (*types.Ref, error) {
	return resolveRef(ctx, opctx, path, true)
}

func resolveRef(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	path string,
	isInnerRead bool,
) (*types.Ref, error) {
	repoRef, rel, err := repoRefForPath(opctx, path)
	if err != nil {
		return nil, err
	}
	ref, found, err := tryResolveRef(ctx, opctx, repoRef, rel, path, isInnerRead)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, NewErrUntrackedFile(path)
	}
	return ref, nil
}

func ResolveCreateTarget(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	path string,
) (*types.Ref, error) {
	repoRef, rel, err := repoRefForPath(opctx, path)
	if err != nil {
		return nil, err
	}
	ref, found, err := tryResolveRef(ctx, opctx, repoRef, rel, path, false)
	if err != nil {
		return nil, err
	}
	if !found {
		return types.NewRefBranch(repoRef, rel, types.DefaultBranchName), nil
	}
	return ref, nil
}

// ResolveWorkspacePathFromRef finds where a ref is presented: its reverse pointer names the
// workspace, whose pointer must record that ref, and the mount it is under. repoPath is the ref's repo.
func ResolveWorkspacePathFromRef(opctx *opcontext.OperationContext, repoPath string, ref *types.Ref) (string, bool, error) {
	path, _, ok, err := resolveWorkspace(opctx, repoPath, ref)
	return path, ok, err
}

// -- FILE LOCAL -------------------------------------------------------------

// resolveWorkspace is ResolveWorkspacePathFromRef, with the root the workspace is under: its repo root,
// or its mount's.
func resolveWorkspace(opctx *opcontext.OperationContext, repoPath string, ref *types.Ref) (string, string, bool, error) {
	switch ref.RefType {
	case types.RefTypeBranch, types.RefTypeCommit, types.RefTypeTag:
	default:
		return "", "", false, nil
	}
	reverse, err := readRefPointers(repoPath, ref.AssetPath)
	if err != nil {
		return "", "", false, newErrWorkspaceInternal(err, "cannot read the workspaces of "+ref.AssetPath)
	}
	if reverse == nil {
		return "", "", false, nil
	}
	rel, ok := reverse.Workspaces[ref.ObjectPath()]
	if !ok {
		return "", "", false, nil
	}
	pointer, err := fsutil.ReadJSONConfirmed[Pointer](pointerPath(repoPath, rel), pointerReadTries)
	if err != nil {
		return "", "", false, newErrWorkspaceInternal(err, "cannot read the pointer of the workspace "+rel)
	}
	if pointer == nil || !sameObject(&pointer.Ref, ref) {
		return "", "", false, nil
	}
	isOnMaster := reverse.Mount == ""
	if isOnMaster {
		return fsutil.PathOS(repoPath, rel), repoPath, true, nil
	}
	mount, err := opctx.MountOf(&types.Asset{RepoUID: ref.RepoUID, AssetPath: ref.AssetPath, Mount: reverse.Mount})
	if err != nil {
		return "", "", false, err
	}
	return fsutil.PathOS(mount.Path, rel), mount.Path, true, nil
}

func repoRefForPath(
	opctx *opcontext.OperationContext,
	path string,
) (*types.RepoRef, string, error) {
	if fsutil.IsAbsOS(path) {
		repoPath, rel, err := opctx.RepoRoot(fsutil.PathInternal(path))
		if err != nil {
			return nil, "", newErrWorkspaceInternal(err, "resolve ref: no repo found for "+path)
		}
		uid, err := opctx.ResolveRepoUIDFromPath(repoPath)
		if err != nil {
			return nil, "", err
		}
		return opctx.RepoRefFor(uid), rel, nil
	}
	return opctx.Repo(), fsutil.PathInternal(path), nil
}

func tryResolveRef(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	repoRef *types.RepoRef,
	rel, origPath string,
	isInnerRead bool,
) (*types.Ref, bool, error) {
	if types.HasInner(rel) {
		if !isInnerRead {
			return nil, false, types.NewErrInnerNotRead(origPath)
		}
		if _, err := types.NewRefFromPath(repoRef.Path, rel); err != nil {
			return nil, false, err
		}
	}

	// 1. ref-string form (asset@type=value); succeeds without the asset existing.
	if ref, err := types.NewRefFromPath(repoRef.Path, rel); err == nil {
		ref.RepoUID = repoRef.UID
		ref.RepoPath = repoRef.Path
		if ref.RefType == types.RefTypeTag && ref.Site == "" {
			ref.Site = repoRef.Site
		}
		return ref, true, nil
	}

	// 2. workspace path => walk up to the nearest pointer in that repo.
	for cur := rel; cur != "." && cur != "/" && cur != ""; cur = fsutil.DirInternal(cur) {
		pp := pointerPath(repoRef.Path, cur)
		if _, err := os.Stat(pp); err != nil {
			continue
		}
		h, err := fsutil.ResolveHandler[Pointer](ctx, opctx.JSONPool, pp, false, nil)
		if err != nil {
			return nil, false, NewErrUntrackedFile(origPath)
		}
		ref := h.Data.Ref
		ref.RepoUID = repoRef.UID
		ref.RepoPath = repoRef.Path
		isUnderObject := cur != rel
		if isInnerRead && isUnderObject {
			inner, err := fsutil.RelInternal(cur, rel)
			if err != nil {
				return nil, false, newErrWorkspaceInternal(err, "resolve ref: "+rel+" under "+cur)
			}
			ref.InnerType = types.InnerPath
			ref.Inner = inner
		}
		return &ref, true, nil
	}

	return nil, false, nil
}

func pointerPath(repoPath, rel string) string {
	return fsutil.StorePath(repoPath, types.StoreKindPointer, fsutil.StoreID(rel), ".json")
}

// pointerReadTries is how many reads confirm a workspace file another client may be replacing (NFS).
const pointerReadTries = 3

// readRefPointers reads the workspaces of an asset, nil when it has none: a read failing while another
// client replaces the file (stale or transient on NFS) is tried again, a file absent is not.
func readRefPointers(repoPath, assetPath string) (*RefPointers, error) {
	path := refPointersPath(repoPath, assetPath)
	var reverse *RefPointers
	err := fsutil.RetryRead(pointerReadTries, func() error {
		h, err := fsutil.NewJSONHandlerFromFile[RefPointers](path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		reverse = h.Data
		return nil
	})
	return reverse, err
}

func refPointersPath(repoPath, assetPath string) string {
	return fsutil.StorePath(repoPath, types.StoreKindRefs, fsutil.StoreID(assetPath), ".json")
}

func editRefPointers(ctx context.Context, repoPath, assetPath string, edit func(*RefPointers)) error {
	path := refPointersPath(repoPath, assetPath)
	lock, err := fsutil.AcquireExclusiveLock(ctx, path)
	if err != nil {
		return err
	}
	defer fsutil.ReleaseExclusiveLock(lock)
	reverse, err := fsutil.NewJSONHandlerFromFile[RefPointers](path)
	if fsutil.IsNotExist(err) {
		reverse, err = fsutil.NewJSONHandlerFromPath(path, &RefPointers{}), nil
	}
	if err != nil {
		return err
	}
	if reverse.Data.Workspaces == nil {
		reverse.Data.Workspaces = map[string]string{}
	}
	edit(reverse.Data)
	if !fsutil.HoldsExclusiveLock(lock) {
		return fsutil.ErrLockLost
	}
	return reverse.Write()
}

func NewErrUntrackedFile(path string) error {
	return types.NewVitError(
		types.ErrPointerNotFound,
		[]string{fmt.Sprintf("unable to find tracked file at: %s", path)},
		[]any{"path", path},
	)
}
