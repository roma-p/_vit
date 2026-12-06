package transaction

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Run runs an operation within its transaction: prepare, open the transaction on the objects the
// operation changes, validate, execute, close the transaction, then record the activity log.
func Run(ctx context.Context, r Request) error {
	if err := r.Operation.Prepare(ctx, r.Opctx, r.DBClient); err != nil {
		return err
	}
	tids := transactionIDsOf(r.Operation.Locks())
	if len(tids) == 0 {
		return nil
	}

	phases := newPhaseTimer()
	defer phases.log(r)

	tx, err := beginTransaction(ctx, tids, transactionPayload{Command: r.Command, User: r.User, Modified: r.Timestamp})
	if err != nil {
		return err
	}
	defer tx.close()

	if err := startAndValidate(ctx, &r, tx.serverNow(), phases); err != nil {
		return err
	}
	attrEntry, err := executeTransaction(tx.ctx, r, tids, tx, phases)
	err = tx.lostOr(err)
	tx.close()

	return recordHistoryAfter(ctx, r, tids, attrEntry, err, phases)
}

type Request struct {
	Opctx     *opcontext.OperationContext
	DBClient  *db.Client
	Presenter workspace.Presenter
	Operation Operation
	Logger    *slog.Logger
	Progress  types.ProgressWriter

	Command   types.VitCommand
	User      string
	RepoPath  string
	Timestamp time.Time

	Ref     *types.Ref
	Message string
}

// isVitError tells whether err is a vit error of that name.
func isVitError(err error, name string) bool {
	var verr *types.VitError
	return errors.As(err, &verr) && verr.Name == name
}

// -- FILE LOCAL -------------------------------------------------------------

func transactionIDsOf(locks Locks) []TransactionID {
	tids := make([]TransactionID, 0, len(locks.Created)+len(locks.Edited))
	for _, ref := range locks.Created {
		tids = append(tids, newTransactionID(TransactionTreeChanged, types.NewRefEmpty(ref.RepoPath, ref.AssetPath)))
	}
	for _, ref := range locks.Edited {
		tids = append(tids, newTransactionID(locks.EditOp, ref))
	}
	return tids
}

// startAndValidate runs once the transaction files are written: no conflicting transaction runs or can
// start. The operation is dated by the server clock, so every workstation dates the same way, and
// reads taken before them may be stale: Validate re-reads the source of truth.
func startAndValidate(ctx context.Context, r *Request, now time.Time, phases *phaseTimer) error {
	phases.mark("start")
	r.Timestamp, r.Opctx.TimeStamp = now, now
	r.Opctx.JSONPool.DropReadCache()
	if r.DBClient != nil {
		r.DBClient.DropTreeCache()
	}

	if err := r.Operation.Validate(ctx, r.Opctx, r.DBClient); err != nil {
		return err
	}
	phases.mark("validate")
	return nil
}

// executeTransaction runs a validated operation: the heavy blob update, then the database update and its flush,
// then the best-effort finish. The write locks of the database are held from DBUpdate to the flush
// only.
func executeTransaction(
	ctx context.Context,
	r Request,
	tids []TransactionID,
	tx *activeTransaction,
	phases *phaseTimer,
) (*types.HistoryEntry, error) {
	if err := updateBlob(ctx, r); err != nil {
		return nil, err
	}
	phases.mark("blob")

	if err := r.Operation.DBUpdate(ctx, r.Opctx, r.DBClient); err != nil {
		return nil, err
	}
	phases.mark("db_update")
	if err := tx.ensureStillValid(); err != nil {
		return nil, err
	}
	attrEntry, err := recordAttrEntry(ctx, r, tids, tx.token)
	if err != nil {
		return nil, err
	}
	phases.mark("history_entry")
	concurrent, err := flush(r, tx)
	if err != nil {
		return attrEntry, err
	}
	phases.mark("flush")

	r.Operation.Finish(ctx, r.Opctx, r.DBClient, r.Logger, r.Presenter)
	phases.mark("finish")
	return attrEntry, concurrent
}

// updateBlob executes the blob plan of the operation, skipped (with its progress bar) when there is
// nothing to copy or write.
func updateBlob(ctx context.Context, r Request) error {
	plan, err := r.Operation.PlanBlobUpdate(ctx, r.Opctx)
	if err != nil {
		return err
	}
	if plan.IsEmpty() {
		return nil
	}
	return blob.UpdateBlob(ctx, r.Progress, plan)
}

// flush writes the pool and releases its write locks. A lock lost before the write fails the
// operation, nothing written. A lock or the transaction lost during the write leaves the data
// written: it is returned as a concurrent write, reported once the operation finished.
func flush(r Request, tx *activeTransaction) (concurrentErr error, err error) {
	flushErr := r.Opctx.JSONPool.FlushForWrite()
	switch {
	case errors.Is(flushErr, fsutil.ErrLockLost):
		return nil, newErrTransactionLost(flushErr)
	case errors.Is(flushErr, fsutil.ErrConcurrentWrite):
		r.Opctx.JSONPool.ReleaseWriteLocks()
		return newErrConcurrentWrite(flushErr), nil
	case flushErr != nil:
		return nil, flushErr
	}

	lostErr := tx.ensureStillValid()
	r.Opctx.JSONPool.ReleaseWriteLocks()
	if lostErr != nil {
		return newErrConcurrentWrite(lostErr), nil
	}
	return nil, nil
}

type phaseTimer struct {
	last  time.Time
	attrs []any
}

func newPhaseTimer() *phaseTimer { return &phaseTimer{last: time.Now()} }

func (p *phaseTimer) mark(phase string) {
	now := time.Now()
	p.attrs = append(p.attrs, phase+"_ms", float64(now.Sub(p.last).Microseconds())/1000)
	p.last = now
}

func (p *phaseTimer) log(r Request) {
	r.Logger.Debug("transaction phases", append([]any{"command", r.Command}, p.attrs...)...)
}

func newErrConcurrentWrite(err error) error {
	return types.NewVitError(
		types.ErrConcurrentWrite,
		[]string{
			"the change was recorded, but another process took over this transaction during the write",
			"it may have overwritten a change made at the same time: check `vit log` for this asset",
		},
		[]any{"err", err.Error()},
	)
}
