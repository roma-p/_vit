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
			path, err = workspace.PresentCommitFiles(ctx, p, one.commit)
		case presentationTag:
			path, err = workspace.PresentTagFiles(ctx, p, one.tag)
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
		if err := workspace.WritePointer(ctx, opctx.JSONPool, one.ref, one.workspace); err != nil {
			logger.Log(ctx, slog.LevelError, "workspace present failed", "ref", one.ref.RelativePath(), "err", err)
			one.workspace = ""
		}
	}
}

// commitPresentation updates the dependency graph of a new commit, then readies its presentation.
func commitPresentation(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	c *operationCommit,
) *presentation {
	ref, graph := c.updateDepGraph(ctx, opctx, dbClient, logger)
	fillProviderRepoPaths(opctx, graph)
	return &presentation{
		kind: presentationCommit,
		ref:  ref,
		commit: workspace.PresentCommitRequest{
			Ref:          ref,
			BranchName:   c.Ref.BranchName,
			User:         opctx.User,
			Date:         opctx.TimeStamp,
			Content:      c.contentNode,
			Dependencies: graph,
		},
	}
}

// tagPresentation updates the dependency graph of a new tag version, then readies its presentation.
func tagPresentation(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	ref *types.Ref,
	content *types.ContentNode,
) *presentation {
	if err := db.UpdateDepGraphForTag(ctx, opctx, dbClient, ref); err != nil {
		logger.Log(ctx, slog.LevelError, "tag: dep graph update failed", "err", err)
	}
	graph, err := db.GetDependencies(ctx, opctx, dbClient, ref)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "tag: dep graph read failed", "err", err)
	}
	fillProviderRepoPaths(opctx, graph)
	return &presentation{
		kind: presentationTag,
		ref:  ref,
		tag: workspace.PresentTagRequest{
			Ref:          ref,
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
		provider := g.Edges[i].Provider
		hasNoRepoPath := provider != nil && provider.RepoPath == ""
		if hasNoRepoPath {
			provider.RepoPath = opctx.RepoRefFor(provider.RepoUID).Path
		}
	}
}
