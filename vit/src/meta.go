package vit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"vit/internal/db"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) MetaSet(ctx context.Context, path string, values map[string]json.RawMessage) (*types.MetaResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("MetaSet", "path", path, "keys", sortedKeys(values))

	if len(values) == 0 {
		return nil, newMetaErr("no meta to set", nil)
	}
	if err := checkMetaValues(values); err != nil {
		return nil, err
	}
	return c.runMeta(ctx, path, types.CommandMetaSet, values, nil)
}

func (c *Client) MetaRm(ctx context.Context, path string, keys []string) (*types.MetaResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("MetaRm", "path", path, "keys", keys)

	if len(keys) == 0 {
		return nil, newMetaErr("no meta to remove", nil)
	}
	return c.runMeta(ctx, path, types.CommandMetaRm, nil, keys)
}

// MetaLs returns the meta of an object, only those of keys when given; a key starting with "/" is a
// JSON Pointer into a meta value.
func (c *Client) MetaLs(ctx context.Context, path string, keys ...string) (*types.MetaResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}
	c.logger.Info("MetaLs", "path", path, "keys", keys)

	var out *types.MetaResult
	err := c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, p string) error {
		ref, err := resolveMetaInputRef(ctx, opctx, p)
		if err != nil {
			return err
		}
		dbClient, err := db.NewClient(ctx, opctx, c.logger)
		if err != nil {
			return err
		}
		defer dbClient.Close()

		asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return err
		}
		ref, err = db.ResolveMetaRef(asset.Data, ref)
		if err != nil {
			return err
		}
		meta, err := db.GetVisibleMeta(opctx, ref.RepoPath, asset.Data, ref)
		if err != nil {
			return err
		}
		live := meta.GetLive()
		if len(keys) > 0 {
			kept := make(map[string]json.RawMessage, len(keys))
			for _, k := range keys {
				v, ok := live[k]
				if strings.HasPrefix(k, "/") {
					v, ok = types.MetaAt(live, k)
				}
				if ok {
					kept[k] = v
				}
			}
			live = kept
		}
		out = &types.MetaResult{Ref: ref.AbsolutePath(), Meta: live}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type operationMeta struct {
	// input given at init
	Ref *types.Ref
	Set map[string]json.RawMessage
	Rm  []string

	// filled at Validate, then DBUpdate
	visible types.Meta
}

func (o *operationMeta) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	return nil
}

func (o *operationMeta) Locks() transaction.Locks {
	return transaction.Locks{Edited: []*types.Ref{o.Ref}, EditOp: transaction.TransactionMeta}
}

func (o *operationMeta) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.Ref, false)
	if err != nil {
		return err
	}
	if o.Ref, err = db.ResolveMetaRef(asset.Data, o.Ref); err != nil {
		return err
	}
	visible, err := db.GetVisibleMeta(opctx, o.Ref.RepoPath, asset.Data, o.Ref)
	if err != nil {
		return err
	}
	live := visible.GetLive()
	for _, k := range o.Rm {
		if _, ok := live[k]; !ok {
			return newMetaErr(
				fmt.Sprintf("no meta %q on %s", k, o.Ref.RelativePath()),
				[]any{"key", k, "ref", o.Ref.RelativePath()},
			)
		}
	}
	return nil
}

func (o *operationMeta) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	return &types.BlobUpdatePlan{}, nil
}

func (o *operationMeta) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	asset, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.Ref, true)
	if err != nil {
		return err
	}
	if err := db.SetObjectMeta(opctx, o.Ref.RepoPath, asset.Data, o.Ref, o.Set, o.Rm); err != nil {
		return err
	}
	o.visible, err = db.GetVisibleMeta(opctx, o.Ref.RepoPath, asset.Data, o.Ref)
	return err
}

func (o *operationMeta) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
) {
}

func (o *operationMeta) HistorySummary() string {
	parts := make([]string, 0, len(o.Set)+len(o.Rm))
	for _, k := range sortedKeys(o.Set) {
		parts = append(parts, k+"="+string(o.Set[k]))
	}
	for _, k := range o.Rm {
		parts = append(parts, "-"+k)
	}
	return strings.Join(parts, " ")
}

// -- FILE LOCAL -------------------------------------------------------------

func (c *Client) runMeta(
	ctx context.Context,
	path string,
	command types.VitCommand,
	set map[string]json.RawMessage,
	rm []string,
) (*types.MetaResult, error) {
	presenter, err := workspace.ResolvePresenter(ctx, c.logger)
	if err != nil {
		return nil, err
	}

	var out *types.MetaResult
	err = c.withOperation(ctx, path, func(opctx *opcontext.OperationContext, p string) error {
		ref, err := resolveMetaInputRef(ctx, opctx, p)
		if err != nil {
			return err
		}
		if ref.RefType == types.RefTypeTag && ref.TagName == "" {
			return newMetaErr(
				"meta are set on a tag version, not on a floating tag: "+ref.RelativePath(),
				[]any{"ref", ref.RelativePath()},
			)
		}
		dbClient, err := db.NewClient(ctx, opctx, c.logger)
		if err != nil {
			return err
		}
		defer dbClient.Close()

		op := &operationMeta{Ref: ref, Set: set, Rm: rm}
		if err := transaction.Run(
			ctx,
			transaction.Request{
				Opctx:     opctx,
				DBClient:  dbClient,
				Presenter: presenter,
				Operation: op,
				Logger:    c.logger,
				Progress:  c.progress,
				Command:   command,
				User:      opctx.User,
				RepoPath:  opctx.RepoPath(),
				Timestamp: opctx.TimeStamp,
				Ref:       ref,
			},
		); err != nil {
			return err
		}
		out = &types.MetaResult{Ref: op.Ref.AbsolutePath(), Meta: op.visible.GetLive()}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func resolveMetaInputRef(ctx context.Context, opctx *opcontext.OperationContext, path string) (*types.Ref, error) {
	ref, err := workspace.ResolveRefFromPath(ctx, opctx, path)
	if err != nil {
		return nil, err
	}
	if ref.RefType == types.RefTypeTag && ref.Site == "" {
		ref.Site = opctx.Site()
	}
	return ref, nil
}

func checkMetaValues(values map[string]json.RawMessage) error {
	for k, v := range values {
		if k == "" {
			return newMetaErr("a meta key can't be empty", nil)
		}
		if !json.Valid(v) {
			return newMetaErr(fmt.Sprintf("meta %q is not JSON", k), []any{"key", k})
		}
	}
	return nil
}

func newMetaErr(message string, extra []any) error {
	return types.NewVitError(types.ErrMeta, []string{message}, extra)
}
