package workspace

import (
	"context"
	"fmt"
	"sync"

	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

func PresentSources(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	g *types.DepGraph,
	root *types.Ref,
	p Presenter,
) error {
	rootWorkspacePath, ok, err := ResolveWorkspacePathFromRef(opctx, root.RepoPath, root)
	if err != nil {
		return err
	}
	if !ok {
		return newErrWorkspaceInternal(
			fmt.Errorf("consumer not presented: %s", root.RelativePath()),
			"present sources: consumer has no pointer",
		)
	}
	return aliasDependencies(ctx, opctx, rootWorkspacePath, g, root, p)
}

func PresentProduct(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	origin *types.Ref,
	name string,
	target *types.Ref,
	p Presenter,
) error {
	originWorkspacePath, ok, err := ResolveWorkspacePathFromRef(opctx, origin.RepoPath, origin)
	if err != nil {
		return err
	}
	if !ok {
		return newErrWorkspaceInternal(
			fmt.Errorf("origin not presented: %s", origin.RelativePath()),
			"present product: origin has no pointer",
		)
	}
	productWorkspacePath := fsutil.PathOS(originWorkspacePath, name)

	targetWorkspacePath, ok, err := ResolveWorkspacePathFromRef(opctx, refRepoPath(target, origin.RepoPath), target)
	if err != nil {
		return err
	}
	if !ok {
		return newErrWorkspaceInternal(
			fmt.Errorf("product target not presented: %s", target.RelativePath()),
			"present product: target branch has no presentation",
		)
	}

	if err := p.Unpresent(productWorkspacePath); err != nil {
		return err
	}
	return p.Alias(ctx, targetWorkspacePath, productWorkspacePath)
}

func sameObject(a, b *types.Ref) bool {
	return a.RepoUID == b.RepoUID && a.AssetPath == b.AssetPath && a.ObjectPath() == b.ObjectPath()
}

func refRepoPath(ref *types.Ref, fallback string) string {
	if ref.RepoPath != "" {
		return ref.RepoPath
	}
	return fallback
}

// -- FILE LOCAL -------------------------------------------------------------

func aliasDependencies(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	currentWorkspacePath string,
	g *types.DepGraph,
	current *types.Ref,
	p Presenter,
) error {
	var edges []types.DependencyGraphEdge
	for _, e := range g.Edges {
		if !sameObject(e.Consumer, current) {
			continue
		}
		if isPresentedAsAlias(e) {
			edges = append(edges, e)
		}
	}
	for _, e := range edges {
		opctx.RepoRefFor(e.Provider.RepoUID)
	}
	errs := make([]error, len(edges))
	slots := make(chan struct{}, maxParallelSources)
	var wg sync.WaitGroup
	for i, e := range edges {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			errs[i] = aliasSource(ctx, opctx, currentWorkspacePath, e, current, p)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

const maxParallelSources = 16

func isPresentedAsAlias(e types.DependencyGraphEdge) bool {
	switch e.Type {
	case types.AssetDependencySource:
		return true
	case types.AssetDependencyProduct:
		isCapturedWithThisObject := e.Provider != nil
		return isCapturedWithThisObject
	default:
		return false
	}
}

func aliasSource(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	currentWorkspacePath string,
	e types.DependencyGraphEdge,
	current *types.Ref,
	p Presenter,
) error {
	target := e.Provider
	sourceWorkspacePath := fsutil.PathOS(currentWorkspacePath, e.Name)

	if err := p.Unpresent(sourceWorkspacePath); err != nil {
		return err
	}

	targetWorkspacePath, ok, err := ResolveWorkspacePathFromRef(opctx, refRepoPath(target, current.RepoPath), target)
	if err != nil {
		return err
	}
	if !ok {
		// TODO: later.
		return newErrWorkspaceInternal(
			fmt.Errorf("source provider not presented: %s", target.RelativePath()),
			"present sources: cannot alias a provider that has no presentation",
		)
	}
	return p.Alias(ctx, targetWorkspacePath, sourceWorkspacePath)
}
