package workspace

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"vit/internal/blob"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func ResolvePresenter(
	ctx context.Context,
	logger interface {
		Debug(msg string, args ...any)
		Info(msg string, args ...any)
	},
) (Presenter, error) {
	p, err := newHardlinkPresenter(logger)
	if err != nil {
		return nil, newErrWorkspaceInternal(
			err,
			"no usable workspace presenter (hardlinks may be unsupported here)",
		)
	}
	return p, nil
}

func PresentBranch(
	ctx context.Context,
	pool *fsutil.JSONHandlerPool,
	repoPath string,
	mount types.Mount,
	blobPath string,
	p Presenter,
	ref *types.Ref,
) (string, error) {
	ref.AssertTypeOfRef(types.RefTypeBranch)
	wsPath := fsutil.PathOS(mount.Path, RefToWorkspacePath(ref))
	blobAbs := fsutil.PathOS(blob.Root(mount), blobPath)
	if err := presentFromBlobDir(ctx, wsPath, blobAbs, false, p); err != nil {
		return "", newErrWorkspaceInternal(err, fmt.Sprintf("failed to present branch to workspace: %s", ref.RelativePath()))
	}
	if err := writePointer(ctx, pool, repoPath, mount, wsPath, ref); err != nil {
		return "", err
	}
	return wsPath, nil
}

func PresentCommit(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	p Presenter,
	r PresentCommitRequest,
) (string, error) {
	ret, err := PresentCommitFiles(ctx, opctx, p, r)
	if err != nil {
		return "", err
	}
	if err := WritePointer(ctx, opctx.JSONPool, r.Ref, r.Mount, ret); err != nil {
		return "", err
	}
	return ret, nil
}

// PresentCommitFiles presents a commit on the workspace
func PresentCommitFiles(ctx context.Context, opctx *opcontext.OperationContext, p Presenter, r PresentCommitRequest) (string, error) {
	ref := r.Ref
	ref.AssertTypeOfRef(types.RefTypeCommit)
	ret := fsutil.PathOS(
		r.Mount.Path,
		genWorkspacePathForCommit(ref.AssetPath, types.FormatTimestampLocal(r.Date), r.BranchName, r.User, ref.CommitID))
	taken := takeMovedOut(ctx, r.Content, blob.Root(r.Mount), ret, r.MovedOut)
	var files []presentedFile
	if err := presentContentDirs(ctx, r.Content, blob.Root(r.Mount), ret, "", taken, true, p, &files); err != nil {
		return "", newErrWorkspaceInternal(
			err,
			fmt.Sprintf("failed to present commit to workspace: %s", ref.AssetPath),
		)
	}
	if err := presentFiles(ctx, files, true, p); err != nil {
		return "", newErrWorkspaceInternal(
			err,
			fmt.Sprintf("failed to present commit to workspace: %s", ref.AssetPath),
		)
	}

	if r.Dependencies != nil {
		if err := aliasDependencies(ctx, opctx, ret, r.Mount.Path, r.Dependencies, ref, p); err != nil {
			return "", newErrWorkspaceInternal(
				err,
				fmt.Sprintf("failed to present commit sources: %s", ref.AssetPath),
			)
		}
	}
	if err := p.Seal(ctx, ret); err != nil {
		return "", newErrWorkspaceInternal(
			err,
			fmt.Sprintf("failed to seal commit presentation: %s", ref.AssetPath),
		)
	}
	return ret, nil
}

type PresentCommitRequest struct {
	Ref          *types.Ref  // the commit to present
	Mount        types.Mount // of the asset
	BranchName   string      // the branch it was made from
	User         string      // author
	Date         time.Time
	Content      *types.ContentNode
	Dependencies *types.DepGraph
	MovedOut     *MovedOut // what to take from the branch's workspace instead of linking it, nil for none
}

// MovedOut is what a commit's presentation takes from its branch's workspace instead of linking it from the
// blob: the files a class moves, the very files of the commit, a folder whole when all its files are.
type MovedOut struct {
	Workspace string   // the branch's workspace
	Dirs      []string // content paths of the folders to take whole
	Files     []string // content paths of the files to take one by one
}

