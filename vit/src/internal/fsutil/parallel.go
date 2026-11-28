package fsutil

import (
	"context"
	"os"
	"strconv"
	"sync"
)

// IOWorkers is how many independent file operations run at a time: on a network filesystem each one
// waits on round trips, so running them together hides the latency. VIT_IO_WORKERS overrides it.
var IOWorkers = ioWorkers(os.Getenv("VIT_IO_WORKERS"))

func ioWorkers(env string) int {
	if n, err := strconv.Atoi(env); err == nil && n > 0 {
		return n
	}
	return 32
}

// ForEach runs fn on every item, at most n at a time. It stops starting new ones at the first error or
// when ctx is done, and returns that error.
func ForEach[T any](ctx context.Context, n int, items []T, fn func(T) error) error {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		first error
	)
	fail := func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if first == nil {
			first = err
		}
	}
	failed := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return first != nil
	}
	slots := make(chan struct{}, max(1, n))
	for _, item := range items {
		if err := ctx.Err(); err != nil {
			fail(err)
			break
		}
		if failed() {
			break
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			if err := fn(item); err != nil {
				fail(err)
			}
		}()
	}
	wg.Wait()
	return first
}

// Indices is 0..n-1, to ForEach over positions.
func Indices(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
