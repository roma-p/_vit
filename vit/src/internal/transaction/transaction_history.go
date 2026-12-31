package transaction

import (
	"context"
	"maps"
	"slices"

	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/types"
)

// intent is an entry recorded in a repo before the flush changes it: readers re-read its changes.
type intent struct {
	repoPath string
	site     string
	entry    types.HistoryEntry
}

// recordIntents records, before the flush, one intent per operation, in order, in each repo its changes
// are in, listing them (changes[i], the operation i's); an operation whose files an operation before it
// changed first still gets its intent, in its repo, listing nothing: the log keeps every operation (a
// transaction changing nothing records nothing). It blocks: an intent that cannot be recorded fails the
// operations before any write.
func recordIntents(ctx context.Context, r Request, changes []map[string][]types.StoreChange) ([]intent, error) {
	var recorded []intent
	hasChangedBefore := false
	for i, op := range r.Operations {
		tids := transactionIDsOf(op.Effects())
		isListedBefore := len(changes[i]) == 0 && hasChangedBefore
		hasChangedBefore = hasChangedBefore || len(changes[i]) > 0
		if isListedBefore {
			changes[i] = map[string][]types.StoreChange{r.Opctx.RepoPath(): nil}
		}
		for _, repoPath := range slices.Sorted(maps.Keys(changes[i])) {
			in, err := newIntent(r, op, tids, repoPath, changes[i][repoPath])
			if err != nil {
				return recorded, err
			}
			if err := history.Record(ctx, in.repoPath, in.site, in.entry); err != nil {
				return recorded, newErrHistoryRecord(err)
			}
			recorded = append(recorded, in)
		}
	}
	return recorded, nil
}

// recordOutcomes follows each intent with its outcome, once the transaction is closed and outside its
// locks: done when the flush wrote, even over a concurrent write, aborted otherwise. It is best effort:
// a missing outcome only makes readers wait for its intent to age.
func recordOutcomes(ctx context.Context, r Request, intents []intent, err error) {
	concurrent := isVitError(err, types.ErrConcurrentWrite)
	written := err == nil || concurrent
	for _, in := range intents {
		outcome := types.HistoryEntry{Command: in.entry.Command, AssetPath: in.entry.AssetPath, User: in.entry.User}
		switch {
		case concurrent:
			outcome.Done = in.entry.UID
			outcome.Details = "concurrent write detected"
		case written:
			outcome.Done = in.entry.UID
		default:
			outcome.Aborted = in.entry.UID
		}
		if err := history.Record(context.WithoutCancel(ctx), in.repoPath, in.site, outcome); err != nil {
			r.Logger.Warn("history: failed to record an outcome", "command", in.entry.Command, "repo", in.repoPath, "err", err)
		}
		if written && r.OnWritten != nil {
			r.OnWritten(in.repoPath, in.entry)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

// changesByRepo turns the files the flush is about to write into the store objects they hold, repo by
// repo, but those already seen: an operation's are the files it changed first. A file outside a store
// cannot be recorded: the operations fail before any write.
func newChangesByRepo(pool *fsutil.JSONHandlerPool, seen map[types.StoreChange]bool) (map[string][]types.StoreChange, error) {
	files, err := pool.ChangedFiles()
	if err != nil {
		return nil, newErrHistoryRecord(err)
	}
	byRepo := map[string][]types.StoreChange{}
	for _, file := range files {
		obj, ok := fsutil.StoreObjectOf(file)
		if !ok {
			return nil, newErrUntracedWrite(file)
		}
		change := types.StoreChange{Kind: obj.Kind, ID: obj.ID}
		if seen[change] {
			continue
		}
		seen[change] = true
		byRepo[obj.RepoPath] = append(byRepo[obj.RepoPath], change)
	}
	return byRepo, nil
}

func newIntent(r Request, op Operation, tids []TransactionID, repoPath string, changes []types.StoreChange) (intent, error) {
	h := op.History()
	e := newHistoryEntry(r, op, h, tids)
	e.UID = fsutil.GenerateUID(8)
	e.Changes = changes

	isSubjectRepo := fsutil.PathOS(repoPath) == fsutil.PathOS(r.Opctx.RepoPath())
	if isSubjectRepo {
		if len(h.Attrs) > 0 {
			e.NodeID, e.Attrs = h.NodeID, h.Attrs
		}
		return intent{repoPath: repoPath, site: r.Opctx.Site(), entry: e}, nil
	}

	e.AssetPath = assetPathIn(tids, repoPath)
	uid, err := r.Opctx.ResolveRepoUIDFromPath(repoPath)
	if err != nil {
		return intent{}, newErrHistoryRecord(err)
	}
	site := r.Opctx.RepoRefFor(uid).Site
	return intent{repoPath: repoPath, site: site, entry: e}, nil
}

// assetPathIn is the asset path of the first transaction id in repoPath: it picks the history stream of
// an intent recorded in a repo other than the subject's.
func assetPathIn(tids []TransactionID, repoPath string) string {
	for _, tid := range tids {
		isInRepo := fsutil.PathOS(tid.Ref.RepoPath) == fsutil.PathOS(repoPath)
		if isInRepo {
			return tid.Ref.AssetPath
		}
	}
	return ""
}

func newHistoryEntry(r Request, op Operation, h History, tids []TransactionID) types.HistoryEntry {
	subject := h.Ref
	if subject == nil && len(tids) > 0 {
		subject = tids[0].Ref
	}
	e := types.HistoryEntry{
		Command:   op.Command(),
		Message:   h.Message,
		User:      r.Opctx.User,
		Timestamp: r.Opctx.TimeStamp,
		Details:   h.Details,
	}
	if subject != nil {
		e.Ref = subject
		e.AssetPath = subject.AssetPath
	}
	return e
}

func newErrUntracedWrite(path string) error {
	return types.NewInternalVitError(
		types.ErrHistoryInternal,
		nil,
		[]string{"a write outside the store cannot be recorded in the activity log, nothing was changed: " + path},
		[]any{"path", path},
	)
}

func newErrHistoryRecord(err error) error {
	return types.NewVitError(
		types.ErrHistoryInternal,
		[]string{"could not record the change in the activity log, nothing was changed"},
		[]any{"err", err.Error()},
	)
}
