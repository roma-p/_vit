package fsutil

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"time"

	"vit/internal/types"
)

const (
	LockAcquireTimeout = 60 * time.Second
	LockStaleAfter     = 10 * time.Second
	KeepaliveInterval  = 2 * time.Second
	initialBackoff     = 50 * time.Millisecond
	maxBackoff         = 100 * time.Millisecond
)

// AcquireExclusiveLock acquires an exclusive lock: a unique ticket file hard-linked to the lock name.
// A link replayed by an NFS client after a lost reply fails although it happened: the lock is ours when
// it is the ticket's inode. Returns the lock path for later release via ReleaseExclusiveLock.
func AcquireExclusiveLock(ctx context.Context, lockPath string) (string, error) {
	lock, _, err := acquireLock(ctx, lockPath)
	return lock, err
}

// AcquireExclusiveLockWithKeepalive is AcquireExclusiveLock returning its release as a func.
// Every held lock is kept alive (see keepHeldTicketsAlive).
func AcquireExclusiveLockWithKeepalive(ctx context.Context, lockPath string) (stop func(), err error) {
	lockDir, err := AcquireExclusiveLock(ctx, lockPath)
	if err != nil {
		return nil, err
	}
	return func() { ReleaseExclusiveLock(lockDir) }, nil
}

// ReleaseExclusiveLock releases a lock acquired by AcquireExclusiveLock, unless another process holds it now.
func ReleaseExclusiveLock(lockDir string) {
	recordLockRelease(lockDir)
	ticket, ok := takeTicket(lockDir)
	if !ok || ownsLock(lockDir, ticket) {
		_ = os.Remove(lockDir)
	}
	if ok {
		_ = os.Remove(ticket.path)
	}
}

// HoldsExclusiveLock reports whether this process still holds the lock it acquired at lockDir.
func HoldsExclusiveLock(lockDir string) bool {
	heldTickets.Lock()
	ticket, ok := heldTickets.byLock[lockDir]
	heldTickets.Unlock()
	return ok && ownsLock(lockDir, ticket)
}

// WithExclusiveLock is a wrapper on AcquireExclusiveLock / ReleaseExclusiveLock.
// Acquires the lock, runs the operation, and releases the lock.
func WithExclusiveLock(ctx context.Context, lockPath string, operation func() error) error {
	lockDir, err := AcquireExclusiveLock(ctx, lockPath)
	if err != nil {
		return err
	}
	defer ReleaseExclusiveLock(lockDir)
	return operation()
}

