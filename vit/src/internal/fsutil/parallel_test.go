package fsutil

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestForEachRunsEveryItemAtMostNAtATime(t *testing.T) {
	var running, peak, done atomic.Int32
	items := make([]int, 100)
	err := ForEach(context.Background(), 8, items, func(int) error {
		n := running.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(time.Millisecond)
		running.Add(-1)
		done.Add(1)
		return nil
	})
	if err != nil || done.Load() != 100 || peak.Load() > 8 || peak.Load() < 2 {
		t.Fatalf("err %v, done %d, peak %d", err, done.Load(), peak.Load())
	}
}

func TestForEachStopsAtTheFirstError(t *testing.T) {
	boom := errors.New("boom")
	var started atomic.Int32
	items := make([]int, 1000)
	for i := range items {
		items[i] = i
	}
	err := ForEach(context.Background(), 4, items, func(i int) error {
		started.Add(1)
		if i == 10 {
			return boom
		}
		time.Sleep(time.Millisecond)
		return nil
	})
	if !errors.Is(err, boom) || started.Load() > 100 {
		t.Fatalf("err %v, started %d", err, started.Load())
	}
}

func TestForEachStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := ForEach(ctx, 4, make([]int, 10), func(int) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}
