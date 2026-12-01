package vit

import (
	"context"
	"log/slog"

	"vit/internal/fsutil"
	"vit/internal/types"
)

type Client struct {
	logger   *slog.Logger
	progress types.ProgressWriter
}

func NewClient(ctx context.Context, logger *slog.Logger, progress types.ProgressWriter) (*Client, error) {
	if progress == nil {
		progress = &types.ProgressWriterEmpty{}
	}

	return &Client{
		logger:   logger,
		progress: progress,
	}, nil
}

func (c *Client) Dispose() {
}

// resolveUserPath transform path user gave according following rules:
// - 1. if stats with :/ -> from root of repo
// - 2. otherwise relative from user path or absolute
// this does not concern the first path user give us, since this one is used to
// resolve the repo path.
func resolveUserPath(p string) (string, error) {
	abs, err := fsutil.ResolveUserPath(p)
	if err != nil {
		return "", types.NewVitError(types.ErrInvalidInut, []string{"invalid path " + p + ": " + err.Error()}, []any{"path", p})
	}
	return abs, nil
}
