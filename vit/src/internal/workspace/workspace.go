package workspace

import (
	"context"
	"fmt"
	"os"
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
	if err := presentContentDirs(ctx, node, blobRoot, wsPath, readOnly, p, &files); err != nil {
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

func presentContentDirs(
	ctx context.Context,
	node *types.ContentNode,
	blobRoot, wsPath string,
	readOnly bool,
	p Presenter,
	files *[]presentedFile,
) error {
	if err := p.Present(ctx, "", wsPath, true, readOnly); err != nil {
		return err
	}
	for _, f := range node.Files {
		*files = append(*files, presentedFile{
			blob:      fsutil.PathOS(blobRoot, f.BlobTarget),
			workspace: fsutil.PathOS(wsPath, f.Name),
		})
	}
	for _, c := range node.Children {
		if err := presentContentDirs(ctx, c, blobRoot, fsutil.PathOS(wsPath, c.Name), readOnly, p, files); err != nil {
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