// WaitForLockRelease blocks until no active lock is held at lockPath.
// Returns immediately if the lock doesn't exist.
// Cleans orphaned locks (stale mtime) and returns immediately after cleanup.
func WaitForLockRelease(ctx context.Context, lockPath string) error {
	lockPath = PathOS(lockPath)
	lockDir := lockDirPath(lockPath)

	ctx, cancel := context.WithTimeout(ctx, LockAcquireTimeout)
	defer cancel()

	backoff := initialBackoff
	attempts := 0
	start := time.Now()
	defer func() { recordLockWait(lockPath, "", start, attempts) }()
	for {
		attempts++
		info, err := os.Stat(lockDir)
		if IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to stat lock: %w", err)
		}
		now := NowOn(DirOS(lockDir), info)
		stale := false
		if now.Sub(info.ModTime()) > LockStaleAfter {
			stale, err = IsStaleAt(lockDir, now, LockStaleAfter)
		}
		if IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to stat lock: %w", err)
		}

		if stale {
			removeStaleLock(lockDir, now)
			continue
		}

		select {
		case <-ctx.Done():
			return newErrLockAcquireTimeout(ctx, lockPath, 0)
		case <-time.After(jitter(backoff)):
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

// -- FILE LOCAL -------------------------------------------------------------

func cleanOrphanedLock(lockDir string) {
	info, err := os.Stat(lockDir)
	if err != nil {
		return
	}
	now := NowOn(DirOS(lockDir), info)
	if now.Sub(info.ModTime()) <= LockStaleAfter {
		return
	}
	if stale, _ := IsStaleAt(lockDir, now, LockStaleAfter); !stale {
		return
	}
	removeStaleLock(lockDir, now)
	entries, _ := os.ReadDir(DirOS(lockDir))
	for _, e := range entries {
		t := PathOS(DirOS(lockDir), e.Name())
		if !strings.HasPrefix(e.Name(), BaseOS(lockDir)+".") {
			continue
		}
		if stale, _ := IsStaleAt(t, now, LockStaleAfter); stale {
			_ = os.Remove(t)
		}
	}
}

func acquireLock(ctx context.Context, lockPath string) (string, os.FileInfo, error) {
	lockPath = PathOS(lockPath)
	lock := lockDirPath(lockPath)

	ctx, cancel := context.WithTimeout(ctx, LockAcquireTimeout)
	defer cancel()

	ticket, err := createTicket(lock + "." + GenerateUID(8))
	if err != nil {
		return "", nil, fmt.Errorf("failed to create lock ticket: %w", err)
	}

	backoff := initialBackoff
	attempts := 0
	start := time.Now()
	acquired := ""
	defer func() { recordLockWait(lockPath, acquired, start, attempts) }()

	for {
		attempts++
		if time.Since(ticket.touched) > KeepaliveInterval {
			_ = TouchNow(ticket.path)
			ticket.touched = time.Now()
		}
		if err := linkFn(ticket.path, lock); err == nil || ownsLock(lock, ticket) {
			registerTicket(lock, ticket)
			acquired = lock
			return lock, ticket.id, nil
		}

		cleanOrphanedLock(lock)

		select {
		case <-ctx.Done():
			_ = os.Remove(ticket.path)
			return "", nil, newErrLockAcquireTimeout(ctx, lockPath, attempts)
		case <-time.After(jitter(backoff)):
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

func removeStaleLock(lockDir string, now time.Time) {
	breaker := lockDir + ".break"
	ticket, err := createTicket(breaker + "." + GenerateUID(8))
	if err != nil {
		return
	}
	defer os.Remove(ticket.path)
	if err := linkFn(ticket.path, breaker); err != nil && !ownsLock(breaker, ticket) {
		if stale, _ := IsStaleAt(breaker, now, LockStaleAfter); stale {
			_ = os.Remove(breaker)
		}
		return
	}
	defer func() {
		if ownsLock(breaker, ticket) {
			_ = os.Remove(breaker)
		}
	}()
	if stale, _ := IsStaleAt(lockDir, now, LockStaleAfter); stale {
		_ = os.Remove(lockDir)
	}
}

var linkFn = os.Link

var heldTickets = struct {
	sync.Mutex
	byLock map[string]lockTicket
}{byLock: map[string]lockTicket{}}

type lockTicket struct {
	path    string
	id      os.FileInfo
	touched time.Time
}

var startKeepalive sync.Once

func registerTicket(lock string, ticket lockTicket) {
	heldTickets.Lock()
	heldTickets.byLock[lock] = ticket
	heldTickets.Unlock()
	startKeepalive.Do(func() { go keepHeldTicketsAlive() })
}

func keepHeldTicketsAlive() {
	for range time.Tick(KeepaliveInterval / 2) {
		touchHeldTickets()
	}
}

func touchHeldTickets() {
	heldTickets.Lock()
	var due []string
	for lock, t := range heldTickets.byLock {
		if time.Since(t.touched) >= KeepaliveInterval {
			due = append(due, t.path)
			t.touched = time.Now()
			heldTickets.byLock[lock] = t
		}
	}
	heldTickets.Unlock()
	for _, path := range due {
		_ = TouchNow(path)
	}
}

func takeTicket(lock string) (lockTicket, bool) {
	heldTickets.Lock()
	defer heldTickets.Unlock()
	ticket, ok := heldTickets.byLock[lock]
	delete(heldTickets.byLock, lock)
	return ticket, ok
}

func createTicket(path string) (lockTicket, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if IsNotExist(err) {
		if mkErr := os.MkdirAll(DirOS(path), 0o755); mkErr != nil {
			return lockTicket{}, mkErr
		}
		f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	}
	if err != nil {
		return lockTicket{}, err
	}
	defer f.Close()
	id, err := f.Stat()
	if err != nil {
		os.Remove(path)
		return lockTicket{}, err
	}
	return lockTicket{path: path, id: id, touched: time.Now()}, nil
}

func ownsLock(lock string, ticket lockTicket) bool {
	l, err := os.Stat(lock)
	return err == nil && os.SameFile(l, ticket.id)
}

var (
	ErrLockLost        = errors.New("lock lost")
	ErrConcurrentWrite = errors.New("lock lost during the write")
)

func holdsLock(lockDir string, id os.FileInfo) bool {
	info, err := os.Stat(lockDir)
	return err == nil && os.SameFile(info, id)
}

func jitter(d time.Duration) time.Duration {
	return d/2 + rand.N(d/2+1)
}

func lockDirPath(lockPath string) string {
	dir := DirOS(lockPath)
	base := BaseOS(lockPath)
	return PathOS(dir, "."+base+".lock")
}

func newErrLockAcquireTimeout(ctx context.Context, lockPath string, attempts int) error {
	return types.NewVitError(
		types.ErrLockAcquireTimeout,
		[]string{
			fmt.Sprintf("timeout acquiring lock on %s after %d attempts: %s",
				lockPath, attempts, ctx.Err()),
			"Another instance of vit may be working on the same resource",
		},
		[]any{"path", lockPath, "attempts", attempts},
	)
}
