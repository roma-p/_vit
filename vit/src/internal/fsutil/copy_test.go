package fsutil

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	testutils "vit/internal/testhelpers"

	"vit/internal/types"
)

// testProgressWriter records all progress events for assertions.
type testProgressWriter struct {
	mu        sync.Mutex
	inited    bool
	operation string
	updates   []types.ProgressItem
	closed    bool
	success   bool
}

func (w *testProgressWriter) InitProgress(m types.ProgressManifest) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inited = true
	w.operation = m.Operation
}

func (w *testProgressWriter) UpdateProgress(item types.ProgressItem) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.updates = append(w.updates, item)
}

func (w *testProgressWriter) CloseProgress(f types.ProgressFinish) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	w.success = f.Status
}

// dirStat walks src and returns its DirStat (fails the test on error).
func dirStat(t *testing.T, src string) *types.DirStat {
	t.Helper()
	ds, err := NewDirStatFromDir(context.Background(), src, nil)
	testutils.AssertNoError(t, err)
	return ds
}

// copyFilesOne is a single-request CopyFiles, convenient for tests.
func copyFilesOne(ctx context.Context, dst string, src *types.DirStat, p *CopyProgress) error {
	return CopyFiles(ctx, p, []types.CopyFilesRequest{{DstRoot: dst, Src: []*types.DirStat{src}}})
}

func TestCopyFiles_Basic(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	dstDir := filepath.Join(tmpDir, "dst")

	os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755)
	testutils.CreateFile(t, filepath.Join(srcDir, "a.txt"), "file a")
	testutils.CreateFile(t, filepath.Join(srcDir, "sub", "b.txt"), "file b")

	pw := &testProgressWriter{}
	err := copyFilesOne(context.Background(), dstDir, dirStat(t, srcDir), NewCopyProgress(pw))
	testutils.AssertNoError(t, err)

	content, err := os.ReadFile(filepath.Join(dstDir, "a.txt"))
	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, string(content), "file a")

	content, err = os.ReadFile(filepath.Join(dstDir, "sub", "b.txt"))
	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, string(content), "file b")

	// Progress was used
	testutils.AssertTrue(t, pw.inited)
	testutils.AssertEqual(t, pw.operation, "Copying")
	testutils.AssertTrue(t, len(pw.updates) > 0)
	testutils.AssertTrue(t, pw.closed)
	testutils.AssertTrue(t, pw.success)

	// Lock dir cleaned up
	testutils.AssertNotExists(t, filepath.Join(tmpDir, ".dst.lock"))
}

func TestCopyFiles_PreservesFilePermissions(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	dstDir := filepath.Join(tmpDir, "dst")
	os.MkdirAll(srcDir, 0o755)

	script := filepath.Join(srcDir, "script.sh")
	testutils.CreateFile(t, script, "#!/bin/bash")
	os.Chmod(script, 0o755)

	err := copyFilesOne(context.Background(), dstDir, dirStat(t, srcDir), NewCopyProgress(&testProgressWriter{}))
	testutils.AssertNoError(t, err)

	info, err := os.Stat(filepath.Join(dstDir, "script.sh"))
	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, info.Mode().Perm(), os.FileMode(0o755))
}

func TestCopyFiles_SrcFileMissing(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	// A DirStat that references a file which doesn't exist on disk.
	ds := types.NewDirStat(filepath.Join(tmpDir, "src"))
	ds.Data["ghost.txt"] = types.FileStat{Size: 3}

	err := copyFilesOne(context.Background(), filepath.Join(tmpDir, "dst"), ds, NewCopyProgress(&testProgressWriter{}))
	testutils.AssertError(t, err)
}

func TestCopyFiles_LargeFile(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	dstDir := filepath.Join(tmpDir, "dst")
	os.MkdirAll(srcDir, 0o755)

	data := make([]byte, 1024*1024) // 1MB
	for i := range data {
		data[i] = byte(i % 256)
	}
	os.WriteFile(filepath.Join(srcDir, "large.bin"), data, 0o644)

	pw := &testProgressWriter{}
	err := copyFilesOne(context.Background(), dstDir, dirStat(t, srcDir), NewCopyProgress(pw))
	testutils.AssertNoError(t, err)

	copied, err := os.ReadFile(filepath.Join(dstDir, "large.bin"))
	testutils.AssertNoError(t, err)
	testutils.AssertEqual(t, len(copied), len(data))

	// Multiple progress updates, last one cumulative to file size.
	testutils.AssertTrue(t, len(pw.updates) > 1)
	lastUpdate := pw.updates[len(pw.updates)-1]
	testutils.AssertEqual(t, lastUpdate.Done, 1024*1024)
}