func WritePointer(ctx context.Context, pool *fsutil.JSONHandlerPool, ref *types.Ref, mount types.Mount, wsPath string) error {
	return writePointer(ctx, pool, ref.RepoPath, mount, wsPath, ref)
}

func PresentTagFiles(ctx context.Context, opctx *opcontext.OperationContext, p Presenter, r PresentTagRequest) (string, error) {
	ref := r.Ref
	ref.AssertTypeOfRef(types.RefTypeTag)
	ret := fsutil.PathOS(r.Mount.Path, RefToWorkspacePath(ref))
	if err := presentFromContentNode(
		ctx,
		r.Content,
		blob.Root(r.Mount),
		ret,
		true,
		p,
	); err != nil {
		return "", newErrWorkspaceInternal(
			err,
			fmt.Sprintf("failed to present tag to workspace: %s", ref.RelativePath()),
		)
	}

	if r.Dependencies != nil {
		if err := aliasDependencies(ctx, opctx, ret, r.Mount.Path, r.Dependencies, ref, p); err != nil {
			return "", newErrWorkspaceInternal(
				err,
				fmt.Sprintf("failed to present tag sources: %s", ref.RelativePath()),
			)
		}
	}
	if err := p.Seal(ctx, ret); err != nil {
		return "", newErrWorkspaceInternal(
			err,
			fmt.Sprintf("failed to seal tag presentation: %s", ref.RelativePath()),
		)
	}
	return ret, nil
}

type PresentTagRequest struct {
	Ref          *types.Ref         // the tag version
	Mount        types.Mount        // of the asset
	Content      *types.ContentNode // the content of its commit
	Dependencies *types.DepGraph    // its sources and captured products to alias, nil for none
}

// -- FILE LOCAL -------------------------------------------------------------

func presentFromContentNode(
	ctx context.Context,
	node *types.ContentNode,
	blobRoot, wsPath string,
	readOnly bool,
	p Presenter,
) error {
	var files []presentedFile
	if err := presentContentDirs(ctx, node, blobRoot, wsPath, "", nil, readOnly, p, &files); err != nil {
		return err
	}
	return presentFiles(ctx, files, readOnly, p)
}

func presentFromBlobDir(
	ctx context.Context,
	wsPath, blobPath string,
	readOnly bool,
	p Presenter,
) error {
	var files []presentedFile
	if err := presentBlobDirs(ctx, wsPath, blobPath, readOnly, p, &files); err != nil {
		return err
	}
	return presentFiles(ctx, files, readOnly, p)
}

type presentedFile struct {
	blob, workspace string
}

// presentContentDirs makes the folders of node at wsPath and lists its files to present, but what taken
// holds (content paths, nodePath being node's): those are in place already.
func presentContentDirs(
	ctx context.Context,
	node *types.ContentNode,
	blobRoot, wsPath, nodePath string,
	taken map[string]bool,
	readOnly bool,
	p Presenter,
	files *[]presentedFile,
) error {
	if err := p.Present(ctx, "", wsPath, true, readOnly); err != nil {
		return err
	}
	for _, f := range node.Files {
		if taken[fsutil.PathInternal(nodePath, f.Name)] {
			continue
		}
		*files = append(*files, presentedFile{
			blob:      fsutil.PathOS(blobRoot, f.BlobTarget),
			workspace: fsutil.PathOS(wsPath, f.Name),
		})
	}
	for _, c := range node.Children {
		childPath := fsutil.PathInternal(nodePath, c.Name)
		if taken[childPath] {
			continue
		}
		if err := presentContentDirs(ctx, c, blobRoot, fsutil.PathOS(wsPath, c.Name), childPath, taken, readOnly, p, files); err != nil {
			return err
		}
	}
	return nil
}

func presentBlobDirs(
	ctx context.Context,
	wsPath, blobPath string,
	readOnly bool,
	p Presenter,
	files *[]presentedFile,
) error {
	if err := p.Present(ctx, "", wsPath, true, readOnly); err != nil {
		return err
	}
	entries, err := os.ReadDir(blobPath)
	if err != nil {
		return err
	}
	for _, e := range entries {
		src := fsutil.PathOS(blobPath, e.Name())
		dst := fsutil.PathOS(wsPath, e.Name())
		if e.IsDir() {
			if err := presentBlobDirs(ctx, dst, src, readOnly, p, files); err != nil {
				return err
			}
			continue
		}
		*files = append(*files, presentedFile{blob: src, workspace: dst})
	}
	return nil
}

