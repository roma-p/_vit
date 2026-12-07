package fsutil

import (
	"context"
	"fmt"
	"os"
	"slices"
)

// JSONHandlerPool caches JSON file handlers and manages their locks.
// Handlers are reused across calls within the same operation.
// Use one JSONHandlerPool per Operation!
// Use ReleaseAll (typically via defer) to release all locks when done.
type JSONHandlerPool struct {
	data  map[string]*poolEntry
	order []string

	fileWrites      map[string]fileWrite
	fileWritesOrder []string
}

type poolEntry struct {
	jsonhandler AnyJSONHandler
	forWrite    bool
	lockDir     string
	lockID      os.FileInfo
}

// NewJSONHandlerPool init a new pool
func NewJSONHandlerPool() *JSONHandlerPool {
	return &JSONHandlerPool{
		data:       make(map[string]*poolEntry),
		fileWrites: make(map[string]fileWrite),
	}
}

// WriteFileOnFlush holds data to be written at path by the next FlushForWrite, for a file that is not
// a JSON handler of the pool (a big meta document for instance):
//   - nothing is written now: an operation that fails before its flush leaves the file as it was;
//   - FlushForWrite writes these files first, each atomically, then the JSON files: a JSON file never
//     points to one of them before it is written;
//   - no lock is taken on path: the caller holds the lock of the JSON file referencing it;
//   - a second call for the same path replaces the data; the release of the write locks drops them.
func (p *JSONHandlerPool) WriteFileOnFlush(path string, data []byte) {
	p.holdFileWrite(path, fileWrite{data: data})
}

// RemoveFileOnFlush holds the removal of path for the next FlushForWrite, as WriteFileOnFlush holds a
// write: nothing is removed now, and a later WriteFileOnFlush of the same path replaces the removal.
func (p *JSONHandlerPool) RemoveFileOnFlush(path string) {
	p.holdFileWrite(path, fileWrite{remove: true})
}

// FileToFlush returns the data held for path by WriteFileOnFlush, if any: until the flush the file on
// disk is the former one, so an operation reads what it is about to write from here.
func (p *JSONHandlerPool) FileToFlush(path string) ([]byte, bool) {
	held, ok := p.fileWrites[path]
	if !ok || held.remove {
		return nil, false
	}
	return held.data, true
}

// IsRemovedOnFlush tells whether path is held for removal by RemoveFileOnFlush: until the flush it is
// still on disk.
func (p *JSONHandlerPool) IsRemovedOnFlush(path string) bool {
	held, ok := p.fileWrites[path]
	return ok && held.remove
}

// ResolveHandler returns a typed JSON handler for the given path, caching and
// reusing entries across calls in the same pool.
//
// Behavior:
//
//   - If the entry is cached at a sufficient lock level (forWrite >= requested),
//     the cached handler is returned.
//
//   - If cached as read but write is requested, the entry is escalated: the
//     lock is acquired, the file is re-read from disk (to prevent stale data)
//
//   - If not cached: acquires lock if forWrite,
//     -- if no initData: reads the file to populate data
//     -- if initData: use them to populate .Data (even if the file exists)
//     -- if file not exist and initData is null: return an error
func ResolveHandler[T any](
	ctx context.Context,
	pool *JSONHandlerPool,
	path string,
	forWrite bool,
	initData *T,
) (*JSONHandler[T], error) {
	if existing, ok := pool.data[path]; ok {
		jsonhandler, ok := existing.jsonhandler.(*JSONHandler[T])
		if !ok {
			return nil, fmt.Errorf("handler for %s has wrong type", path)
		}

		if forWrite && !existing.forWrite {
			lockDir, lockID, err := acquireLock(ctx, path)
			if err != nil {
				return nil, err
			}
			if err := jsonhandler.Read(); err != nil {
				ReleaseExclusiveLock(lockDir)
				return nil, fmt.Errorf("re-read on escalation failed for %s: %w", path, err)
			}
			existing.forWrite = true
			existing.lockDir = lockDir
			existing.lockID = lockID
			pool.order = append(pool.order, path)
		}

		return jsonhandler, nil
	}

	return addHandler(ctx, pool, path, forWrite, initData)
}

// FlushForWrite write all the json handler hold with Write privilege
// in the order they acquire the write privilege
// (either when its resolved with write priv or permission escalated)
// ideally, the only way to write db is using this.
func (p *JSONHandlerPool) FlushForWrite() error {
	if path, lost := p.lostLock(); lost {
		return fmt.Errorf("flush write failed for %s: %w", path, ErrLockLost)
	}
	for _, path := range p.fileWritesOrder {
		if err := p.fileWrites[path].apply(path); err != nil {
			return fmt.Errorf("flush write failed for %s: %w", path, err)
		}
	}
	for _, path := range p.order {
		entry, ok := p.data[path]
		if !ok || !entry.forWrite {
			continue
		}
		if err := entry.jsonhandler.Write(); err != nil {
			return fmt.Errorf("flush write failed for %s: %w", path, err)
		}
	}
	if path, lost := p.lostLock(); lost {
		return fmt.Errorf("flush wrote %s: %w", path, ErrConcurrentWrite)
	}
	return nil
}

