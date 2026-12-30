package transaction

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vit/internal/blob"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// Run runs the operations of a request, in their order, within one transaction, step by step below:
// all or nothing, each one seeing what the ones before it changed.
func Run(ctx context.Context, r Request) error {
	if len(r.Operations) == 0 {
		return newErrNoOperation()
	}
	// 1. Prepare, before any transaction: read only, each gathers what its Locks needs to declare.
	for _, op := range r.Operations {
		if err := op.Prepare(ctx, r.Opctx); err != nil {
			return err
		}
	}

	// 2. Open the transaction on the objects the operations declare they change, factored: one
	//    transaction file per object, refused while a conflicting operation runs. Operations declaring
	//    nothing run no transaction.
	var declared []TransactionID
	for _, op := range r.Operations {
		declared = append(declared, transactionIDsOf(op.Locks())...)
	}
	tids := mergeTIDs(declared)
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

	// 3. Start: no conflicting operation can run anymore; the operations are dated by the server clock,
	//    so every workstation dates the same way, and reads taken before may be stale: Validate re-reads.
	phases.mark("start")
	r.Opctx.StartTransaction(tx.serverNow())

	// 4 to 8. Execute: each operation validated, its blobs copied, the database updated; then the
	//    intents, the write, the presentations (executeTransaction). A transaction another process took
	//    over meanwhile makes the operations fail as lost.
	intents, err := executeTransaction(tx.ctx, r, tx, phases)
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

// operation is the first operation of a request: its command names the transaction.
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

// executeTransaction runs the operations within their transaction (steps 4 to 8 of Run).
func executeTransaction(ctx context.Context, r Request, tx *activeTransaction, phases *phaseTimer) ([]intent, error) {
	// 4. For each operation, in order: Validate, read only, re-reading the source of truth and what the
	//    operations before it changed in the pool; the blob update, the heavy copy, minutes maybe, with
	//    no lock on the database; the database update, in memory: the files it changes are locked,
	//    nothing is written yet. The files each changes first are its own, for its intent.
	changes := make([]map[string][]types.StoreChange, len(r.Operations))
	seen := map[types.StoreChange]bool{}
	for i, op := range r.Operations {
		if err := op.Validate(ctx, r.Opctx); err != nil {
			return nil, err
		}
		phases.mark("validate")
		if err := updateBlob(ctx, r, op); err != nil {
			return nil, err
		}
		phases.mark("blob")
		if err := op.DBUpdate(ctx, r.Opctx); err != nil {
			return nil, err
		}
		phases.mark("db_update")
		var err error
		if changes[i], err = newChangesByRepo(r.Opctx.JSONPool, seen); err != nil {
			return nil, err
		}
	}
	if err := tx.ensureStillValid(); err != nil {
		return nil, err
	}

	// 5. Intents: before anything is written, one intent per operation and per repo its changes are in.
	//    If one cannot be recorded, the operations fail and nothing is written.
	intents, err := recordIntents(ctx, r, changes)
	if err != nil {
		return intents, err
	}
	phases.mark("intent")

	// 6. Write: the database changes on disk, once for all the operations, then its locks are released.
	concurrent, err := flush(r, tx)
	if err != nil {
		return intents, err
	}
	phases.mark("flush")

	// 7. Finish: the presentations in the workspace, in order, best effort: what fails here fails no
	//    operation.
	for _, op := range r.Operations {
		op.Finish(ctx, r.Opctx, r.Logger, r.Presenter)
	}
	phases.mark("finish")
	return intents, concurrent
}

// updateBlob executes the blob plan of an operation, skipped (with its progress bar) when there is
// nothing to copy or write.
func updateBlob(ctx context.Context, r Request, op Operation) error {
	plan, err := op.PlanBlobUpdate(ctx, r.Opctx)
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

// mark ends a phase: its time is added to the phase's, a phase of several operations summed.
func (p *phaseTimer) mark(phase string) {
	now := time.Now()
	ms := float64(now.Sub(p.last).Microseconds()) / 1000
	p.last = now
	key := phase + "_ms"
	for i := 0; i < len(p.attrs); i += 2 {
		if p.attrs[i] == key {
			p.attrs[i+1] = p.attrs[i+1].(float64) + ms
			return
		}
	}
	p.attrs = append(p.attrs, key, ms)
}

func (p *phaseTimer) log(r Request) {
	r.Logger.Debug("transaction phases", append([]any{"command", r.operation().Command()}, p.attrs...)...)
}

func newErrNoOperation() error {
	return types.NewInternalVitError(types.ErrTransactionFailed, nil, []string{"a transaction runs at least one operation"}, nil)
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
