package transaction

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"os"
	"time"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// beginTransaction opens a transaction on tids: the layer that keeps two conflicting vit operations
// from running together on a repo, such as a commit on a branch while someone tags it, or a move of an
// asset someone commits on. (The plain concurrency of files is handled by the locks of fsutil.)
//
// There is no queue: a conflicting operation fails and its user retries later.
//
// A transaction writes one file per object it changes (its tids), then scans for conflicting files
// and backs off on any: of two conflicting transactions, the one that scans last sees the other's
// files, so they cannot both go on. The files are kept alive until close, the lockfiles every conflict
// scan sees. A file found missing means another process took the transaction over after this one
// stalled: the transaction context is then cancelled with ErrTransactionLost.
func beginTransaction(ctx context.Context, tids []TransactionID, payload transactionPayload) (*activeTransaction, error) {
	token := fsutil.GenerateUID(8)

	// No lock: on a conflict, back off; when the other one turns out to have backed off too (a start
	// racing ours), try again.
	files, started, err := tryTransaction(ctx, tids, token, &payload)
	if err != nil {
		return nil, err
	}

	txCtx, cancel := context.WithCancelCause(ctx)
	done := make(chan struct{})
	go touchFilesLoop(txCtx, files, done, cancel)
	return &activeTransaction{
		ctx:     txCtx,
		cancel:  cancel,
		files:   files,
		started: started,
		stop:    func() { close(done) },
	}, nil
}

type activeTransaction struct {
	ctx    context.Context // cancelled with ErrTransactionLost when another process took the transaction over
	cancel context.CancelCauseFunc
	files  []string
	// started is the time the server gave our first transaction file, read right after writing it.
	started time.Time
	stop    func()
	closed  bool
}

// serverNow is the time the server gave our first transaction file when we wrote it.
func (t *activeTransaction) serverNow() time.Time {
	return t.started
}

func (t *activeTransaction) ensureStillValid() error {
	for _, f := range t.files {
		if _, err := os.Stat(f); err != nil {
			return newErrTransactionLost(err)
		}
	}
	return nil
}

// lostOr returns err, unless the transaction was lost meanwhile: the operation then failed because of
// that. A concurrent write reports the loss itself, after the data was written.
func (t *activeTransaction) lostOr(err error) error {
	if err == nil {
		return nil
	}
	if isVitError(err, types.ErrConcurrentWrite) {
		return err
	}
	if cause := context.Cause(t.ctx); isVitError(cause, types.ErrTransactionLost) {
		return cause
	}
	return err
}

// close stops keeping the transaction files alive and removes them: conflicting operations may
// start again. Closing twice does nothing.
func (t *activeTransaction) close() {
	if t.closed {
		return
	}
	t.closed = true
	t.stop()
	for _, f := range t.files {
		_ = os.Remove(f) // TODO(fsutil) atomic remove
	}
	t.cancel(nil)
}

type transactionPayload struct {
	AssetPath string               `json:"asset_path"`
	Operation TransactionOperation `json:"operation"`
	Command   types.VitCommand     `json:"command"`
	User      string               `json:"user"`
	Modified  time.Time            `json:"modified"`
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

// -- FILE LOCAL -------------------------------------------------------------

const (
	maxStartAttempts = 3
	minStartBackoff  = 20 * time.Millisecond
	maxStartBackoff  = 100 * time.Millisecond
)

var scanFn = scanForConflicts

// tryTransaction writes the transaction files of tids, then looks for conflicting transactions. On a
// conflict it removes its files and tries again a little later, while the conflicting transaction may
// itself be backing off from a start racing ours. It returns the files once written without conflict.
func tryTransaction(ctx context.Context, tids []TransactionID, token string, payload *transactionPayload) ([]string, time.Time, error) {
	for attempt := 1; ; attempt++ {
		files, started, err := writeTransactionFiles(tids, token, payload)
		if err == nil {
			err = scanFn(tids, token)
		}
		if err == nil {
			return files, started, nil
		}
		for _, f := range files {
			_ = os.Remove(f)
		}
		if !isVitError(err, types.ErrTransactionConflict) || attempt == maxStartAttempts {
			return nil, time.Time{}, err
		}
		wait := minStartBackoff + rand.N(maxStartBackoff-minStartBackoff)
		select {
		case <-ctx.Done():
			return nil, time.Time{}, err
		case <-time.After(wait):
		}
		if still := scanFn(tids, token); still != nil {
			return nil, time.Time{}, still
		}
	}
}

// writeTransactionFiles writes one transaction file per tid, in the directory of its shard, and returns
// the time the server gave the first one, read right after writing it: it dates the operation and keeps
// the offset of the server clock for this process. Read later, after the scan and its waits, it would
// make the server clock look behind by as long.
func writeTransactionFiles(tids []TransactionID, token string, payload *transactionPayload) ([]string, time.Time, error) {
	var files []string
	var started time.Time
	for _, tid := range tids {
		f := fsutil.PathOS(shardDir(tid.Ref.RepoPath, types.TransactionShardPrefix(tid.Ref.AssetPath)), tid.fileName(token))
		p := *payload
		p.AssetPath, p.Operation = tid.Ref.AssetPath, tid.Operation
		if err := writeTransactionFile(f, &p); err != nil {
			return files, started, err
		}
		isFirst := len(files) == 0
		if isFirst {
			started = serverTimeOfWritten(f)
		}
		files = append(files, f)
	}
	return files, started, nil
}

// serverTimeOfWritten is the time the server gave a file just written.
func serverTimeOfWritten(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Now()
	}
	return fsutil.ServerTimeOf(info)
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
