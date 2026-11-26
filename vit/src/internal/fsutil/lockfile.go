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
	KeepaliveInterval  = 2 * time.Second
	initialBackoff     = 50 * time.Millisecond
	maxBackoff         = 100 * time.Millisecond
)

// AcquireExclusiveLock acquires an exclusive lock: a unique ticket file hard-linked to the lock name.
// A link replayed by an NFS client after a lost reply fails although it happened: the lock is ours when
// it is the ticket's inode. Returns the lock path for later release via ReleaseExclusiveLock.
func AcquireExclusiveLock(ctx context.Context, lockPath string) (string, error) {
	lockPath = PathOS(lockPath)
	lock := lockDirPath(lockPath)

	ctx, cancel := context.WithTimeout(ctx, LockAcquireTimeout)
	defer cancel()

	cleanOrphanedLock(lock)
	ticket := lock + "." + GenerateUID(8)
	if err := createTicket(ticket); err != nil {
		return "", fmt.Errorf("failed to create lock ticket: %w", err)
	}

	backoff := initialBackoff
	attempts := 0
	start := time.Now()
	touched := start
	acquired := ""
	defer func() { recordLockWait(lockPath, acquired, start, attempts) }()

	for {
		attempts++
		if time.Since(touched) > KeepaliveInterval {
			_ = TouchNow(ticket)
			touched = time.Now()
		}
		if err := linkFn(ticket, lock); err == nil || ownsLock(lock, ticket) {
			registerTicket(lock, ticket)
			acquired = lock
			return lock, nil
		}

		cleanOrphanedLock(lock)

		select {
		case <-ctx.Done():
			_ = os.Remove(ticket)
			return "", newErrLockAcquireTimeout(ctx, lockPath, attempts)
		case <-time.After(jitter(backoff)):
			backoff = min(backoff*2, maxBackoff)
		}
	}
}

// AcquireExclusiveLockWithKeepalive is like AcquireExclusiveLock but spawns a
// goroutine that periodically touches the lock directory to prevent orphan cleanup.
// Use this for long-running operations (file copies, transactions).
// The returned stop function stops the keepalive and releases the lock.
func AcquireExclusiveLockWithKeepalive(ctx context.Context, lockPath string) (stop func(), err error) {
	lockDir, err := AcquireExclusiveLock(ctx, lockPath)
	if err != nil {
		return nil, err
	}

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(KeepaliveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-ticker.C:
				_ = TouchNow(lockDir)
			}
		}
	}()

	return func() {
		close(done)
		ReleaseExclusiveLock(lockDir)
	}, nil
}

// ReleaseExclusiveLock releases a lock acquired by AcquireExclusiveLock, unless another process holds it now.
func ReleaseExclusiveLock(lockDir string) {
	recordLockRelease(lockDir)
	ticket := takeTicket(lockDir)
	if ticket == "" || ownsLock(lockDir, ticket) {
		_ = os.Remove(lockDir)
	}
	if ticket != "" {
		_ = os.Remove(ticket)
	}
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
		now := NowAt(DirOS(lockDir))
		stale := false
		if now.Sub(info.ModTime()) > LockAcquireTimeout {
			stale, err = IsStaleAt(lockDir, now, LockAcquireTimeout)
		}
		if IsNotExist(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to stat lock: %w", err)
		}

		// Orphaned lock — clean it and we're done.
		if stale {
			_ = os.Remove(lockDir)
			return nil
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
	now := NowAt(DirOS(lockDir))
	if now.Sub(info.ModTime()) <= LockAcquireTimeout {
		return
	}
	if stale, _ := IsStaleAt(lockDir, now, LockAcquireTimeout); !stale {
		return
	}
	_ = os.Remove(lockDir)
	entries, _ := os.ReadDir(DirOS(lockDir))
	for _, e := range entries {
		t := PathOS(DirOS(lockDir), e.Name())
		if !strings.HasPrefix(e.Name(), BaseOS(lockDir)+".") {
			continue
		}
		if stale, _ := IsStaleAt(t, now, LockAcquireTimeout); stale {
			_ = os.Remove(t)
		}
	}
}

var linkFn = os.Link

var heldTickets = struct {
	sync.Mutex
	byLock map[string]string
}{byLock: map[string]string{}}

func registerTicket(lock, ticket string) {
	heldTickets.Lock()
	defer heldTickets.Unlock()
	heldTickets.byLock[lock] = ticket
}

func takeTicket(lock string) string {
	heldTickets.Lock()
	defer heldTickets.Unlock()
	ticket := heldTickets.byLock[lock]
	delete(heldTickets.byLock, lock)
	return ticket
}

func createTicket(ticket string) error {
	f, err := os.OpenFile(ticket, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if IsNotExist(err) {
		if mkErr := os.MkdirAll(DirOS(ticket), 0o755); mkErr != nil {
			return mkErr
		}
		f, err = os.OpenFile(ticket, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	}
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func ownsLock(lock, ticket string) bool {
	l, err := os.Stat(lock)
	if err != nil {
		return false
	}
	t, err := os.Stat(ticket)
	return err == nil && os.SameFile(l, t)
}

var (
	ErrLockLost        = errors.New("lock lost")
	ErrConcurrentWrite = errors.New("lock lost during the write")
)

func acquireOwnedLock(ctx context.Context, path string) (string, os.FileInfo, error) {
	lockDir, err := AcquireExclusiveLock(ctx, path)
	if err != nil {
		return "", nil, err
	}
	lockID, err := os.Stat(lockDir)
	if err != nil {
		ReleaseExclusiveLock(lockDir)
		return "", nil, err
	}
	return lockDir, lockID, nil
}

func holdsLock(lockDir string, id os.FileInfo) bool {
	info, err := os.Stat(lockDir)
	return err == nil && os.SameFile(info, id)
}

func releaseOwnedLock(lockDir string, id os.FileInfo) {
	if holdsLock(lockDir, id) {
		ReleaseExclusiveLock(lockDir)
	}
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
