package transaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

func TestTransactionLostAfterReclaim(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	op := &docOperation{path: doc, value: "after", duringDBUpdate: func() {
		for _, f := range tidFiles(t, repo) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}}
	err := runDoc(t, repo, op)

	var verr *types.VitError
	if !errors.As(err, &verr) || verr.Name != types.ErrTransactionLost {
		t.Fatalf("want %s, got %v", types.ErrTransactionLost, err)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written after the transaction was lost: %q", got)
	}
}

func TestTransactionLostCancelsTheOperation(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	op := &docOperation{path: doc, value: "after", waitForCancel: true, duringDBUpdate: func() {
		for _, f := range tidFiles(t, repo) {
			if err := os.Remove(f); err != nil {
				t.Fatal(err)
			}
		}
	}}
	err := runDoc(t, repo, op)

	var verr *types.VitError
	if !errors.As(err, &verr) || verr.Name != types.ErrTransactionLost {
		t.Fatalf("want %s, got %v", types.ErrTransactionLost, err)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written after the transaction was lost: %q", got)
	}
}

func TestTransactionLostWhenTheDocLockIsStolen(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	op := &docOperation{path: doc, value: "after", duringDBUpdate: func() {
		lockDir := testDocLock(repo)
		if err := os.Remove(lockDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(lockDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}}
	err := runDoc(t, repo, op)

	var verr *types.VitError
	if !errors.As(err, &verr) || verr.Name != types.ErrTransactionLost {
		t.Fatalf("want %s, got %v", types.ErrTransactionLost, err)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written after its lock was stolen: %q", got)
	}
}

func TestValidateRunsStakedButOutsideTheScanLock(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	lockDir := filepath.Join(repo, ".vit", ".transaction.lock.lock")
	op := &docOperation{path: doc, value: "after", duringValidate: func() {
		if _, err := os.Stat(lockDir); !os.IsNotExist(err) {
			t.Errorf("scan-lock held during Validate: %v", err)
		}
		files := tidFiles(t, repo)
		if len(files) != 1 {
			t.Fatalf("tids during Validate: %v", files)
		}
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(files[0], old, old); err != nil {
			t.Fatal(err)
		}
		time.Sleep(fsutil.KeepaliveInterval + 500*time.Millisecond)
		info, err := os.Stat(files[0])
		if err != nil {
			t.Fatal(err)
		}
		if age := time.Since(info.ModTime()); age > fsutil.LockAcquireTimeout {
			t.Fatalf("tid not kept alive during Validate: %s old", age)
		}
	}}
	if err := runDoc(t, repo, op); err != nil {
		t.Fatal(err)
	}
}

func TestConflictDetectedWhileTheOtherValidates(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	var second error
	first := &docOperation{path: doc, value: "first", duringValidate: func() {
		second = runDoc(t, repo, &docOperation{path: doc, value: "second"})
	}}

	if err := runDoc(t, repo, first); err != nil {
		t.Fatal(err)
	}
	if !isVitError(second, types.ErrTransactionConflict) {
		t.Fatalf("second transaction: want %s, got %v", types.ErrTransactionConflict, second)
	}
	if got := readDoc(t, doc); got != "first" {
		t.Fatalf("doc = %q", got)
	}
}

func TestValidateFailureRemovesTheTids(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	err := runDoc(t, repo, &docOperation{path: doc, value: "after", validateErr: errors.New("refused")})
	if err == nil || err.Error() != "refused" {
		t.Fatalf("err = %v", err)
	}
	if files := tidFiles(t, repo); len(files) != 0 {
		t.Fatalf("tids left: %v", files)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc = %q", got)
	}
}

func TestConcurrentWriteDetectedAfterTheWrite(t *testing.T) {
	cases := map[string]func(repo string){
		"tid": func(repo string) {
			for _, f := range tidFiles(t, repo) {
				if err := os.Remove(f); err != nil {
					t.Fatal(err)
				}
			}
		},
		"doc lock": func(repo string) {
			lockDir := testDocLock(repo)
			if err := os.Remove(lockDir); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(lockDir, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, steal := range cases {
		t.Run(name, func(t *testing.T) {
			repo := t.TempDir()
			doc := testDoc(repo)
			writeDoc(t, doc, "before")

			op := &docOperation{path: doc, value: "after", duringWrite: func() { steal(repo) }}
			err := runDoc(t, repo, op)

			var verr *types.VitError
			if !errors.As(err, &verr) || verr.Name != types.ErrConcurrentWrite {
				t.Fatalf("want %s, got %v", types.ErrConcurrentWrite, err)
			}
			if got := readDoc(t, doc); got != "after" {
				t.Fatalf("got %q", got)
			}
			if !op.finished {
				t.Fatal("Finish skipped")
			}
			entries, err := history.ReadAll(repo, "")
			if err != nil {
				t.Fatal(err)
			}
			in, outcome := intentAndOutcome(t, entries)
			if outcome.Done != in.UID || !strings.Contains(outcome.Details, "concurrent write") {
				t.Fatalf("history: %+v", entries)
			}
		})
	}
}

func TestTransactionLostKeepsTheOtherTid(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	var other string
	op := &docOperation{path: doc, value: "after", duringDBUpdate: func() {
		files := tidFiles(t, repo)
		if len(files) != 1 {
			t.Fatalf("want one tid file, got %v", files)
		}
		if err := os.Remove(files[0]); err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(files[0])
		other = filepath.Join(filepath.Dir(files[0]), name[:strings.LastIndex(name, tokenSeparator)]+tokenSeparator+"other")
		writeDoc(t, other, "")
	}}
	if err := runDoc(t, repo, op); err == nil {
		t.Fatal("want an error")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("the other transaction's tid was removed: %v", err)
	}
}

func TestTransactionWritesWhileValid(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	if err := runDoc(t, repo, &docOperation{path: doc, value: "after"}); err != nil {
		t.Fatal(err)
	}
	if got := readDoc(t, doc); got != "after" {
		t.Fatalf("got %q", got)
	}
	if files := tidFiles(t, repo); len(files) != 0 {
		t.Fatalf("tid files left behind: %v", files)
	}
}

func TestPrepareRunsBeforeTheScanLock(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	lockDir := filepath.Join(repo, ".vit", ".transaction.lock.lock")
	op := &preparedDocOperation{docOperation: &docOperation{path: doc, value: "after"}, lockDir: lockDir}
	op.duringValidate = func() {
		if !op.prepared {
			t.Fatal("Validate ran before Prepare")
		}
	}
	if err := runDoc(t, repo, op); err != nil {
		t.Fatal(err)
	}
	if op.lockedDuringPrepare {
		t.Fatal("Prepare ran under the scan-lock")
	}
	if op.locksBeforePrepare {
		t.Fatal("Locks read before Prepare")
	}
}

func TestTransactionIDFromNameIgnoresToken(t *testing.T) {
	ref := types.NewRefEmpty("/repo", "shots/sh 010")
	tid := newTransactionID(TransactionTreeChanged, ref)

	for _, name := range []string{tid.Encode(), tid.fileName("9f2c41d07a3b5e18")} {
		got, err := newTransactionIDFromName("/repo", name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Operation != tid.Operation || got.Ref.AssetPath != ref.AssetPath {
			t.Fatalf("%s: got %+v", name, got)
		}
	}
}

func TestAttrEntryIsRecordedBeforeTheWrite(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	var atWrite []types.HistoryEntry
	var tidsAtWrite []string
	var payloadAtWrite []byte
	op := &attrDocOperation{&docOperation{path: doc, value: "after", duringWrite: func() {
		atWrite, _ = history.ReadAll(repo, "")
		tidsAtWrite = tidFiles(t, repo)
		if len(tidsAtWrite) > 0 {
			payloadAtWrite, _ = os.ReadFile(tidsAtWrite[0])
		}
	}}}

	if err := runDoc(t, repo, op); err != nil {
		t.Fatal(err)
	}
	if len(atWrite) != 1 || atWrite[0].NodeID != "uid" || len(atWrite[0].Changes) == 0 {
		t.Fatalf("history at write: %+v", atWrite)
	}
	if len(tidsAtWrite) == 0 {
		t.Fatal("no live transaction file at write")
	}
	var payload transactionPayload
	if err := json.Unmarshal(payloadAtWrite, &payload); err != nil || payload.AssetPath != "asset" || payload.User != "tester" {
		t.Fatalf("transaction file = %s (%v)", payloadAtWrite, err)
	}
	entries, _ := history.ReadAll(repo, "")
	if in, outcome := intentAndOutcome(t, entries); in.UID != atWrite[0].UID || outcome.Done != in.UID {
		t.Fatalf("history after: %+v", entries)
	}
}

func TestAttrEntryIsAbortedWhenTheWriteFails(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	op := &attrDocOperation{&docOperation{path: doc, value: "after", duringDBUpdate: func() {
		lockDir := testDocLock(repo)
		if err := os.Remove(lockDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(lockDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}}}

	if err := runDoc(t, repo, op); !isVitError(err, types.ErrTransactionLost) {
		t.Fatalf("want %s, got %v", types.ErrTransactionLost, err)
	}
	entries, err := history.ReadAll(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	var change, abort *types.HistoryEntry
	for i := range entries {
		if entries[i].Aborted != "" {
			abort = &entries[i]
		} else {
			change = &entries[i]
		}
	}
	if len(entries) != 2 || change == nil || abort == nil || abort.Aborted != change.UID {
		t.Fatalf("history: %+v", entries)
	}
}

func TestAnOperationIsDatedByTheServerClockOfItsTransactionFile(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	opctx := newTestOpctx(repo, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	t.Cleanup(opctx.Close)
	var staked, seen time.Time
	op := &docOperation{path: doc, value: "after", duringValidate: func() {
		info, err := os.Stat(tidFiles(t, repo)[0])
		if err != nil {
			t.Fatal(err)
		}
		staked, seen = info.ModTime(), opctx.TimeStamp
	}}

	err := Run(context.Background(), Request{
		Opctx:      opctx,
		Operations: []Operation{op},
		Logger:     slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !seen.Equal(staked) {
		t.Fatalf("the operation is dated %v, its transaction file %v", seen, staked)
	}
	entries, err := history.ReadAllSites(repo)
	if err != nil {
		t.Fatal(err)
	}
	if in, _ := intentAndOutcome(t, entries); !in.Timestamp.Equal(staked) {
		t.Fatalf("history dated %v, want %v", entries, staked)
	}
}

func TestTransactionLogsItsPhases(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	var logs bytes.Buffer
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)

	err := Run(context.Background(), Request{
		Opctx:      opctx,
		Operations: []Operation{&attrDocOperation{&docOperation{path: doc, value: "after"}}},
		Logger:     slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	var line map[string]any
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, `"transaction phases"`) {
			_ = json.Unmarshal([]byte(l), &line)
		}
	}
	for _, phase := range []string{"start", "validate", "blob", "db_update", "intent", "flush", "finish", "outcome"} {
		if _, ok := line[phase+"_ms"].(float64); !ok {
			t.Errorf("no %s_ms in %v", phase, line)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

type docOperation struct {
	path              string
	value             string
	duringValidate    func()
	validateErr       error
	duringDBUpdate    func()
	duringWrite       func()
	repo              string
	duringFinish      func()
	waitForCancel     bool
	finished          bool
	validated         bool
	moreAfterValidate bool
}

func (o *docOperation) Prepare(context.Context, *opcontext.OperationContext) error {
	return nil
}

func (o *docOperation) Effects() []Effect {
	effects := []Effect{{Kind: EffectEditTag, Ref: types.NewRefEmpty(o.repoPath(), "asset")}}
	if o.validated && o.moreAfterValidate {
		effects = append(effects, Effect{Kind: EffectEditTag, Ref: types.NewRefEmpty(o.repoPath(), "other")})
	}
	return effects
}

func (o *docOperation) Validate(context.Context, *opcontext.OperationContext) error {
	if o.duringValidate != nil {
		o.duringValidate()
	}
	o.validated = true
	return o.validateErr
}

func (o *docOperation) PlanBlobUpdate(
	context.Context, *opcontext.OperationContext,
) (*types.BlobUpdatePlan, error) {
	return &types.BlobUpdatePlan{}, nil
}

func (o *docOperation) DBUpdate(
	ctx context.Context, opctx *opcontext.OperationContext,
) error {
	h, err := fsutil.ResolveHandler[hookDoc](ctx, opctx.JSONPool, o.path, true, nil)
	if err != nil {
		return err
	}
	h.Data.V = o.value
	h.Data.onWrite = atFlush(o.duringWrite)
	if o.duringDBUpdate != nil {
		o.duringDBUpdate()
	}
	if o.waitForCancel {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * fsutil.KeepaliveInterval):
			return errors.New("operation not cancelled")
		}
	}
	return nil
}

func (o *docOperation) Finish(
	context.Context, *opcontext.OperationContext, *slog.Logger, workspace.Presenter,
) {
	if o.duringFinish != nil {
		o.duringFinish()
	}
	o.finished = true
}

func (o *docOperation) Command() types.VitCommand { return types.CommandTag }

func (o *docOperation) History() History { return History{} }

type attrDocOperation struct {
	*docOperation
}

func (o *attrDocOperation) Command() types.VitCommand { return types.CommandAttrSet }

func (o *attrDocOperation) History() History {
	return History{NodeID: "uid", Attrs: []types.AttrChange{{Key: "task", Value: o.value}}}
}

type preparedDocOperation struct {
	*docOperation
	lockDir             string
	prepared            bool
	lockedDuringPrepare bool
	locksBeforePrepare  bool
}

func (o *preparedDocOperation) Effects() []Effect {
	o.locksBeforePrepare = o.locksBeforePrepare || !o.prepared
	return o.docOperation.Effects()
}

func (o *preparedDocOperation) Prepare(context.Context, *opcontext.OperationContext) error {
	_, err := os.Stat(o.lockDir)
	o.lockedDuringPrepare = err == nil
	o.prepared = true
	return nil
}

type hookDoc struct {
	V       string `json:"v"`
	onWrite func()
}

func (d hookDoc) MarshalJSON() ([]byte, error) {
	if d.onWrite != nil {
		d.onWrite()
	}
	return json.Marshal(map[string]string{"v": d.V})
}

func runDoc(t *testing.T, repo string, op Operation) error {
	t.Helper()
	return runDocCtx(t, context.Background(), repo, op)
}

func runDocCtx(t *testing.T, ctx context.Context, repo string, op Operation) error {
	t.Helper()
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)
	return Run(ctx, Request{
		Opctx:      opctx,
		Operations: []Operation{op},
		Logger:     slog.New(slog.DiscardHandler),
	})
}

// newTestOpctx is the context of an operation of user tester in repo, dated ts.
func newTestOpctx(repo string, ts time.Time) *opcontext.OperationContext {
	return &opcontext.OperationContext{
		User:            "tester",
		TimeStamp:       ts,
		JSONPool:        fsutil.NewJSONHandlerPool(),
		CurrRepoUID:     "repo",
		RefConfigs:      map[string]*config.RepoConfig{"repo": {RepoUID: "repo", RepoPath: repo}},
		RefConfigsIndex: map[string]string{repo: "repo"},
	}
}

func tidFiles(t *testing.T, repo string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(repo, ".vit", "transaction", "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func writeDoc(t *testing.T, path, value string) {
	t.Helper()
	data := map[string]string{"v": value}
	if err := fsutil.NewJSONHandlerFromPath(path, &data).Write(); err != nil {
		t.Fatal(err)
	}
}

func readDoc(t *testing.T, path string) string {
	t.Helper()
	h, err := fsutil.NewJSONHandlerFromFile[map[string]string](path)
	if err != nil {
		t.Fatal(err)
	}
	return (*h.Data)["v"]
}

func TestTransactionReapsOrphanedTransactionFiles(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	orphan := filepath.Join(shardDir(repo, "asset"), "asset---Tag---tx=dead")
	if err := os.MkdirAll(filepath.Dir(orphan), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * fsutil.LockAcquireTimeout)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}

	if err := runDoc(t, repo, &docOperation{path: doc, value: "after"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan still there: %v", err)
	}
}

func TestDocLocksAreReleasedBeforeFinish(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	lock := testDocLock(repo)
	op := &docOperation{path: doc, value: "after", duringFinish: func() {
		if _, err := os.Stat(lock); !os.IsNotExist(err) {
			t.Errorf("doc lock held during Finish: %v", err)
		}
		if got := readDoc(t, doc); got != "after" {
			t.Errorf("doc during Finish = %q", got)
		}
	}}

	if err := runDoc(t, repo, op); err != nil {
		t.Fatal(err)
	}
	if !op.finished {
		t.Fatal("Finish skipped")
	}
}

func plantRivalTid(t *testing.T, repo string) string {
	t.Helper()
	rival := newTransactionID(TransactionTag, types.NewRefEmpty(repo, "asset"))
	f := filepath.Join(shardDir(repo, "asset"), rival.fileName("rival"))
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAStartRacingOursThatBacksOffLetsOursThrough(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	scans := 0
	var rival string
	scanFn = func(tids []TransactionID, token string) error {
		scans++
		if scans == 1 {
			rival = plantRivalTid(t, repo)
		}
		err := scanForConflicts(tids, token)
		if scans == 1 {
			_ = os.Remove(rival)
		}
		return err
	}
	t.Cleanup(func() { scanFn = scanForConflicts })

	if err := runDoc(t, repo, &docOperation{path: doc, value: "after"}); err != nil {
		t.Fatalf("racing start not retried: %v", err)
	}
	if scans < 3 || readDoc(t, doc) != "after" {
		t.Fatalf("scans %d, doc %q", scans, readDoc(t, doc))
	}
}

func TestATransactionInProgressMakesOursConflict(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	rival := plantRivalTid(t, repo)

	err := runDoc(t, repo, &docOperation{path: doc, value: "after"})

	if !isVitError(err, types.ErrTransactionConflict) {
		t.Fatalf("want %s, got %v", types.ErrTransactionConflict, err)
	}
	if files := tidFiles(t, repo); len(files) != 1 || files[0] != rival {
		t.Fatalf("tids left: %v", files)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written: %q", got)
	}
}

func TestHistoryIsRecordedWhenCancelledAfterTheWrite(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	busy := func() {
		cancel()
		lock, err := fsutil.AcquireExclusiveLock(context.Background(), filepath.Join(repo, ".vit", "history", ".lock"))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(300*time.Millisecond, func() { fsutil.ReleaseExclusiveLock(lock) })
	}

	if err := runDocCtx(t, ctx, repo, &docOperation{path: doc, value: "after", duringFinish: busy}); err != nil {
		t.Fatal(err)
	}
	entries, _ := history.ReadAll(repo, "")
	if in, outcome := intentAndOutcome(t, entries); outcome.Done != in.UID {
		t.Fatalf("history after a cancel past the write: %+v", entries)
	}
}

func TestConflictingTransactionsNeverRunTogether(t *testing.T) {
	repo := t.TempDir()
	paths := []TransactionID{
		newTransactionID(TransactionTreeChanged, types.NewRefEmpty(repo, "seq")),
		newTransactionID(TransactionTreeChanged, types.NewRefEmpty(repo, "seq/s10")),
		newTransactionID(TransactionTreeChanged, types.NewRefEmpty(repo, "seq/s10/sh010")),
		newTransactionID(TransactionAttr, types.NewRefEmpty(repo, "seq/s10/sh010/anim")),
		newTransactionID(TransactionAttr, types.NewRefEmpty(repo, "seq/s20/sh010/anim")),
		newTransactionID(TransactionTag, types.NewRefEmpty(repo, "lib/char/c01")),
	}
	var mu sync.Mutex
	var running []TransactionID
	ran, overlaps := 0, 0
	var wg sync.WaitGroup
	for g := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 15 {
				tid := paths[(g+i*7)%len(paths)]
				tx, err := beginTransaction(context.Background(), []TransactionID{tid}, transactionPayload{Command: "test", User: "u", Modified: time.Now()})
				if err != nil {
					continue
				}
				mu.Lock()
				for _, r := range running {
					if checkConflict(tid, r) {
						overlaps++
					}
				}
				running = append(running, tid)
				ran++
				mu.Unlock()
				time.Sleep(time.Millisecond)
				mu.Lock()
				running = slices.DeleteFunc(running, func(r TransactionID) bool { return r.Ref == tid.Ref && r.Operation == tid.Operation })
				mu.Unlock()
				tx.close()
			}
		}()
	}
	wg.Wait()
	if overlaps != 0 || ran == 0 {
		t.Fatalf("%d conflicting transactions ran together (%d ran)", overlaps, ran)
	}
}

// testDoc is a document of the store of repo: a transaction records what it writes there.
func testDoc(repo string) string {
	return fsutil.StorePath(repo, types.StoreKindAsset, fsutil.StoreID("test-asset"), ".json")
}

func otherTestDoc(repo string) string {
	return fsutil.StorePath(repo, types.StoreKindAsset, fsutil.StoreID("other-asset"), ".json")
}

func testDocLock(repo string) string {
	doc := testDoc(repo)
	return filepath.Join(filepath.Dir(doc), "."+filepath.Base(doc)+".lock")
}

func (o *docOperation) repoPath() string {
	if o.repo != "" {
		return o.repo
	}
	obj, _ := fsutil.StoreObjectOf(o.path)
	return obj.RepoPath
}

// atFlush runs fn when the flush encodes the document, not when the transaction first encodes it to
// tell whether it changed.
func atFlush(fn func()) func() {
	if fn == nil {
		return nil
	}
	encodings := 0
	return func() {
		encodings++
		isTheFlush := encodings == 2
		if isTheFlush {
			fn()
		}
	}
}

// intentAndOutcome splits the history of a transaction: its intent, then the outcome following it.
func intentAndOutcome(t *testing.T, entries []types.HistoryEntry) (types.HistoryEntry, types.HistoryEntry) {
	t.Helper()
	var intents, outcomes []types.HistoryEntry
	for _, e := range entries {
		if e.IsOutcome() {
			outcomes = append(outcomes, e)
			continue
		}
		intents = append(intents, e)
	}
	if len(intents) != 1 || len(outcomes) != 1 {
		t.Fatalf("want one intent and one outcome: %+v", entries)
	}
	return intents[0], outcomes[0]
}

func TestAWriteOutsideTheStoreFailsBeforeAnyWrite(t *testing.T) {
	repo := t.TempDir()
	doc := filepath.Join(repo, "asset.json")
	writeDoc(t, doc, "before")
	op := &docOperation{path: doc, value: "after"}
	op.repo = repo

	err := runDoc(t, repo, op)

	if !isVitError(err, types.ErrHistoryInternal) {
		t.Fatalf("want %s, got %v", types.ErrHistoryInternal, err)
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written: %q", got)
	}
	if entries, _ := history.ReadAllSites(repo); len(entries) != 0 {
		t.Fatalf("history: %+v", entries)
	}
}

func TestATransactionThatChangesNothingRecordsNothing(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "same")

	if err := runDoc(t, repo, &docOperation{path: doc, value: "same"}); err != nil {
		t.Fatal(err)
	}

	if entries, _ := history.ReadAllSites(repo); len(entries) != 0 {
		t.Fatalf("history: %+v", entries)
	}
}

// A cancel while the intents are recorded fails the operation before its write: nothing changed and no
// intent is left without its outcome.
func TestACancelWhileRecordingTheIntentsChangesNothing(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	var locks []string
	for stream := range 16 {
		dir := filepath.Join(repo, ".vit", "history", "local", fmt.Sprintf("%02d", stream))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		lock, err := fsutil.AcquireExclusiveLock(context.Background(), filepath.Join(dir, ".lock"))
		if err != nil {
			t.Fatal(err)
		}
		locks = append(locks, lock)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	err := runDocCtx(t, ctx, repo, &docOperation{path: doc, value: "after", duringDBUpdate: cancel})
	for _, lock := range locks {
		fsutil.ReleaseExclusiveLock(lock)
	}

	if err == nil {
		t.Fatal("a cancel while recording the intents did not fail the operation")
	}
	if got := readDoc(t, doc); got != "before" {
		t.Fatalf("doc written: %q", got)
	}
	if entries, _ := history.ReadAllSites(repo); len(entries) != 0 {
		t.Fatalf("history: %+v", entries)
	}
}

// The server clock is read right after the first transaction file is written: a scan that waits does not
// make it look behind, and the time an operation takes after it (a baseline, a stale check) is not early.
func TestTheServerClockIsNotBehindAfterASlowScan(t *testing.T) {
	repo := t.TempDir()
	scanFn = func(tids []TransactionID, token string) error {
		time.Sleep(300 * time.Millisecond)
		return scanForConflicts(tids, token)
	}
	t.Cleanup(func() { scanFn = scanForConflicts })
	tid := newTransactionID(TransactionCommit, types.NewRefEmpty(repo, "shot/anim"))

	tx, err := beginTransaction(context.Background(), []TransactionID{tid}, transactionPayload{Command: "test", User: "u", Modified: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.close()
	tx.serverNow()

	behind := time.Since(fsutil.NowAt(fsutil.PathOS(repo, ".vit")))
	if behind > 150*time.Millisecond {
		t.Fatalf("the server clock looks %v behind after a 300 ms scan", behind)
	}
}

// From its Validate on, an operation is in its transaction: the client's caches are for what it shows,
// never for what it decides.
func TestAnOperationIsInItsTransactionFromItsValidate(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)
	inTransactionBefore := opctx.InTransaction()
	inTransactionInValidate := false
	op := &docOperation{path: doc, value: "after"}
	op.duringValidate = func() { inTransactionInValidate = opctx.InTransaction() }

	err := Run(context.Background(), Request{
		Opctx:      opctx,
		Operations: []Operation{op},
		Logger:     slog.New(slog.DiscardHandler),
	})

	if err != nil || inTransactionBefore || !inTransactionInValidate {
		t.Fatalf("err %v, in a transaction before %v, in Validate %v", err, inTransactionBefore, inTransactionInValidate)
	}
}

// A plan's operations run in their order in one transaction: each validated, its database updated,
// then the next, which sees it; one write for all, then their presentations; one intent each, listing
// the files it changed, and their outcomes.
func TestAPlanRunsItsOperationsInOrderInOneTransaction(t *testing.T) {
	repo := t.TempDir()
	first, second := testDoc(repo), otherTestDoc(repo)
	writeDoc(t, first, "before")
	writeDoc(t, second, "before")
	var trace []string
	var tidsAtSecond int
	var firstSeenBySecond string
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)
	ops := []*docOperation{
		{path: first, value: "a", duringValidate: func() { trace = append(trace, "validate 1") }, duringDBUpdate: func() { trace = append(trace, "db 1") }, duringFinish: func() { trace = append(trace, "finish 1") }},
		{path: second, value: "b", duringDBUpdate: func() { trace = append(trace, "db 2") }, duringFinish: func() { trace = append(trace, "finish 2") }},
	}
	ops[1].duringValidate = func() {
		trace = append(trace, "validate 2")
		tidsAtSecond = len(tidFiles(t, repo))
		h, _ := fsutil.ResolveHandler[hookDoc](context.Background(), opctx.JSONPool, first, false, nil)
		firstSeenBySecond = h.Data.V
	}

	err := Run(context.Background(), Request{Opctx: opctx, Operations: []Operation{ops[0], ops[1]}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"validate 1", "db 1", "validate 2", "db 2", "finish 1", "finish 2"}
	if !slices.Equal(trace, want) {
		t.Errorf("order: %v, want %v", trace, want)
	}
	if tidsAtSecond != 1 || firstSeenBySecond != "a" {
		t.Errorf("at the second's Validate: %d transaction files (want 1, the same lock merged), the first's doc %q (want a)", tidsAtSecond, firstSeenBySecond)
	}
	if readDoc(t, first) != "a" || readDoc(t, second) != "b" {
		t.Errorf("written: %q %q", readDoc(t, first), readDoc(t, second))
	}
	entries, _ := history.ReadAll(repo, "")
	var intents []types.HistoryEntry
	done := 0
	for _, e := range entries {
		if e.Done != "" {
			done++
		}
		if !e.IsOutcome() {
			intents = append(intents, e)
		}
	}
	isOneEach := len(intents) == 2 && len(intents[0].Changes) == 1 && len(intents[1].Changes) == 1 && intents[0].Changes[0] != intents[1].Changes[0]
	if !isOneEach || done != 2 {
		t.Errorf("history: %+v", entries)
	}
}

// A plan is all or nothing: an operation refused leaves nothing written, no intent, no presentation, no
// transaction file.
func TestAPlanIsAllOrNothing(t *testing.T) {
	repo := t.TempDir()
	first, second := testDoc(repo), otherTestDoc(repo)
	writeDoc(t, first, "before")
	writeDoc(t, second, "before")
	ops := []*docOperation{{path: first, value: "a"}, {path: second, value: "b", validateErr: errors.New("refused")}}
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)

	err := Run(context.Background(), Request{Opctx: opctx, Operations: []Operation{ops[0], ops[1]}, Logger: slog.New(slog.DiscardHandler)})
	if err == nil || err.Error() != "refused" {
		t.Fatalf("err = %v", err)
	}
	entries, _ := history.ReadAll(repo, "")
	if readDoc(t, first) != "before" || ops[0].finished || len(tidFiles(t, repo)) != 0 || len(entries) != 0 {
		t.Errorf("after a refused plan: %q, finished %v, %d transaction files, history %+v", readDoc(t, first), ops[0].finished, len(tidFiles(t, repo)), entries)
	}
	if err := Run(context.Background(), Request{Opctx: opctx, Logger: slog.New(slog.DiscardHandler)}); !isVitError(err, types.ErrTransactionFailed) {
		t.Errorf("no operation: %v, want %s", err, types.ErrTransactionFailed)
	}
}

// An operation that, validated, changes more than it locked is refused: nothing is written.
func TestAnOperationChangingWhatItDidNotLockIsRefused(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")

	err := runDoc(t, repo, &docOperation{path: doc, value: "after", moreAfterValidate: true})
	if !isVitError(err, types.ErrTransactionFailed) || readDoc(t, doc) != "before" {
		t.Errorf("err %v, doc %q", err, readDoc(t, doc))
	}
}

// A file two operations of a plan change is listed by the first: every file written is in an intent,
// once, and every operation has its intent.
func TestAFileTwoOperationsChangeIsTheFirstsChange(t *testing.T) {
	repo := t.TempDir()
	doc := testDoc(repo)
	writeDoc(t, doc, "before")
	opctx := newTestOpctx(repo, time.Now())
	t.Cleanup(opctx.Close)

	err := Run(context.Background(), Request{Opctx: opctx, Operations: []Operation{&docOperation{path: doc, value: "a"}, &docOperation{path: doc, value: "b"}}, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := history.ReadAll(repo, "")
	var intents []types.HistoryEntry
	for _, e := range entries {
		if !e.IsOutcome() {
			intents = append(intents, e)
		}
	}
	isListedOnce := len(intents) == 2 && len(intents[0].Changes) == 1 && len(intents[1].Changes) == 0
	if readDoc(t, doc) != "b" || !isListedOnce {
		t.Errorf("doc %q, intents %+v, want two: the first listing the file, the second nothing", readDoc(t, doc), intents)
	}
}

// A plan's progress counts its operations, only when it has several: one operation shows no plan.
func TestAPlanShowsItsProgressOnlyForSeveralOperations(t *testing.T) {
	repo := t.TempDir()
	first, second := testDoc(repo), otherTestDoc(repo)
	writeDoc(t, first, "before")
	writeDoc(t, second, "before")
	run := func(ops ...Operation) *recordedProgress {
		progress := &recordedProgress{}
		opctx := newTestOpctx(repo, time.Now())
		t.Cleanup(opctx.Close)
		if err := Run(context.Background(), Request{Opctx: opctx, Operations: ops, Logger: slog.New(slog.DiscardHandler), Progress: progress}); err != nil {
			t.Fatal(err)
		}
		return progress
	}

	if one := run(&docOperation{path: first, value: "a"}); len(one.plans) != 0 {
		t.Errorf("one operation showed a plan: %+v", one.plans)
	}
	two := run(&docOperation{path: first, value: "b"}, &docOperation{path: second, value: "b"})
	isCounted := len(two.plans) == 1 && two.plans[0].TotalItems == 2 && two.planItems == 2 && two.planClosed
	if !isCounted {
		t.Errorf("two operations: plans %+v, %d items, closed %v", two.plans, two.planItems, two.planClosed)
	}
}

type recordedProgress struct {
	plans      []types.ProgressManifest
	planItems  int
	planClosed bool
}

func (p *recordedProgress) InitProgress(m types.ProgressManifest) {
	if m.Scope == types.ProgressScopePlan {
		p.plans = append(p.plans, m)
	}
}

func (p *recordedProgress) UpdateProgress(item types.ProgressItem) {
	isOperationDone := item.Scope == types.ProgressScopePlan && item.Done >= item.Size
	if isOperationDone {
		p.planItems++
	}
}

func (p *recordedProgress) CloseProgress(f types.ProgressFinish) {
	if f.Scope == types.ProgressScopePlan {
		p.planClosed = true
	}
}
