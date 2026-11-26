package fsutil

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestLockReplayedLinkIsStillOurs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.json")
	linkFn = func(oldname, newname string) error {
		if err := os.Link(oldname, newname); err != nil {
			return err
		}
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: syscall.EEXIST}
	}
	t.Cleanup(func() { linkFn = os.Link })

	lock, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ReleaseExclusiveLock(lock)
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 0 {
		t.Fatalf("left after release: %v", names(entries))
	}
}

func TestLockHeldByAnotherIsLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.json")
	other, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	otherInfo, _ := os.Stat(other)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := AcquireExclusiveLock(ctx, path); err == nil {
		t.Fatal("acquired a held lock")
	}
	if info, err := os.Stat(other); err != nil || !os.SameFile(info, otherInfo) {
		t.Fatalf("held lock touched: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 2 {
		t.Fatalf("our ticket left behind: %v", names(entries))
	}
}

func TestLockReleaseSparesALockTakenOver(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "asset.json")
	lock, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	ReleaseExclusiveLock(lock)
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("the lock of the new holder was removed: %v", err)
	}
}

func TestLockLegacyDirBlocksWhileFreshThenIsReclaimed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.json")
	legacy := lockDirPath(path)
	if err := os.Mkdir(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if _, err := AcquireExclusiveLock(ctx, path); err == nil {
		t.Fatal("acquired over a fresh legacy lock dir")
	}

	old := time.Now().Add(-2 * LockAcquireTimeout)
	if err := os.Chtimes(legacy, old, old); err != nil {
		t.Fatal(err)
	}
	stale := legacy + ".deadbeef"
	if err := os.WriteFile(stale, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	lock, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ReleaseExclusiveLock(lock)
	if info, err := os.Stat(lock); err != nil || info.IsDir() {
		t.Fatalf("lock = %v, %v", info, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale ticket kept: %v", err)
	}
}

func TestLockAcquiredAfterALongWaitIsFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "asset.json")
	other, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(KeepaliveInterval + 500*time.Millisecond)
		ReleaseExclusiveLock(other)
	}()

	lock, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ReleaseExclusiveLock(lock)
	info, err := os.Stat(lock)
	if err != nil || time.Since(info.ModTime()) > KeepaliveInterval {
		t.Fatalf("acquired lock is %s old (%v)", time.Since(info.ModTime()), err)
	}
}

func names(entries []os.DirEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestHeldLockIsKeptAlive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node.json")
	lock, err := AcquireExclusiveLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ReleaseExclusiveLock(lock)

	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}
	heldTickets.Lock()
	ticket := heldTickets.byLock[lock]
	ticket.touched = old
	heldTickets.byLock[lock] = ticket
	heldTickets.Unlock()

	touchHeldTickets()
	if stale, err := IsStaleAt(lock, time.Now(), LockStaleAfter); err != nil || stale {
		t.Fatalf("held lock left stale (err %v)", err)
	}
}

func TestLockOfAStoppedHolderIsTakenOverWithinSeconds(t *testing.T) {
	for _, tc := range []struct {
		age      time.Duration
		takeover bool
	}{
		{5 * time.Second, false},
		{15 * time.Second, true},
	} {
		path := filepath.Join(t.TempDir(), "node.json")
		held := lockDirPath(path)
		if err := os.WriteFile(held, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(-tc.age)
		if err := os.Chtimes(held, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		lock, err := AcquireExclusiveLock(ctx, path)
		cancel()
		if (err == nil) != tc.takeover {
			t.Fatalf("lock aged %s: acquired = %v, want %v", tc.age, err == nil, tc.takeover)
		}
		if err == nil {
			ReleaseExclusiveLock(lock)
		}
	}
}

func staleFile(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mtime := time.Now().Add(-age)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func TestStaleLockRemovalSparesTheLockAFasterWaiterTook(t *testing.T) {
	lock := lockDirPath(filepath.Join(t.TempDir(), "node.json"))
	staleFile(t, lock, time.Hour)
	judgedAt := time.Now()

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	staleFile(t, lock, 0)
	removeStaleLock(lock, judgedAt)

	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("the faster waiter's lock was removed: %v", err)
	}
}

func TestStaleLockRemovalWaitsForTheOtherBreaker(t *testing.T) {
	lock := lockDirPath(filepath.Join(t.TempDir(), "node.json"))
	staleFile(t, lock, time.Hour)
	staleFile(t, lock+".break", 0)

	removeStaleLock(lock, time.Now())
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("stale lock removed while another breaker holds the breaker: %v", err)
	}

	staleFile(t, lock+".break", time.Hour)
	removeStaleLock(lock, time.Now())
	removeStaleLock(lock, time.Now())
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Fatalf("stale lock kept once the dead breaker is gone: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(lock))
	if len(entries) != 0 {
		t.Fatalf("left: %v", names(entries))
	}
}
