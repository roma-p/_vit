package transaction

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"vit/internal/blob"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Run runs an operation within its transaction, step by step below.
func Run(ctx context.Context, r Request) error {
	if len(r.Operations) != 1 {
		return newErrPlanNotRun(len(r.Operations))
	}
	// 1. Prepare, before any transaction: read only, it gathers what Locks needs to declare.
	if err := r.operation().Prepare(ctx, r.Opctx); err != nil {
		return err
	}

	// 2. Open the transaction on the objects the operation declares it changes: one transaction file
	//    per object, refused while a conflicting operation runs. An operation declaring nothing runs
	//    no transaction.
	tids := transactionIDsOf(r.operation().Locks())
	if len(tids) == 0 {
		return nil
	}
	phases := newPhaseTimer()
	defer phases.log(r)
	tx, err := beginTransaction(ctx, tids, transactionPayload{Command: r.operation().Command(), User: r.Opctx.User, Modified: r.Opctx.TimeStamp})
	if err != nil {
		return err
	}
	defer tx.close()

	// 3. Validate, read only: no conflicting operation can run anymore; the operation is dated by the
	//    server clock.
	if err := startAndValidate(ctx, &r, tx.serverNow(), phases); err != nil {
		return err
	}

	// 4 to 8. Execute: blob copy, database update, intents, write, presentation (executeTransaction).
	//    A transaction another process took over meanwhile makes the operation fail as lost.
	intents, err := executeTransaction(tx.ctx, r, tids, tx, phases)
	err = tx.lostOr(err)

	// 9. Close the transaction: its files are removed, conflicting operations may start again.
	tx.close()

	// 10. Record the outcome of each intent, done or aborted, outside the transaction, best effort.
	phases.mark("release")
	recordOutcomes(ctx, r, intents, err)
	phases.mark("outcome")
	return err
}

// Request is a transaction to run: its operations, in their order (a plan), and what they run with.
type Request struct {
	Opctx      *opcontext.OperationContext
	Presenter  workspace.Presenter
	Operations []Operation
	Logger     *slog.Logger
	Progress   types.ProgressWriter

	// OnWritten, when set, is told each intent the transaction wrote, once its outcome is recorded: one
	// per repo it changed.
	OnWritten func(repoPath string, intent types.HistoryEntry)
}

// operation is the one operation of a request.
func (r Request) operation() Operation { return r.Operations[0] }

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
	r.Opctx.StartTransaction(now)

	if err := r.operation().Validate(ctx, r.Opctx); err != nil {
		return err
	}
	phases.mark("validate")
	return nil
}

// executeTransaction runs a validated operation within its transaction (steps 4 to 8 of Run).
func executeTransaction(
	ctx context.Context,
	r Request,
	tids []TransactionID,
	tx *activeTransaction,
	phases *phaseTimer,
) ([]intent, error) {
	// 4. Blob update: the heavy copy, minutes maybe, with no lock on the database.
	if err := updateBlob(ctx, r); err != nil {
		return nil, err
	}
	phases.mark("blob")

	// 5. Database update, in memory: the files it changes are locked, nothing is written yet.
	if err := r.operation().DBUpdate(ctx, r.Opctx); err != nil {
		return nil, err
	}
	phases.mark("db_update")
	if err := tx.ensureStillValid(); err != nil {
		return nil, err
	}

	// 6. Intents: before anything is written, one intent per repo the write changes. If one cannot be
	//    recorded, the operation fails and nothing is written.
	intents, err := recordIntents(ctx, r, tids)
	if err != nil {
		return intents, err
	}
	phases.mark("intent")

	// 7. Write: the database changes on disk, then its locks are released.
	concurrent, err := flush(r, tx)
	if err != nil {
		return intents, err
	}
	phases.mark("flush")

	// 8. Finish: the presentation in the workspace, best effort: what fails here fails no operation.
	r.operation().Finish(ctx, r.Opctx, r.Logger, r.Presenter)
	phases.mark("finish")
	return intents, concurrent
}

// updateBlob executes the blob plan of the operation, skipped (with its progress bar) when there is
// nothing to copy or write.
func updateBlob(ctx context.Context, r Request) error {
	plan, err := r.operation().PlanBlobUpdate(ctx, r.Opctx)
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
	r.Logger.Debug("transaction phases", append([]any{"command", r.operation().Command()}, p.attrs...)...)
}

func newErrPlanNotRun(n int) error {
	return types.NewInternalVitError(
		types.ErrTransactionFailed,
		nil,
		[]string{"a transaction runs one operation for now, not " + strconv.Itoa(n)},
		[]any{"operations", n},
	)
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
