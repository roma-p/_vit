package fsutil

import (
	"fmt"
	"os"
	"time"
)

// WriteFileAtomic writes to filename via a temp file + sync + rename.
// Concurrent readers never should see partial data since rename is supposed atomic.
// (!! but that is not entrerly true on nfs)
// Creates parent directories if needed.
func WriteFileAtomic(filename string, mode os.FileMode, write func(f *os.File) error) error {
	filename = PathOS(filename)
	dir := DirOS(filename)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("failed to create directory: %w", err)
	}

	tmpPath := PathOS(dir, ".tmp-"+GenerateUID(8))
	tmpFile, err := os.OpenFile(tmpPath, os.O_RDWR|os.O_CREATE, mode)
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}

	if err := write(tmpFile); err != nil {
		tmpFile.Close()
		os.Remove(tmpPath)
		return err
	}

	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("failed to sync temp file: %w", err)
	}

	tmpInfo, err := tmpFile.Stat()
	if err != nil {
		tmpFile.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("failed to stat temp file: %w", err)
	}
	if tmpInfo.Mode().Perm() != mode.Perm() {
		if err := tmpFile.Chmod(mode); err != nil {
			tmpFile.Close()
			os.Remove(tmpPath)
			return fmt.Errorf("failed to chmod temp file: %w", err)
		}
	}
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to close temp file: %w", err)
	}

	if err := renameKnown(tmpPath, filename, tmpInfo); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename temp file: %w", err)
	}

	_ = syncDirOn(dir, tmpInfo)

	return nil
}

// AppendLine durably appends b as a line of an append-only stream (e.g. a JSONL activity log), in one
// write: '\n' + b + '\n'. The leading newline ends a line a crash left torn, so the line appended after
// it stays whole; the empty lines it leaves are for readers to skip.
// not entrely atomic on nfs...
func AppendLine(path string, b []byte) error {
	path = PathOS(path)
	dir := DirOS(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("append: failed to create directory: %w", err)
	}

	_, statErr := os.Stat(path)
	created := IsNotExist(statErr)

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("append: failed to open: %w", err)
	}

	line := make([]byte, 0, len(b)+2) // one write ⇒ the record isn't torn mid-line
	line = append(line, '\n')
	line = append(line, b...)
	line = append(line, '\n')
	if _, err := f.Write(line); err != nil {
		f.Close()
		return fmt.Errorf("append: failed to write: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("append: failed to sync: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("append: failed to close: %w", err)
	}
	if created {
		_ = syncDir(dir) // flush the new dirent so NFS clients see the file
	}
	return nil
}

// RemoveFileAtomic removes a file by first renaming it to a temp name,
// then deleting.
func RemoveFileAtomic(filename string) error {
	filename = PathOS(filename)
	dir := DirOS(filename)
	base := BaseOS(filename)
	tmpFile := PathOS(dir, fmt.Sprintf(".%s.tmp.%d", base, time.Now().UnixNano()))

	if err := renameOnce(filename, tmpFile); err != nil {
		return fmt.Errorf("failed to move file to temp location: %w", err)
	}
	if err := os.Remove(tmpFile); err != nil {
		return fmt.Errorf("failed to remove temp file: %w", err)
	}
	return nil
}

var renameFn = rename

func renameOnce(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	return renameKnown(src, dst, info)
}

// renameKnown renames src, whose identity is srcInfo, to dst. A rename replayed by an NFS client after
// a lost reply fails with ENOENT although it happened: it succeeded when dst is now src's inode.
func renameKnown(src, dst string, srcInfo os.FileInfo) error {
	err := renameFn(src, dst)
	if err == nil || !IsNotExist(err) {
		return err
	}
	if got, serr := os.Lstat(dst); serr == nil && os.SameFile(got, srcInfo) {
		return nil
	}
	return err
}

func syncDirOn(dir string, on os.FileInfo) error {
	if onNetworkFS(dir, on) {
		return nil
	}
	return syncDir(dir)
}

// syncDir syncs a directory to ensure the directory entry
// is persisted to disk (important for NFS).
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
