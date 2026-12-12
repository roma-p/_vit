package db

import (
	"context"
	"log/slog"

	"vit/internal/opcontext"
	"vit/internal/types"
)

type Client struct {
	Logger        *slog.Logger
	AttrIndexPool map[string]*AttrIndex
}

func NewClient(
	cxt context.Context,
	opctx *opcontext.OperationContext,
	logger *slog.Logger,
) (*Client, error) {
	ret := Client{
		AttrIndexPool: make(map[string]*AttrIndex),
		Logger:        logger,
	}

	_, err := opctx.TreeIndex(cxt, opctx.RepoPath())
	if err != nil {
		return nil, err
	}

	return &ret, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func newErrHistoryRead(nestedErr error) error {
	return types.NewInternalVitError(types.ErrHistoryInternal, nestedErr, []string{"failed to read the activity log"}, nil)
}

func newErrDBInternal(nestedErr error, message string) error {
	return types.NewInternalVitError(types.ErrDBInternal, nestedErr, []string{message}, nil)
}
