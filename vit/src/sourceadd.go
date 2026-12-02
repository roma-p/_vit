package vit

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/transaction"
	"vit/internal/types"
	"vit/internal/workspace"
)

func (c *Client) SourceAdd(
	ctx context.Context,
	pathObjectConsumer, pathObjectProvider, sourceName string,
) (*types.StringResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, types.NewCancelledError(err)
	}

	sourceName = fsutil.PathInternal(sourceName)
	if err := validateDependencyName(sourceName); err != nil {
		return nil, err
	}
	pathObjectProvider, err := resolveUserPath(pathObjectProvider)
	if err != nil {
		return nil, err
	}

	c.logger.Info(
		"SourceAdd",
		"provider", pathObjectProvider,
		"consumer", pathObjectConsumer,
		"sourceName", sourceName,
	)

	presenter, err := workspace.ResolvePresenter(ctx, c.logger)
	if err != nil {
		return nil, err
	}

	var aliasPath string
	err = opcontext.WithOperationContext(
		ctx,
		pathObjectConsumer,
		func(opctx *opcontext.OperationContext, pathObjectConsumer string) error {
			refConsumer, err := workspace.ResolveRefFromPath(ctx, opctx, pathObjectConsumer)
			if err != nil {
				return err
			}
			if err := refConsumer.CheckTypeOfRef(types.RefTypeBranch); err != nil {
				return err
			}

			refSource, err := workspace.ResolveRefFromPath(ctx, opctx, pathObjectProvider)
			if err != nil {
				return err
			}

			dbClient, err := db.NewClient(ctx, opctx, c.logger)
			if err != nil {
				return err
			}
			defer dbClient.Close()

			op := &operationSourceAdd{
				RefWithNewDep:    refConsumer,
				RefDepSpec:       refSource,
				NewDepedencyName: sourceName,
			}

			if err := transaction.Run(
				ctx,
				transaction.Request{
					Opctx:     opctx,
					DBClient:  dbClient,
					Presenter: presenter,
					Operation: op,
					Logger:    c.logger,
					Progress:  c.progress,
					Command:   types.CommandSourceAdd,
					User:      opctx.User,
					RepoPath:  opctx.RepoPath(),
					Timestamp: opctx.TimeStamp,
				},
			); err != nil {
				return err
			}

			registerCrossRepo(ctx, c.logger, refConsumer, refSource)
			rel, ok, err := workspace.ResolveWorkspacePathFromRef(refConsumer.RepoPath, refConsumer)
			if err != nil {
				return err
			}
			if ok {
				aliasPath = fsutil.PathOS(refConsumer.RepoPath, rel, sourceName)
			}
			return nil
		},
	)
	if err != nil {
		return nil, err
	}

	return &types.StringResult{String: aliasPath}, nil
}

type operationSourceAdd struct {
	// input given at init
	RefWithNewDep    *types.Ref
	RefDepSpec       *types.Ref
	NewDepedencyName string

	// filled at Prepare
	checked []checkedSource

	// filled at validate
	RefDepResolved *types.Ref
	DepCommitID    string
}

func (o *operationSourceAdd) Locks() transaction.Locks {
	return transaction.Locks{Edited: []*types.Ref{o.RefWithNewDep}, EditOp: transaction.TransactionBranch}
}

func (o *operationSourceAdd) Prepare(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	if err := o.Validate(ctx, opctx, dbClient); err != nil {
		return err
	}
	o.checked = []checkedSource{{*o.RefDepResolved, o.DepCommitID}}
	return nil
}

func (o *operationSourceAdd) Validate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	// TODO: resolve graph and "collapse it" to check for cross asset source name clash.
	// 1. checking ref with new dep.
	assetJSON, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.RefWithNewDep, false)
	if err != nil {
		return err
	}
	asset := assetJSON.Data

	c, err := db.GetBranchCommit(asset, o.RefWithNewDep.BranchName)
	if err != nil {
		return err
	}

	if err := db.CheckDependencyNameAvailable(o.RefWithNewDep, c, o.NewDepedencyName); err != nil {
		return err
	}

	// 2. checking target ref
	assetJSON, err = dbClient.GetJSONAssetFromRef(ctx, opctx, o.RefDepSpec, false)
	if err != nil {
		return err
	}
	asset = assetJSON.Data

	o.RefDepResolved, o.DepCommitID, err = db.ResolveCommitForDependency(asset, o.RefDepSpec)
	if err != nil {
		return err
	}

	return checkNoCycle(ctx, opctx, dbClient, o.RefWithNewDep, o.RefDepResolved, o.DepCommitID, o.checked)
}

func (o *operationSourceAdd) PlanBlobUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	return &types.BlobUpdatePlan{}, nil
}

func (o *operationSourceAdd) DBUpdate(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
) error {
	assetJSON, err := dbClient.GetJSONAssetFromRef(ctx, opctx, o.RefWithNewDep, true)
	if err != nil {
		return err
	}

	return db.AddSource(db.AddSourceRequest{
		Asset:       assetJSON.Data,
		BranchName:  o.RefWithNewDep.BranchName,
		SourceName:  o.NewDepedencyName,
		RefSpec:     o.RefDepSpec,
		RefResolved: o.RefDepResolved,
		CommitID:    o.DepCommitID,
	})
}

// HistorySummary: "<name> ← <requested spec> (→ <resolved product>)".
func (o *operationSourceAdd) HistorySummary() string {
	return fmt.Sprintf("%s ← %s (→ %s)",
		o.NewDepedencyName,
		o.RefDepSpec.RelativePath(),
		o.RefDepResolved.RelativePath(),
	)
}

func (o *operationSourceAdd) Finish(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	logger *slog.Logger,
	p workspace.Presenter,
) {
	g, err := db.UpdateDepGraphForDependency(
		ctx,
		opctx,
		dbClient,
		db.UpdateDepGraphForDependencyRequest{
			Dependent: o.RefWithNewDep,
			Target:    o.RefDepResolved,
			Spec:      o.RefDepSpec,
			Name:      o.NewDepedencyName,
			Type:      types.AssetDependencySource,
			Commit:    o.DepCommitID,
		},
	)
	if err != nil {
		logger.Log(ctx, slog.LevelError, "source add: dep graph update failed", "err", err)
		return
	}

	if err := workspace.PresentSources(ctx, g, o.RefWithNewDep, p); err != nil {
		logger.Log(ctx, slog.LevelError, "source add: present sources failed", "err", err)
	}
}

func validateDependencyName(name string) error {
	if name == "" || name == "." ||
		strings.HasPrefix(name, "/") ||
		strings.HasPrefix(name, "..") {
		return types.NewVitError(
			types.ErrInvalidInut,
			[]string{fmt.Sprintf("invalid dependency name, must be a relative path: %q",
				name)},
			nil,
		)
	}
	return nil
}

type checkedSource struct {
	target types.Ref
	commit string
}

func checkNoCycle(
	ctx context.Context,
	opctx *opcontext.OperationContext,
	dbClient *db.Client,
	consumer, target *types.Ref,
	commit string,
	checked []checkedSource,
) error {
	for _, c := range checked {
		if c.target == *target && c.commit == commit {
			return nil
		}
	}
	return db.CheckSourceAddNoCycle(ctx, opctx, dbClient, consumer, target)
}
