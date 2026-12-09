package db

import (
	"context"
	"log/slog"

	"vit/internal/opcontext"
	"vit/internal/types"
)

type Client struct {
	TreeIndexPool map[string]*TreeIndex
	Logger        *slog.Logger
	AttrIndexPool map[string]*AttrIndex
}

func NewClient(
	cxt context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
) (*Client, error) {
	ret := Client{
		TreeIndexPool: make(map[string]*TreeIndex),
		AttrIndexPool: make(map[string]*AttrIndex),
		Logger:        logger,
	}

	_, err := ret.GetTreeIndex(cxt, opctx, opctx.RepoPath())
	if err != nil {
		return nil, err
	}

	return &ret, nil
}

func (c *Client) GetTreeIndex(
	cxt context.Context,
	opctx *opcontext.OperationContext,
	repoPath string,
) (*TreeIndex, error) {
	treeIndex, ok := c.TreeIndexPool[repoPath]
	if ok {
		return treeIndex, nil
	}

	treeIndex, err := getTreeIndex(cxt, opctx, repoPath)
	if err != nil {
		return nil, err
	}

	c.TreeIndexPool[repoPath] = treeIndex
	return treeIndex, nil
}

func (c *Client) DropTreeCache() {
	c.TreeIndexPool = make(map[string]*TreeIndex)
}

// -- FILE LOCAL -------------------------------------------------------------

func newErrHistoryRead(nestedErr error) error {
	return types.NewInternalVitError(types.ErrHistoryInternal, nestedErr, []string{"failed to read the activity log"}, nil)
}

func newErrRepoNotMounted(repoPath string) error {
	return types.NewVitError(
		types.ErrNoRepo,
		[]string{"no vit repo at " + repoPath + ": not mounted, or moved"},
		[]any{"path", repoPath},
	)
}

func newErrDBInternal(nestedErr error, message string) error {
	return types.NewInternalVitError(types.ErrDBInternal, nestedErr, []string{message}, nil)
}