func presentFiles(ctx context.Context, files []presentedFile, readOnly bool, p Presenter) error {
	return fsutil.ForEach(ctx, fsutil.IOWorkers, files, func(f presentedFile) error {
		return p.Present(ctx, f.blob, f.workspace, false, readOnly)
	})
}

func newErrWorkspaceInternal(nested error, msg string) error {
	return types.NewInternalVitError(
		types.ErrWorkspaceInternal,
		nested,
		[]string{msg},
		nil,
	)
}

// takeMovedOut moves into the presentation at wsPath what moved names in the branch's workspace, a folder
// whole when every file of it there is the commit's own and it holds no other, else its files one by one
// when they are the commit's own: a file written since the commit stays on the branch. It returns the
// content paths taken; what could not be is presented from the blob.
func takeMovedOut(ctx context.Context, content *types.ContentNode, blobRoot, wsPath string, moved *MovedOut) map[string]bool {
	taken := map[string]bool{}
	if moved == nil {
		return taken
	}
	files := slices.Clone(moved.Files)
	for _, dir := range moved.Dirs {
		node := contentNodeAt(content, dir)
		if node == nil {
			continue
		}
		branchDir := fsutil.PathOS(moved.Workspace, dir)
		isCommitted := isWholeCommitted(ctx, node, blobRoot, branchDir)
		if isCommitted && takeOne(branchDir, fsutil.PathOS(wsPath, dir)) {
			taken[dir] = true
			continue
		}
		walkContentPaths(node, dir, func(path string) { files = append(files, path) })
	}
	blobPaths := blob.ContentBlobPaths(content, blobRoot)
	var mu sync.Mutex
	_ = fsutil.ForEach(ctx, fsutil.IOWorkers, files, func(path string) error {
		branchFile := fsutil.PathOS(moved.Workspace, path)
		isCommitted := fsutil.IsSameFile(branchFile, blobPaths[path])
		if isCommitted && takeOne(branchFile, fsutil.PathOS(wsPath, path)) {
			mu.Lock()
			taken[path] = true
			mu.Unlock()
		}
		return nil
	})
	return taken
}

// takeOne moves the file or folder from into to, making the folder holding to; it tells whether it moved.
func takeOne(from, to string) bool {
	if err := os.MkdirAll(fsutil.DirOS(to), 0o755); err != nil {
		return false
	}
	return os.Rename(from, to) == nil
}

// isWholeCommitted tells whether the folder branchDir holds exactly the files of node, each the commit's own.
func isWholeCommitted(ctx context.Context, node *types.ContentNode, blobRoot, branchDir string) bool {
	blobPaths := blob.ContentBlobPaths(node, blobRoot)
	onTheBranch, err := fsutil.NewDirStatFromDir(ctx, branchDir, nil)
	if err != nil || len(onTheBranch.Data) != len(blobPaths) {
		return false
	}
	paths := slices.Collect(maps.Keys(blobPaths))
	err = fsutil.ForEach(ctx, fsutil.IOWorkers, paths, func(path string) error {
		if !fsutil.IsSameFile(fsutil.PathOS(branchDir, path), blobPaths[path]) {
			return errNotCommitted
		}
		return nil
	})
	return err == nil
}

var errNotCommitted = errors.New("a file of the folder is not the commit's")

func contentNodeAt(root *types.ContentNode, path string) *types.ContentNode {
	node := root
	for _, name := range fsutil.SplitInternal(path) {
		var next *types.ContentNode
		for _, c := range node.Children {
			if c.Name == name {
				next = c
				break
			}
		}
		if next == nil {
			return nil
		}
		node = next
	}
	return node
}

func walkContentPaths(node *types.ContentNode, prefix string, fn func(string)) {
	for _, f := range node.Files {
		fn(fsutil.PathInternal(prefix, f.Name))
	}
	for _, c := range node.Children {
		walkContentPaths(c, fsutil.PathInternal(prefix, c.Name), fn)
	}
}
