package fsutil

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// JSONHandler is a wrapper around JSON operation
// but Writing / Reading concurrency not handled! (see fsutil.lockfile.go for this)
type JSONHandler[T any] struct {
	Filepath string
	Data     *T

	onDisk    [sha256.Size]byte
	hasOnDisk bool
}

// FilePath returns the file path of the handler.
func (j *JSONHandler[T]) FilePath() string {
	return j.Filepath
}

// AnyJSONHandler is the type-erased interface for JSONHandler[T].
// Use it when you need to hold handlers of different T in the same data structure
// that is the case for: JSONHandlerPool
// !!! Typed access to .Data requires asserting back to the correct *JSONHandler[T].
type AnyJSONHandler interface {
	FilePath() string
	Read() error
	Write() error
	Changed() (bool, error)
}

// NewJSONHandlerFromFile loads a JSON file from disk into a new handler.
func NewJSONHandlerFromFile[T any](filepath string) (*JSONHandler[T], error) {
	h := &JSONHandler[T]{Filepath: filepath}
	if err := h.Read(); err != nil {
		return nil, err
	}
	return h, nil
}

// NewJSONHandlerFromPath creates a new handler for a given path and sets its internal data.
// will not read disk.
func NewJSONHandlerFromPath[T any](filepath string, data *T) *JSONHandler[T] {
	return &JSONHandler[T]{
		Filepath: filepath,
		Data:     data,
	}
}

// Write writes the handler's data to disk atomically (temp file + rename)
// so concurrent readers never see partial data. Data encoding to the bytes last read or written is not
// written again.
// Caller is responsible for holding the write lock (via JSONHandlerPool).
// Creates parent directories if they don't exist.
func (j *JSONHandler[T]) Write() error {
	b, sum, changed, err := j.encodeChange()
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if err := WriteFileAtomic(j.Filepath, 0o644, func(f *os.File) error {
		_, err := f.Write(b)
		return err
	}); err != nil {
		return err
	}
	j.onDisk, j.hasOnDisk = sum, true
	return nil
}

// Changed tells whether Write would write: the data does not encode to the bytes last read or written.
func (j *JSONHandler[T]) Changed() (bool, error) {
	_, _, changed, err := j.encodeChange()
	return changed, err
}

// Read loads the JSON file from disk into the handler's Data field.
func (j *JSONHandler[T]) Read() error {
	data, raw, err := jsonRead[T](j.Filepath)
	if err != nil {
		return err
	}
	j.Data = data
	j.onDisk, j.hasOnDisk = sha256.Sum256(raw), true
	return nil
}

const (
	jsonReadMaxRetries = 3
	jsonReadRetryDelay = 100 * time.Millisecond
)

func jsonRead[T any](filename string) (*T, []byte, error) {
	var lastErr error
	for attempt := range jsonReadMaxRetries {
		data, raw, err := jsonReadOnce[T](filename)
		if err == nil {
			return data, raw, nil
		}
		// Only retry on decode errors (likely a concurrent write mid-rename).
		// File-not-found or permission errors won't resolve with a retry.
		if !isDecodeError(err) {
			return nil, nil, err
		}
		lastErr = err
		if attempt < jsonReadMaxRetries-1 {
			time.Sleep(jsonReadRetryDelay)
		}
	}
	return nil, nil, fmt.Errorf("failed to read JSON after %d attempts: %w", jsonReadMaxRetries, lastErr)
}

// ReadJSON reads a JSON file and tells its size: a cache bounded by the size of what it keeps needs it.
func ReadJSON[T any](path string) (*T, int64, error) {
	data, raw, err := jsonRead[T](path)
	if err != nil {
		return nil, 0, err
	}
	return data, int64(len(raw)), nil
}

// ReadJSONConfirmed reads a JSON file with NewJSONHandlerFromFile, retrying a failure NFS may only show
// for a moment (a lookup missing a file another client is replacing, or just created): a file still
// missing after the tries is reported absent, nil and no error. Before each retry its directory is
// opened: NFS then revalidates it, and drops a missing name it kept in cache.
func ReadJSONConfirmed[T any](path string, tries int) (*T, error) {
	var data *T
	isRetry := false
	err := RetryRead(tries, func() error {
		if isRetry {
			revalidateDir(DirOS(path))
		}
		isRetry = true
		h, rerr := NewJSONHandlerFromFile[T](path)
		if rerr == nil {
			data = h.Data
		}
		return rerr
	})
	if IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// RetryRead runs read up to tries times while it fails on a missing file or a transient error, with a
// growing pause between tries.
func RetryRead(tries int, read func() error) error {
	var err error
	for attempt := range tries {
		if attempt > 0 {
			time.Sleep(time.Duration(20*attempt*attempt) * time.Millisecond)
		}
		err = read()
		isRetryable := IsNotExist(err) || IsTransient(err)
		if err == nil || !isRetryable {
			return err
		}
	}
	return err
}

// -- FILE LOCAL -------------------------------------------------------------

func (j *JSONHandler[T]) encodeChange() ([]byte, [sha256.Size]byte, bool, error) {
	b, err := jsonEncode(j.Data)
	if err != nil {
		return nil, [sha256.Size]byte{}, false, err
	}
	sum := sha256.Sum256(b)
	isUnchanged := j.hasOnDisk && sum == j.onDisk
	return b, sum, !isUnchanged, nil
}

func jsonReadOnce[T any](filename string) (*T, []byte, error) {
	raw, err := os.ReadFile(filename)
	if err != nil {
		return nil, nil, err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()

	var data T
	if err := decoder.Decode(&data); err != nil {
		return nil, nil, &jsonDecodeError{filename: filename, err: err}
	}
	return &data, raw, nil
}

type jsonDecodeError struct {
	filename string
	err      error
}

func (e *jsonDecodeError) Error() string {
	return fmt.Sprintf("failed to decode JSON %s: %s", e.filename, e.err)
}

func (e *jsonDecodeError) Unwrap() error {
	return e.err
}

func isDecodeError(err error) bool {
	_, ok := err.(*jsonDecodeError)
	return ok
}

func jsonEncode[T any](data *T) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(data); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// revalidateDir opens and closes dir: on NFS, opening a directory revalidates its attributes, so a name
// created since by another client is no longer seen missing from a stale cache. Best effort.
func revalidateDir(dir string) {
	f, err := os.Open(dir)
	if err == nil {
		_ = f.Close()
	}
}
