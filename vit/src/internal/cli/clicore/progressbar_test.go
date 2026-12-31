package clicore

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"vit/internal/types"
)

// syncBuffer is a thread-safe buffer for testing
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (n int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A copy alone draws its files and the one being copied, then its completion line.
func TestProgressDisplay_aCopyAlone(t *testing.T) {
	var buf syncBuffer
	d := newProgressDisplay(&buf)
	d.start("", "Copying", 2)
	d.update("", "big.bin", 1000, 500)
	time.Sleep(150 * time.Millisecond)
	d.update("", "big.bin", 1000, 1000)
	d.update("", "small.bin", 10, 10)
	d.finish("")

	out := buf.String()
	for _, want := range []string{"Copying [", "big.bin [", "✓ Copying: 2/2 items completed"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
}

// A plan draws one line: the operation going on and its rank, then its copy; a copy ending in it leaves no
// completion line, the plan's ends the drawing.
func TestProgressDisplay_aPlanOnOneLine(t *testing.T) {
	var buf syncBuffer
	d := newProgressDisplay(&buf)
	d.start(types.ProgressScopePlan, "Plan", 3)
	d.update(types.ProgressScopePlan, "add", 1, 0)
	d.start("", "Copying", 4)
	d.update("", "scene.ma", 100, 50)
	time.Sleep(150 * time.Millisecond)
	d.update("", "scene.ma", 100, 100)
	d.finish("")
	d.update(types.ProgressScopePlan, "add", 1, 1)
	d.update(types.ProgressScopePlan, "source-add", 1, 0)
	time.Sleep(150 * time.Millisecond)
	d.update(types.ProgressScopePlan, "source-add", 1, 1)
	d.update(types.ProgressScopePlan, "product-add", 1, 0)
	d.update(types.ProgressScopePlan, "product-add", 1, 1)
	d.finish(types.ProgressScopePlan)

	out := buf.String()
	for _, want := range []string{"[1/3 add] Copying [", "scene.ma", "[2/3 source-add]", "✓ Plan: 3/3 operations completed"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in %q", want, out)
		}
	}
	for _, unwanted := range []string{"✓ Copying", "\n[", "Plan ["} {
		if strings.Contains(out, unwanted) {
			t.Errorf("%q in %q", unwanted, out)
		}
	}
}

// Updates from many goroutines count every item.
func TestProgressDisplay_concurrentUpdates(t *testing.T) {
	var buf syncBuffer
	d := newProgressDisplay(&buf)
	d.start("", "Copying", 100)
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 10 {
				d.update("", "file.txt", 100, 100)
			}
		}()
	}
	wg.Wait()
	d.mu.Lock()
	completed := d.copy.completed
	d.mu.Unlock()
	d.finish("")
	if completed != 100 {
		t.Errorf("%d items completed, want 100", completed)
	}
}
