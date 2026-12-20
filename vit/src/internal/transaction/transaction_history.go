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

// recordIntents records, before the flush, one intent in each repo the flush changes, listing what it
// changes there. It blocks: an intent that cannot be recorded fails the operation before any write.
func recordIntents(ctx context.Context, r Request, tids []TransactionID) ([]intent, error) {
	changes, err := changesByRepo(r.Opctx.JSONPool)
	if err != nil {
		return nil, err
	}
	var recorded []intent
	for _, repoPath := range slices.Sorted(maps.Keys(changes)) {
		in, err := newIntent(r, tids, repoPath, changes[repoPath])
		if err != nil {
			return recorded, err
		}
		if err := history.Record(ctx, in.repoPath, in.site, in.entry); err != nil {
			return recorded, newErrHistoryRecord(err)
		}
		recorded = append(recorded, in)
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
			r.Logger.Warn("history: failed to record an outcome", "command", r.Command, "repo", in.repoPath, "err", err)
		}
		if written && r.OnWritten != nil {
			r.OnWritten(in.repoPath, in.entry)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

// changesByRepo turns the files the flush is about to write into the store objects they hold, repo by
// repo. A file outside a store cannot be recorded: the operation fails before any write.
func changesByRepo(pool *fsutil.JSONHandlerPool) (map[string][]types.StoreChange, error) {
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
		byRepo[obj.RepoPath] = append(byRepo[obj.RepoPath], types.StoreChange{Kind: obj.Kind, ID: obj.ID})
	}
	return byRepo, nil
}

func newIntent(r Request, tids []TransactionID, repoPath string, changes []types.StoreChange) (intent, error) {
	e := newHistoryEntry(r, tids)
	e.UID = fsutil.GenerateUID(8)
	e.Changes = changes

	isSubjectRepo := fsutil.PathOS(repoPath) == fsutil.PathOS(r.Opctx.RepoPath())
	if isSubjectRepo {
		e.NodeID, e.Attrs = attrChangesOf(r.Operation)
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

func attrChangesOf(op Operation) (string, []types.AttrChange) {
	a, ok := op.(historyAttrs)
	if !ok {
		return "", nil
	}
	nodeID, changes := a.HistoryAttrs()
	if len(changes) == 0 {
		return "", nil
	}
	return nodeID, changes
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

func newHistoryEntry(r Request, tids []TransactionID) types.HistoryEntry {
	subject := r.Ref
	if subject == nil && len(tids) > 0 {
		subject = tids[0].Ref
	}
	e := types.HistoryEntry{
		Command:   r.Command,
		Message:   r.Message,
		User:      r.Opctx.User,
		Timestamp: r.Opctx.TimeStamp,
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
