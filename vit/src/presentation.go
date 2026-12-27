package vit

import (
	"context"
	"log/slog"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

type presentationKind string

const (
	presentationCommit presentationKind = "commit"
	presentationTag    presentationKind = "tag"
)

// presentation is one commit or tag to present in the workspace at the end of an operation.
type presentation struct {
	kind      presentationKind
	ref       *types.Ref
	commit    workspace.PresentCommitRequest
	tag       workspace.PresentTagRequest
	workspace string // the folder presented, empty when the presentation failed
}

// presentAll presents the files of every object side by side, then writes their pointers in sequence:
// the files are the heavy part, the pointers go through the JSON pool, which is not shared.
func presentAll(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	p workspace.Presenter,
	all []*presentation,
) {
	_ = fsutil.ForEach(ctx, fsutil.IOWorkers, all, func(one *presentation) error {
		var path string
		var err error
		switch one.kind {
		case presentationCommit:
			path, err = workspace.PresentCommitFiles(ctx, opctx, p, one.commit)
		case presentationTag:
			path, err = workspace.PresentTagFiles(ctx, opctx, p, one.tag)
		}
		if err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "ref", one.ref.RelativePath(), "err", err)
			return nil
		}
		one.workspace = path
		return nil
	})

	for _, one := range all {
		if one.workspace == "" {
			continue
		}
		mount := one.commit.Mount
		if one.kind == presentationTag {
			mount = one.tag.Mount
		}
		if err := workspace.WritePointer(ctx, opctx.JSONPool, one.ref, mount, one.workspace); err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "ref", one.ref.RelativePath(), "err", err)
			one.workspace = ""
		}
	}
}

// commitPresentation updates the dependency graph of a new commit, then readies its presentation.
func commitPresentation(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	c *operationCommit,
) *presentation {
	ref, graph := c.dependencyGraph(ctx, opctx, logger)
	fillProviderRepoPaths(opctx, graph)
	return &presentation{
		kind: presentationCommit,
		ref:  ref,
		commit: workspace.PresentCommitRequest{
			Ref:          ref,
			Mount:        c.mount,
			BranchName:   c.Ref.BranchName,
			User:         opctx.User,
			Date:         opctx.TimeStamp,
			Content:      c.contentNode,
			Dependencies: graph,
			MovedOut:     movedOutOf(opctx, c),
		},
	}
}

// movedOutOf lists what the presentation of the commit c takes from its branch's workspace: its files a
// class moves, a folder whole when all its files are moved.
func movedOutOf(opctx *opcontext.OperationContext, c *operationCommit) *workspace.MovedOut {
	cfg := classConfigOf(opctx, c.Ref.RepoUID)
	isMoved := movedByClasses(opctx, c.Ref.RepoUID, c.classes)
	if isMoved == nil || c.workspaceDirStat == nil {
		return nil
	}
	moved := &workspace.MovedOut{Workspace: c.workspaceDirStat.RootAbsPath}
	var walk func(node *types.ContentNode, path string)
	walk = func(node *types.ContentNode, path string) {
		for _, f := range node.Files {
			filePath := fsutil.PathInternal(path, f.Name)
			if isMoved(filePath) {
				moved.Files = append(moved.Files, filePath)
			}
		}
		for _, child := range node.Children {
			childPath := fsutil.PathInternal(path, child.Name)
			if cfg.IsWhollyMoved(c.classes, childPath) {
				moved.Dirs = append(moved.Dirs, childPath)
				continue
			}
			walk(child, childPath)
		}
	}
	walk(c.contentNode, "")
	return moved
}

// tagPresentation readies the presentation of a new tag version, with its dependency graph.
func tagPresentation(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
	ref *types.Ref,
	mount types.Mount,
	content *types.ContentNode,
) *presentation {
	graph, err := db.GetDependencies(ctx, opctx, ref)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "tag: dep graph read failed", "err", err)
	}
	fillProviderRepoPaths(opctx, graph)
	return &presentation{
		kind: presentationTag,
		ref:  ref,
		tag: workspace.PresentTagRequest{
			Ref:          ref,
			Mount:        mount,
			Content:      content,
			Dependencies: graph,
		},
	}
}

// fillProviderRepoPaths gives the providers of g their repo path, which the graph does not store: a
// product or a source may live in another repo.
func fillProviderRepoPaths(opctx *opcontext.OperationContext, g *types.DepGraph) {
	if g == nil {
		return
	}
	for i := range g.Edges {
		opctx.FillRepoPath(g.Edges[i].Provider)
	}
}