// Holds tells whether the pool holds a handler for path: a file the operation created is held before
// it is on disk.
func (p *JSONHandlerPool) Holds(path string) bool {
	_, ok := p.data[path]
	return ok
}

// ChangedFiles returns the files the next FlushForWrite will write or remove: the files held by
// WriteFileOnFlush and RemoveFileOnFlush, then the JSON files resolved for write whose data changed, in
// the order they are written.
func (p *JSONHandlerPool) ChangedFiles() ([]string, error) {
	changed := slices.Clone(p.fileWritesOrder)
	for _, path := range p.order {
		entry, ok := p.data[path]
		if !ok || !entry.forWrite {
			continue
		}
		isChanged, err := entry.jsonhandler.Changed()
		if err != nil {
			return nil, fmt.Errorf("could not tell whether %s changed: %w", path, err)
		}
		if !isChanged {
			continue
		}
		changed = append(changed, path)
	}
	return changed, nil
}

func (p *JSONHandlerPool) lostLock() (string, bool) {
	for _, path := range p.order {
		entry, ok := p.data[path]
		if ok && entry.forWrite && !holdsLock(entry.lockDir, entry.lockID) {
			return path, true
		}
	}
	return "", false
}

// ReleaseWriteLocks releases the locks of the flushed write entries, which stay cached for reads.
func (p *JSONHandlerPool) ReleaseWriteLocks() {
	for _, path := range p.order {
		entry, ok := p.data[path]
		if !ok || !entry.forWrite {
			continue
		}
		ReleaseExclusiveLock(entry.lockDir)
		entry.forWrite, entry.lockDir, entry.lockID = false, "", nil
	}
	p.order = nil
	p.clearFileWrites()
}

// Release releases a single entry and its lock. No-op if not cached.
func (p *JSONHandlerPool) Release(path string) {
	entry, ok := p.data[path]
	if !ok {
		return
	}
	if entry.lockDir != "" {
		ReleaseExclusiveLock(entry.lockDir)
	}
	delete(p.data, path)
}

func (p *JSONHandlerPool) DropReadCache() {
	for path, entry := range p.data {
		if !entry.forWrite {
			delete(p.data, path)
		}
	}
}

// ReleaseAll releases every cached entry. Intended for defer at the
// top of an operation. Safe to call multiple times.
func (p *JSONHandlerPool) ReleaseAll() {
	for _, entry := range p.data {
		if entry.lockDir != "" {
			ReleaseExclusiveLock(entry.lockDir)
		}
	}
	p.data = make(map[string]*poolEntry)
	p.order = nil
	p.clearFileWrites()
}

// ListJSONPath list path to all json handler in the pool (either read or write)
func (p *JSONHandlerPool) ListJSONPath() []string {
	ret := []string{}
	for i := range p.data {
		ret = append(ret, i)
	}
	return ret
}

// -- FILE LOCAL -------------------------------------------------------------

func (p *JSONHandlerPool) holdFileWrite(path string, w fileWrite) {
	if _, ok := p.fileWrites[path]; !ok {
		p.fileWritesOrder = append(p.fileWritesOrder, path)
	}
	p.fileWrites[path] = w
}

func (p *JSONHandlerPool) clearFileWrites() {
	p.fileWrites = make(map[string]fileWrite)
	p.fileWritesOrder = nil
}

// fileWrite is a file held for the flush: data to write, or a removal.
type fileWrite struct {
	data   []byte
	remove bool
}

func (w fileWrite) apply(path string) error {
	if w.remove {
		err := os.Remove(path)
		if IsNotExist(err) {
			return nil
		}
		return err
	}
	return WriteFileAtomic(path, 0o644, func(f *os.File) error {
		_, err := f.Write(w.data)
		return err
	})
}

func addHandler[T any](
	ctx context.Context,
	pool *JSONHandlerPool,
	path string,
	forWrite bool,
	initData *T,
) (*JSONHandler[T], error) {
	entry := poolEntry{forWrite: forWrite}

	if forWrite {
		lockDir, lockID, err := acquireLock(ctx, path)
		if err != nil {
			return nil, err
		}
		entry.lockDir = lockDir
		entry.lockID = lockID
	}

	handler, err := NewJSONHandlerFromFile[T](path)
	if err != nil {
		if initData == nil {
			if entry.lockDir != "" {
				ReleaseExclusiveLock(entry.lockDir)
			}
			return nil, err
		}
		handler = NewJSONHandlerFromPath(path, initData)
	}

	entry.jsonhandler = handler
	pool.data[path] = &entry
	if forWrite {
		pool.order = append(pool.order, path)
	}
	return handler, nil
}