func TestCopyFiles_ProgressTracksEachFile(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	dstDir := filepath.Join(tmpDir, "dst")
	os.MkdirAll(srcDir, 0o755)
	testutils.CreateFile(t, filepath.Join(srcDir, "alpha.txt"), "aaa")
	testutils.CreateFile(t, filepath.Join(srcDir, "beta.txt"), "bbb")

	pw := &testProgressWriter{}
	err := copyFilesOne(context.Background(), dstDir, dirStat(t, srcDir), NewCopyProgress(pw))
	testutils.AssertNoError(t, err)

	names := make(map[string]bool)
	for _, u := range pw.updates {
		names[u.Name] = true
	}
	testutils.AssertTrue(t, names["alpha.txt"])
	testutils.AssertTrue(t, names["beta.txt"])
}

func TestCopyFiles_Cancelled(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	dstDir := filepath.Join(tmpDir, "dst")
	os.MkdirAll(srcDir, 0o755)
	testutils.CreateFile(t, filepath.Join(srcDir, "a.txt"), "data")

	ds := dirStat(t, srcDir)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled

	err := copyFilesOne(ctx, dstDir, ds, NewCopyProgress(&testProgressWriter{}))
	testutils.AssertError(t, err)
}

func TestCopyFiles_MultiRequestSingleProgress(t *testing.T) {
	tmpDir, cleanup := testutils.TempDir(t, "copy-test-*")
	defer cleanup()

	srcDir := filepath.Join(tmpDir, "src")
	os.MkdirAll(srcDir, 0o755)
	testutils.CreateFile(t, filepath.Join(srcDir, "a.txt"), "aaa")

	ds := dirStat(t, srcDir)
	dstA := filepath.Join(tmpDir, "dstA")
	dstB := filepath.Join(tmpDir, "dstB")

	pw := &testProgressWriter{}
	err := CopyFiles(context.Background(), NewCopyProgress(pw), []types.CopyFilesRequest{
		{DstRoot: dstA, Src: []*types.DirStat{ds}},
		{DstRoot: dstB, Src: []*types.DirStat{ds}},
	})
	testutils.AssertNoError(t, err)

	// Both destinations produced.
	testutils.AssertExists(t, filepath.Join(dstA, "a.txt"))
	testutils.AssertExists(t, filepath.Join(dstB, "a.txt"))

	// Exactly one progress session for the whole batch.
	testutils.AssertTrue(t, pw.inited)
	testutils.AssertTrue(t, pw.closed)
	testutils.AssertTrue(t, pw.success)
}

type countingProgress struct {
	mu   sync.Mutex
	done int
}

func (c *countingProgress) InitProgress(types.ProgressManifest) {}
func (c *countingProgress) CloseProgress(types.ProgressFinish)  {}
func (c *countingProgress) UpdateProgress(item types.ProgressItem) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if item.Done >= item.Size {
		c.done++
	}
}

func TestManyFilesAreCopiedWhole(t *testing.T) {
	src, dst := t.TempDir(), filepath.Join(t.TempDir(), "copy")
	ds := types.NewDirStat(src)
	for i := range 500 {
		rel := fmt.Sprintf("d%d/e%d/f%03d", i%5, i%3, i)
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte{byte(i)}, i*37)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		ds.Data[filepath.ToSlash(rel)] = types.FileStat{Size: int64(len(data))}
	}
	progress := &countingProgress{}

	if err := CopyFiles(context.Background(), NewCopyProgress(progress), []types.CopyFilesRequest{{DstRoot: dst, Src: []*types.DirStat{ds}}}); err != nil {
		t.Fatal(err)
	}
	for rel := range ds.Data {
		want, _ := os.ReadFile(filepath.Join(src, rel))
		got, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: copy differs (%v)", rel, err)
		}
	}
	if progress.done != 500 {
		t.Fatalf("progress counted %d files done, want 500", progress.done)
	}
}

func TestCopyWavesRunIndependentCopiesSideBySide(t *testing.T) {
	req := func(dst string, srcs ...string) types.CopyFilesRequest {
		r := types.CopyFilesRequest{DstRoot: dst}
		for _, s := range srcs {
			r.Src = append(r.Src, &types.DirStat{RootAbsPath: s})
		}
		return r
	}
	requests := []types.CopyFilesRequest{
		req("/r/blob/beauty/c1", "/r/ws/beauty"),
		req("/r/blob/spec/c1", "/r/ws/spec"),
		req("/r/blob/beauty/branch", "/r/blob/beauty/c1"),
		req("/r/ws/spec", "/r/elsewhere"),
		req("/r/blob/beauty/c10", "/r/ws/beauty10"),
	}
	var got []string
	for i, wave := range copyWaves(requests) {
		for _, r := range wave {
			got = append(got, fmt.Sprintf("%d:%s", i, r.DstRoot))
		}
	}
	want := []string{"0:/r/blob/beauty/c1", "0:/r/blob/spec/c1", "0:/r/blob/beauty/c10", "1:/r/blob/beauty/branch", "1:/r/ws/spec"}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("waves %v, want %v", got, want)
	}
}
