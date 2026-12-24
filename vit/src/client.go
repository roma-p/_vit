package vit

import (
	"context"
	"log/slog"

	"vit/internal/cache"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

type Client struct {
	logger   *slog.Logger
	progress types.ProgressWriter
	caches   *cache.ClientCaches
	watch    *watcher // the subscriptions of the client, shared with the clients WithOutput makes
}

func NewClient(ctx context.Context, logger *slog.Logger, progress types.ProgressWriter) (*Client, error) {
	if progress == nil {
		progress = &types.ProgressWriterEmpty{}
	}

	caches := cache.NewClientCaches()
	return &Client{
		logger:   logger,
		progress: progress,
		caches:   caches,
		watch:    newWatcher(caches, logger),
	}, nil
}

// WithOutput returns the client writing its logs and its progress to these, for one request: its caches are
// the same, shared with the client it comes from.
func (c *Client) WithOutput(logger *slog.Logger, progress types.ProgressWriter) *Client {
	if progress == nil {
		progress = &types.ProgressWriterEmpty{}
	}
	withOutput := *c
	withOutput.logger, withOutput.progress = logger, progress
	return &withOutput
}

func (c *Client) Dispose() {
}

func (c *Client) withOperation(ctx context.Context, path string, fn func(*opcontext.OperationContext, string) error) error {
	const writeConfig = false
	return opcontext.WithOperationContext(ctx, c.caches, path, writeConfig, fn)
}

// withConfigWrite is withOperation for an operation that writes the config of its repo (opctx.Config):
// written once fn succeeds.
func (c *Client) withConfigWrite(ctx context.Context, path string, fn func(*opcontext.OperationContext, string) error) error {
	const writeConfig = true
	return opcontext.WithOperationContext(ctx, c.caches, path, writeConfig, fn)
}

// runTransaction runs the operation of r within its transaction, with the client's logger, progress and
// workspace presenter.
func (c *Client) runTransaction(ctx context.Context, r transaction.Request) error {
	presenter, err := workspace.ResolvePresenter(ctx, c.logger)
	if err != nil {
		return err
	}
	r.Presenter, r.Logger, r.Progress = presenter, c.logger, c.progress
	r.OnWritten = c.watch.written
	return transaction.Run(ctx, r)
}

// resolveUserPath transform path user gave according following rules:
// - 1. if stats with :/ -> from root of repo
// - 2. otherwise relative from user path or absolute
// this does not concern the first path user give us, since this one is used to
// resolve the repo path.
func resolveUserPath(ctx context.Context, p string) (string, error) {
	abs, err := fsutil.ResolveUserPath(ctx, p)
	if err != nil {
		return "", types.NewVitError(types.ErrInvalidInut, []string{"invalid path " + p + ": " + err.Error()}, []any{"path", p})
	}
	return abs, nil
}
