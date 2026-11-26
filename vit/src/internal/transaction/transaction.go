package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"

	"vit/internal/blob"
	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

func Run(ctx context.Context, r Request) error {
	if p, ok := r.Operation.(preparer); ok {
		if err := p.Prepare(ctx, r.Opctx, r.DBClient); err != nil {
			return err
		}
	}
	locks := r.Operation.Locks()
	tids := make([]TransactionID, 0, len(locks.Created)+len(locks.Edited))
	for _, ref := range locks.Created {
		tids = append(tids, newTransactionID(TransactionTreeChanged, types.NewRefEmpty(ref.RepoPath, ref.AssetPath)))
	}
	for _, ref := range locks.Edited {
		tids = append(tids, newTransactionID(locks.EditOp, ref))
	}
	if len(tids) == 0 {
		return nil
	}
	return run(ctx, r, tids)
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

// -- FILE LOCAL -------------------------------------------------------------

func run(
	ctx context.Context,
	r Request,
	tids []TransactionID,
) error {
	var attrEntry *types.HistoryEntry
	phases := newPhaseTimer()
	defer func() { r.Logger.Debug("transaction phases", append([]any{"command", r.Command}, phases.attrs...)...) }()
	err := withTransaction(ctx, tids, r.Command, r.User, r.Timestamp,
		func() error {
			phases.mark("scan_lock")
			// 0. Our tids are now staked: no conflicting transaction runs or can start. Any DB read
			//    taken before may be stale, so evict the read cache: Validate must re-parse the
			//    source of truth, not reuse an earlier parse.
			r.Opctx.JSONPool.DropReadCache()
			if r.DBClient != nil {
				r.DBClient.DropTreeCache()
			}

			// 1. run operation validate.
			if err := r.Operation.Validate(ctx, r.Opctx, r.DBClient); err != nil {
				return err
			}
			phases.mark("validate")
			return nil
		},
		func(ctx context.Context, tx *activeTransaction) error {
			// 2. Plan the blob object to copy (plan only, do nothing), then execute them
			//    (copy blobs, write content nodes + manifests).
			plan, err := r.Operation.PlanBlobUpdate(ctx, r.Opctx)
			if err != nil {
				return err
			}
			// skip the blob-update phase (and its progress bar) when there is
			// nothing to copy/write
			if !plan.IsEmpty() {
				if err := blob.UpdateBlob(ctx, r.Progress, plan); err != nil {
					return err
				}
			}
			phases.mark("blob")

			// 3. run the function responsible for updating the data, and write all of them on disk.
			//    Write lock on DB only hold here!
			if err := r.Operation.DBUpdate(ctx, r.Opctx, r.DBClient); err != nil {
				return err
			}
			phases.mark("db_update")
			if err := tx.ensureStillValid(); err != nil {
				return err
			}
			if attrEntry, err = recordAttrEntry(ctx, r, tids, tx.token); err != nil {
				return err
			}
			phases.mark("history_entry")
			flushErr := r.Opctx.JSONPool.FlushForWrite()
			if errors.Is(flushErr, fsutil.ErrLockLost) {
				return newErrTransactionLost(flushErr)
			}
			if flushErr != nil && !errors.Is(flushErr, fsutil.ErrConcurrentWrite) {
				return flushErr
			}
			if flushErr == nil {
				flushErr = tx.ensureStillValid()
			}
			r.Opctx.JSONPool.ReleaseWriteLocks()
			phases.mark("flush")

			// 4. Best effort finish: presentation, cache update.
			//    all of what is done here should be re-derivable using a vit gc (todo)
			r.Operation.Finish(ctx, r.Opctx, r.DBClient, r.Logger, r.Presenter)
			phases.mark("finish")

			if flushErr != nil {
				return newErrConcurrentWrite(flushErr)
			}
			return nil
		},
	)
	concurrent := isVitError(err, types.ErrConcurrentWrite)
	if attrEntry != nil {
		if err != nil && !concurrent {
			recordAborted(ctx, r, attrEntry)
		}
		return err
	}
	if err != nil && !concurrent {
		return err
	}

	// 5. Record the operation in the activity log — after a successful flush,
	//    outside the repo transaction lock, best-effort
	//    (attribute changes are recorded before the flush, by recordAttrEntry)
	phases.mark("release")
	recordHistory(context.WithoutCancel(ctx), r, tids, concurrent)
	phases.mark("history")
	return err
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

type preparer interface {
	Prepare(ctx context.Context, opctx *opcontext.OperationContext, dbClient *db.Client) error
}

// historyDescriber is optionally implemented by operations that want to add a
// command-specific summary to their activity-log entry.
type historyDescriber interface {
	HistorySummary() string
}

type historyAttrs interface {
	HistoryAttrs() (nodeID string, changes []types.AttrChange)
}

func recordHistory(ctx context.Context, r Request, tids []TransactionID, concurrent bool) {
	e := newHistoryEntry(r, tids)
	if concurrent {
		e.Details = strings.TrimSpace(e.Details + " (concurrent write detected)")
	}
	if err := history.Record(ctx, r.RepoPath, r.Opctx.Site(), e); err != nil {
		r.Logger.Warn("history: failed to record entry", "command", r.Command, "err", err)
	}
}

func recordAttrEntry(ctx context.Context, r Request, tids []TransactionID, token string) (*types.HistoryEntry, error) {
	a, ok := r.Operation.(historyAttrs)
	if !ok {
		return nil, nil
	}
	e := newHistoryEntry(r, tids)
	e.UID = fsutil.GenerateUID(8)
	e.NodeID, e.Attrs = a.HistoryAttrs()
	e.Tx = token
	if err := history.Record(ctx, r.RepoPath, r.Opctx.Site(), e); err != nil {
		return nil, newErrHistoryRecord(err)
	}
	return &e, nil
}

func recordAborted(ctx context.Context, r Request, e *types.HistoryEntry) {
	abort := types.HistoryEntry{Command: e.Command, User: e.User, Aborted: e.UID}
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

// withTransaction run a vit operation() within a transaction lock.
// Transactions is a layer added to prevent high level operation concurrency on a vit repo.
// (basic concurrency is handled through lockfiles in fsutil)
// This layer is "buiseness logic" awared and prevent conflicting operation such as:
//   - committing on a branch while someone else is already tagging it.
//   - moving an asset someone is currently committing on
//
// Vit (for now) has no queue system: either there is no conflicting operation going on
// Or it fails and user has to wait and retry.
//
// It works by declaring all the object that will be modified (using tids TransactionIDs),
// scanning for conflicting transactions and writing transaction files under a short scan-lock.
// The files are kept alive while validate() then operation() run, serving as defacto lockfile
// seen by the conflict scan of other transactions.
func withTransaction(
	ctx context.Context,
	tids []TransactionID,
	command types.VitCommand,
	user string,
	timestamp time.Time,
	validate func() error,
	operation func(ctx context.Context, tx *activeTransaction) error,
) error {
	repos := listRepoPathsFromTids(tids)
	token := fsutil.GenerateUID(8)

	// 0. Reap orphaned transaction files before taking any scan-lock: their owners stopped keeping them
	//    alive long ago, removing them needs no lock, and it keeps the locked window short.
	for _, repo := range repos {
		cleanOrphanedTransactions(fsutil.PathOS(repo, ".vit", "transaction"))
	}

	// 1. Lock every involved repo's transaction scan-lock, for a short time, so no
	//    new transaction is created in any of them while we scan for conflicts and
	//    stake our tids. They are acquired in a canonical (sorted) order so two
	//    multi-repo transactions can never deadlock, and held ONLY for the window
	//    below — never during operation().
	//    ! For that short window, each involved repo is read-only. This is the only
	//      place that happens.
	scanLocks, release, err := acquireScanLocks(ctx, repos)
	if err != nil {
		return err
	}

	var transactionFiles []string
	err = func() error {
		if cerr := scanFn(tids); cerr != nil {
			return cerr
		}

		for _, tid := range tids {
			f := fsutil.PathOS(tid.Ref.RepoPath, ".vit", "transaction", tid.fileName(token))
			if werr := writeTransactionFile(f, &transactionPayload{
				AssetPath: tid.Ref.AssetPath,
				Operation: tid.Operation,
				Command:   command,
				User:      user,
				Modified:  timestamp,
			}); werr != nil {
				return werr
			}
			transactionFiles = append(transactionFiles, f)
		}
		for _, lock := range scanLocks {
			if !fsutil.HoldsExclusiveLock(lock) {
				return newErrTransactionLost(fsutil.ErrLockLost)
			}
		}
		return nil
	}()

	// 2. Release every scan-lock: a repo is read-only only for the window above.
	release()
	if err != nil {
		for _, f := range transactionFiles { // roll back tids we managed to write
			_ = os.Remove(f)
		}
		return err
	}

	// 3. Keep transaction files alive while operating.
	opCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	done := make(chan struct{})
	go touchFilesLoop(opCtx, transactionFiles, done, cancel)

	tx := &activeTransaction{files: transactionFiles, stop: func() { close(done) }, token: token}
	defer tx.finish()

	// 4. Validate, outside the scan-lock: our tids are staked, so a conflicting transaction can no
	//    longer start, and none was running when we scanned. A failure removes our tids (finish).
	if err := validate(); err != nil {
		return err
	}

	// 5. Do the actual work.
	if err := operation(opCtx, tx); err != nil {
		if lost := transactionLostCause(opCtx); lost != nil && !isVitError(err, types.ErrConcurrentWrite) {
			return lost
		}
		return err
	}
	return nil
}

func listRepoPathsFromTids(tids []TransactionID) []string {
	seen := map[string]bool{}
	var repos []string
	for i := range tids {
		p := tids[i].Ref.RepoPath
		if !seen[p] {
			seen[p] = true
			repos = append(repos, p)
		}
	}
	sort.Strings(repos)
	return repos
}

var scanFn = scanForConflicts

func acquireScanLocks(ctx context.Context, repos []string) ([]string, func(), error) {
	var held []string
	release := func() {
		for _, lock := range held {
			fsutil.ReleaseExclusiveLock(lock)
		}
	}
	for _, repo := range repos {
		lock, err := fsutil.AcquireExclusiveLock(ctx, fsutil.PathOS(repo, ".vit", "transaction.lock"))
		if err != nil {
			release()
			return nil, nil, err
		}
		held = append(held, lock)
	}
	return held, release, nil
}

func writeTransactionFile(path string, payload *transactionPayload) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(fsutil.DirOS(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

type transactionPayload struct {
	AssetPath string               `json:"asset_path"`
	Operation TransactionOperation `json:"operation"`
	Command   types.VitCommand     `json:"command"`
	User      string               `json:"user"`
	Modified  time.Time            `json:"modified"`
}

func touchFilesLoop(
	ctx context.Context,
	files []string,
	done chan struct{},
	cancel context.CancelCauseFunc,
) {
	ticker := time.NewTicker(fsutil.KeepaliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			for _, f := range files {
				if err := fsutil.TouchNow(f); fsutil.IsNotExist(err) {
					cancel(newErrTransactionLost(err))
					return
				}
			}
		}
	}
}

func cleanOrphanedTransactions(transactionDir string) {
	entries, err := os.ReadDir(transactionDir)
	if err != nil {
		return
	}
	var now time.Time
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.IsZero() {
			now = fsutil.NowOn(transactionDir, info)
		}
		if now.Sub(info.ModTime()) <= fsutil.LockAcquireTimeout {
			continue
		}
		path := fsutil.PathOS(transactionDir, entry.Name())
		if stale, _ := fsutil.IsStaleAt(path, now, fsutil.LockAcquireTimeout); stale {
			_ = os.Remove(path)
		}
	}
}

type activeTransaction struct {
	files []string
	stop  func()
	token string
}

func (t *activeTransaction) ensureStillValid() error {
	for _, f := range t.files {
		if _, err := os.Stat(f); err != nil {
			return newErrTransactionLost(err)
		}
	}
	return nil
}

func (t *activeTransaction) finish() {
	if t.stop != nil {
		t.stop()
	}
	for _, f := range t.files {
		_ = os.Remove(f) // TODO(fsutil) atomic remove
	}
}

func transactionLostCause(ctx context.Context) error {
	if cause := context.Cause(ctx); isVitError(cause, types.ErrTransactionLost) {
		return cause
	}
	return nil
}

func isVitError(err error, name string) bool {
	var verr *types.VitError
	return errors.As(err, &verr) && verr.Name == name
}

func newErrTransactionLost(err error) error {
	return types.NewVitError(
		types.ErrTransactionLost,
		[]string{
			"transaction lost: another process took it over after this one stalled",
			"nothing was recorded, retry the command",
		},
		[]any{"err", err.Error()},
	)
}

func newErrHistoryRecord(err error) error {
	return types.NewVitError(
		types.ErrHistoryInternal,
		[]string{"could not record the change in the activity log, nothing was changed"},
		[]any{"err", err.Error()},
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
