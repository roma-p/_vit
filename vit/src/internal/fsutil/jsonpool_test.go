package fsutil

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFlushForWriteRefusesAStolenLock(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	for _, p := range []string{a, b} {
		if err := NewJSONHandlerFromPath(p, &testData{Name: "before"}).Write(); err != nil {
			t.Fatal(err)
		}
	}

	pool := NewJSONHandlerPool()
	for _, p := range []string{a, b} {
		h, err := ResolveHandler[testData](context.Background(), pool, p, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		h.Data.Name = "after"
	}
	stealLock(t, b)

	if err := pool.FlushForWrite(); !errors.Is(err, ErrLockLost) {
		t.Fatalf("want ErrLockLost, got %v", err)
	}
	for _, p := range []string{a, b} {
		h, err := NewJSONHandlerFromFile[testData](p)
		if err != nil {
			t.Fatal(err)
		}
		if h.Data.Name != "before" {
			t.Fatalf("%s written: %q", p, h.Data.Name)
		}
	}

	pool.ReleaseAll()
	if _, err := os.Stat(lockDirPath(b)); err != nil {
		t.Fatalf("the stolen lock was released: %v", err)
	}
	if _, err := os.Stat(lockDirPath(a)); !os.IsNotExist(err) {
		t.Fatalf("our own lock was not released: %v", err)
	}
}

func TestFlushForWriteReportsALockLostDuringTheWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	if err := NewJSONHandlerFromPath(path, &stealingDoc{Name: "before"}).Write(); err != nil {
		t.Fatal(err)
	}
	pool := NewJSONHandlerPool()
	h, err := ResolveHandler[stealingDoc](context.Background(), pool, path, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Data.Name = "after"
	h.Data.onWrite = func() { stealLock(t, path) }

	if err := pool.FlushForWrite(); !errors.Is(err, ErrConcurrentWrite) {
		t.Fatalf("want ErrConcurrentWrite, got %v", err)
	}
	got, err := NewJSONHandlerFromFile[stealingDoc](path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Data.Name != "after" {
		t.Fatalf("got %q", got.Data.Name)
	}
}

type stealingDoc struct {
	Name    string `json:"name"`
	onWrite func()
}

func (d stealingDoc) MarshalJSON() ([]byte, error) {
	if d.onWrite != nil {
		d.onWrite()
	}
	return json.Marshal(struct {
		Name string `json:"name"`
	}{d.Name})
}

func stealLock(t *testing.T, path string) {
	t.Helper()
	lockDir := lockDirPath(path)
	if err := os.Remove(lockDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lockDir, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseWriteLocksKeepsTheDataCached(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	if err := NewJSONHandlerFromPath(path, &testData{Name: "before"}).Write(); err != nil {
		t.Fatal(err)
	}
	pool := NewJSONHandlerPool()
	defer pool.ReleaseAll()
	h, err := ResolveHandler[testData](context.Background(), pool, path, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Data.Name = "after"
	if err := pool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}

	pool.ReleaseWriteLocks()
	if _, err := os.Stat(lockDirPath(path)); !os.IsNotExist(err) {
		t.Fatalf("write lock still held: %v", err)
	}
	read, err := ResolveHandler[testData](context.Background(), pool, path, false, nil)
	if err != nil || read.Data.Name != "after" {
		t.Fatalf("cached read = %+v, %v", read.Data, err)
	}
	h.Data.Name = "not flushed"
	if err := pool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}
	again, err := ResolveHandler[testData](context.Background(), pool, path, true, nil)
	if err != nil || again.Data.Name != "after" {
		t.Fatalf("write again = %+v, %v", again.Data, err)
	}
	if _, err := os.Stat(lockDirPath(path)); err != nil {
		t.Fatalf("write lock not taken again: %v", err)
	}
}

func TestFlushForWriteSkipsAnUnchangedFile(t *testing.T) {
	dir := t.TempDir()
	same, changed, created := filepath.Join(dir, "same.json"), filepath.Join(dir, "changed.json"), filepath.Join(dir, "created.json")
	for _, p := range []string{same, changed} {
		if err := NewJSONHandlerFromPath(p, &testData{Name: "before"}).Write(); err != nil {
			t.Fatal(err)
		}
	}
	sameBefore, _ := os.Stat(same)
	changedBefore, _ := os.Stat(changed)

	pool := NewJSONHandlerPool()
	defer pool.ReleaseAll()
	if _, err := ResolveHandler[testData](context.Background(), pool, same, true, nil); err != nil {
		t.Fatal(err)
	}
	h, err := ResolveHandler[testData](context.Background(), pool, changed, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Data.Name = "after"
	if _, err := ResolveHandler(context.Background(), pool, created, true, &testData{Name: "new"}); err != nil {
		t.Fatal(err)
	}
	if err := pool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}

	sameAfter, _ := os.Stat(same)
	changedAfter, _ := os.Stat(changed)
	if !os.SameFile(sameBefore, sameAfter) {
		t.Fatal("an unchanged file was written again")
	}
	if os.SameFile(changedBefore, changedAfter) {
		t.Fatal("a changed file was not written")
	}
	if got, err := NewJSONHandlerFromFile[testData](created); err != nil || got.Data.Name != "new" {
		t.Fatalf("a new file was not written: %v %v", got, err)
	}
}

func TestAWrittenHandlerSkipsWritingTheSameDataAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.json")
	h := NewJSONHandlerFromPath(path, &testData{Name: "a"})
	if err := h.Write(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(path)

	if err := h.Write(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Fatal("the same data was written twice")
	}
	h.Data.Name = "b"
	if err := h.Write(); err != nil {
		t.Fatal(err)
	}
	if got, _ := NewJSONHandlerFromFile[testData](path); got.Data.Name != "b" {
		t.Fatalf("got %q after a change", got.Data.Name)
	}
}

func TestAFileToFlushIsWrittenByTheFlushOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "doc", "a.json")
	pool := NewJSONHandlerPool()
	pool.WriteFileOnFlush(path, []byte("one"))
	pool.WriteFileOnFlush(path, []byte("two"))
	if got, ok := pool.FileToFlush(path); !ok || string(got) != "two" {
		t.Fatalf("held %q %v", got, ok)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("written before the flush")
	}

	if err := pool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "two" {
		t.Fatalf("flushed %q %v", b, err)
	}
	pool.ReleaseWriteLocks()
	if _, ok := pool.FileToFlush(path); ok {
		t.Fatal("still held after the write")
	}
}

func TestChangedFilesListsWhatTheFlushWillWrite(t *testing.T) {
	dir := t.TempDir()
	same, changed, created, read := filepath.Join(dir, "same.json"), filepath.Join(dir, "changed.json"), filepath.Join(dir, "created.json"), filepath.Join(dir, "read.json")
	held := filepath.Join(dir, "held.json")
	for _, p := range []string{same, changed, read} {
		if err := NewJSONHandlerFromPath(p, &testData{Name: "before"}).Write(); err != nil {
			t.Fatal(err)
		}
	}
	pool := NewJSONHandlerPool()
	defer pool.ReleaseAll()
	ctx := context.Background()
	if _, err := ResolveHandler[testData](ctx, pool, same, true, nil); err != nil {
		t.Fatal(err)
	}
	h, err := ResolveHandler[testData](ctx, pool, changed, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.Data.Name = "after"
	if _, err := ResolveHandler(ctx, pool, created, true, &testData{Name: "new"}); err != nil {
		t.Fatal(err)
	}
	r, err := ResolveHandler[testData](ctx, pool, read, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Data.Name = "changed but read only"
	pool.WriteFileOnFlush(held, []byte("doc"))

	got, err := pool.ChangedFiles()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{held, changed, created}; !slices.Equal(got, want) {
		t.Fatalf("ChangedFiles = %v, want %v", got, want)
	}
}

func TestAFileIsRemovedByTheFlushOnly(t *testing.T) {
	dir := t.TempDir()
	gone, kept := filepath.Join(dir, "gone.json"), filepath.Join(dir, "kept.json")
	for _, p := range []string{gone, kept} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pool := NewJSONHandlerPool()
	pool.RemoveFileOnFlush(gone)
	pool.RemoveFileOnFlush(kept)
	pool.WriteFileOnFlush(kept, []byte("rewritten"))
	pool.RemoveFileOnFlush(filepath.Join(dir, "never.json"))

	if _, err := os.Stat(gone); err != nil {
		t.Fatal("removed before the flush")
	}
	if !pool.IsRemovedOnFlush(gone) || pool.IsRemovedOnFlush(kept) {
		t.Fatal("IsRemovedOnFlush does not tell the removal held")
	}
	if _, held := pool.FileToFlush(gone); held {
		t.Fatal("a removal reads as data to write")
	}
	if changed, err := pool.ChangedFiles(); err != nil || len(changed) != 3 {
		t.Fatalf("ChangedFiles = %v (%v)", changed, err)
	}

	if err := pool.FlushForWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("not removed by the flush: %v", err)
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "rewritten" {
		t.Fatalf("a write after a removal: %q %v", b, err)
	}
}

func TestThePoolHoldsAFileItCreatedBeforeItIsOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.json")
	pool := NewJSONHandlerPool()
	defer pool.ReleaseAll()
	if pool.Holds(path) {
		t.Fatal("held before it is resolved")
	}
	if _, err := ResolveHandler(context.Background(), pool, path, true, &testData{Name: "new"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || !pool.Holds(path) {
		t.Fatalf("a created file is held before it is on disk (stat %v)", err)
	}
}
