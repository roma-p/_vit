package transaction

import (
	"context"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// recordHistoryAfter records the activity log once the transaction ended, outside its locks: the abort
// of an attribute entry recorded before a write that failed, else the entry of an operation that
// wrote, best effort. It returns err.
func recordHistoryAfter(
	ctx context.Context,
	r Request,
	tids []TransactionID,
	attrEntry *types.HistoryEntry,
	err error,
	phases *phaseTimer,
) error {
	concurrent := isVitError(err, types.ErrConcurrentWrite)
	failed := err != nil && !concurrent
	if attrEntry != nil {
		if failed {
			recordAborted(ctx, r, attrEntry)
		}
		return err
	}
	if failed {
		return err
	}

	phases.mark("release")
	recordHistory(context.WithoutCancel(ctx), r, tids, concurrent)
	phases.mark("history")
	return err
}

// recordAttrEntry records, before the flush, the entry of an attribute change with the token of its
// transaction: a write that then fails gets an abort entry after it.
func recordAttrEntry(ctx context.Context, r Request, tids []TransactionID, token string) (*types.HistoryEntry, error) {
	a, ok := r.Operation.(historyAttrs)
	if !ok {
		return nil, nil
	}
	nodeID, changes := a.HistoryAttrs()
	if len(changes) == 0 {
		return nil, nil
	}
	e := newHistoryEntry(r, tids)
	e.UID = fsutil.GenerateUID(8)
	e.NodeID, e.Attrs = nodeID, changes
	e.Tx = token
	if err := history.Record(ctx, r.RepoPath, r.Opctx.Site(), e); err != nil {
		return nil, newErrHistoryRecord(err)
	}
	return &e, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func recordHistory(ctx context.Context, r Request, tids []TransactionID, concurrent bool) {
	e := newHistoryEntry(r, tids)
	if concurrent {
		e.Details = strings.TrimSpace(e.Details + " (concurrent write detected)")
	}
	if err := history.Record(ctx, r.RepoPath, r.Opctx.Site(), e); err != nil {
		r.Logger.Warn("history: failed to record entry", "command", r.Command, "err", err)
	}
}

func recordAborted(ctx context.Context, r Request, e *types.HistoryEntry) {
	abort := types.HistoryEntry{Command: e.Command, AssetPath: e.AssetPath, User: e.User, Aborted: e.UID}
	if err := history.Record(context.WithoutCancel(ctx), r.RepoPath, r.Opctx.Site(), abort); err != nil {
		r.Logger.Warn("history: failed to record an aborted entry", "command", r.Command, "err", err)
	}
}

func newHistoryEntry(r Request, tids []TransactionID) types.HistoryEntry {
	subject := r.Ref
	if subject == nil && len(tids) > 0 {
		subject = tids[0].Ref
	}
	e := types.HistoryEntry{
		Command:   r.Command,
		Message:   r.Message,
		User:      r.User,
		Timestamp: r.Timestamp,
	}
	if subject != nil {
		e.Ref = subject
		e.AssetPath = subject.AssetPath
	}
	if d, ok := r.Operation.(historyDescriber); ok {
		e.Details = d.HistorySummary()
	}
	return e
}

func newErrHistoryRecord(err error) error {
	return types.NewVitError(
		types.ErrHistoryInternal,
		[]string{"could not record the change in the activity log, nothing was changed"},
		[]any{"err", err.Error()},
	)
}
