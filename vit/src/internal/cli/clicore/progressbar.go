package clicore

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"vit/internal/types"
)

// progressDisplay draws a command's progress on stderr: the copy of an operation (its files, and the one
// being copied); in a plan of several operations, on one line, prefixed by the operation going on and its
// rank ([2/3 source-add]).
type progressDisplay struct {
	mu      sync.Mutex
	stderr  io.Writer
	plan    *progressCount
	planOp  string
	copy    *progressCount
	current progressItemState
	drawn   int
	stop    chan struct{}
	stopped sync.WaitGroup
}

type progressCount struct {
	operation string
	total     int
	completed int
}

type progressItemState struct {
	name string
	size int64
	done int64
}

func newProgressDisplay(stderr io.Writer) *progressDisplay {
	return &progressDisplay{stderr: stderr}
}

// start begins the progress of a scope, and the drawing if it is not going on.
func (d *progressDisplay) start(scope types.ProgressScope, operation string, total int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := &progressCount{operation: operation, total: total}
	if scope == types.ProgressScopePlan {
		d.plan = count
	} else {
		d.copy = count
		d.current = progressItemState{}
	}
	if d.stop != nil {
		return
	}
	d.stop = make(chan struct{})
	d.stopped.Add(1)
	go d.loop(d.stop)
}

// update records an item of a scope: done when done reaches its size.
func (d *progressDisplay) update(scope types.ProgressScope, name string, size, done int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	count := d.copy
	if scope == types.ProgressScopePlan {
		count = d.plan
	}
	if count == nil {
		return
	}
	if done < size {
		if scope == types.ProgressScopePlan {
			d.planOp = name
			return
		}
		d.current = progressItemState{name: name, size: size, done: done}
		return
	}
	count.completed++
	if scope != types.ProgressScopePlan {
		d.current = progressItemState{}
	}
}

// finish ends the progress of a scope: a copy under a plan only leaves the drawing, the last one going
// on ends it with its completion line.
func (d *progressDisplay) finish(scope types.ProgressScope) {
	d.mu.Lock()
	var ended *progressCount
	if scope == types.ProgressScopePlan {
		ended, d.plan, d.planOp = d.plan, nil, ""
	} else {
		ended, d.copy = d.copy, nil
		d.current = progressItemState{}
	}
	isLast := d.plan == nil && d.copy == nil
	stop := d.stop
	if isLast {
		d.stop = nil
	}
	d.mu.Unlock()
	if !isLast || stop == nil {
		return
	}
	close(stop)
	d.stopped.Wait()

	d.mu.Lock()
	defer d.mu.Unlock()
	d.draw(nil)
	if ended != nil {
		fmt.Fprintf(d.stderr, "\r\033[K✓ %s: %d/%d %s completed\n", ended.operation, ended.completed, ended.total, unitOf(scope))
	}
}

func (d *progressDisplay) loop(stop chan struct{}) {
	defer d.stopped.Done()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			d.mu.Lock()
			d.draw(d.lines())
			d.mu.Unlock()
		}
	}
}

// lines are, in a plan, one line: the operation going on, then its copy and the file being copied; out of
// a plan, the copy, then the file being copied.
func (d *progressDisplay) lines() []string {
	isFileGoingOn := d.current.name != "" && d.current.size > 0
	if d.plan != nil {
		rank := min(d.plan.completed+1, d.plan.total)
		line := fmt.Sprintf("[%d/%d %s]", rank, d.plan.total, d.planOp)
		if d.copy != nil {
			line += " " + countLine(d.copy, unitOf(""))
		}
		if d.copy != nil && isFileGoingOn {
			line += "  " + d.current.name
		}
		return []string{line}
	}
	if d.copy == nil {
		return nil
	}
	out := []string{countLine(d.copy, unitOf(""))}
	if isFileGoingOn {
		percent := float64(d.current.done) / float64(d.current.size) * 100
		out = append(out, fmt.Sprintf("  %s [%s] %.0f%%", d.current.name, bar(percent), percent))
	}
	return out
}

// draw replaces the lines drawn last with lines, the cursor left on the first.
func (d *progressDisplay) draw(lines []string) {
	n := max(len(lines), d.drawn)
	if n == 0 {
		return
	}
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("\r\033[K")
		if i < len(lines) {
			b.WriteString(lines[i])
		}
	}
	if n > 1 {
		fmt.Fprintf(&b, "\033[%dA", n-1)
	}
	fmt.Fprint(d.stderr, b.String())
	d.drawn = len(lines)
}

func countLine(c *progressCount, unit string) string {
	var percent float64
	if c.total > 0 {
		percent = float64(c.completed) / float64(c.total) * 100
	}
	return fmt.Sprintf("%s [%s] %.0f%% (%d/%d %s)", c.operation, bar(percent), percent, c.completed, c.total, unit)
}

func bar(percent float64) string {
	const width = 20
	filled := min(width, max(0, int(percent/100*width)))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func unitOf(scope types.ProgressScope) string {
	if scope == types.ProgressScopePlan {
		return "operations"
	}
	return "items"
}
