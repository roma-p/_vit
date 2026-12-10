package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNowAtLeavesNoProbe(t *testing.T) {
	dir := t.TempDir()
	now := NowAt(dir)
	if d := time.Since(now); d < -5*time.Second || d > 5*time.Second {
		t.Fatalf("NowAt is %s away from the local clock", d)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe left behind: %v", entries)
	}
}

func TestNowAtFallsBackToLocalTime(t *testing.T) {
	now := NowAt(filepath.Join(t.TempDir(), "missing"))
	if d := time.Since(now); d < 0 || d > 5*time.Second {
		t.Fatalf("NowAt is %s away from the local clock", d)
	}
}

func TestTouchNowRefreshesFilesAndDirs(t *testing.T) {
	dir := t.TempDir()
	file, sub := filepath.Join(dir, "f"), filepath.Join(dir, "d")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{file, sub} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		if err := TouchNow(p); err != nil {
			t.Fatal(err)
		}
		stale, err := IsStaleAt(p, NowAt(dir), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if stale {
			t.Fatalf("%s still stale after TouchNow", p)
		}
	}
}

func TestTouchNowDoesNotRecreate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gone")
	if err := TouchNow(path); !os.IsNotExist(err) {
		t.Fatalf("want not-exist, got %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("TouchNow created %s", path)
	}
}

func TestIsStaleAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mtime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	for d, want := range map[time.Duration]bool{time.Minute: true, 5 * time.Minute: false} {
		got, err := IsStaleAt(path, now, d)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("IsStaleAt(%s) = %v, want %v", d, got, want)
		}
	}
	if _, err := IsStaleAt(path+"-missing", now, time.Minute); !os.IsNotExist(err) {
		t.Fatalf("want not-exist, got %v", err)
	}
}

func TestNowAtProbesOncePerDirectory(t *testing.T) {
	serverOffsets.Clear()
	t.Cleanup(serverOffsets.Clear)
	probes := map[string]int{}
	failing := ""
	probeServerTime = func(dir string) (time.Time, error) {
		probes[dir]++
		if dir == failing {
			return time.Time{}, errors.New("read-only")
		}
		return time.Now().Add(10 * time.Second), nil
	}
	t.Cleanup(func() { probeServerTime = probeServerTimeDefault })

	for range 3 {
		if skew := time.Until(NowAt("/a")); skew < 9*time.Second || skew > 11*time.Second {
			t.Fatalf("server clock off by %s, want ~10s", skew)
		}
	}
	NowAt("/b")
	failing = "/ro"
	NowAt("/ro")
	NowAt("/ro")
	if probes["/a"] != 1 || probes["/b"] != 1 || probes["/ro"] != 2 {
		t.Fatalf("probes = %v", probes)
	}
}

func TestNowOnProbesOncePerFilesystem(t *testing.T) {
	serverOffsets.Clear()
	t.Cleanup(serverOffsets.Clear)
	probes := 0
	probeServerTime = func(string) (time.Time, error) {
		probes++
		return time.Now().Add(10 * time.Second), nil
	}
	t.Cleanup(func() { probeServerTime = probeServerTimeDefault })

	root := t.TempDir()
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"a", "b", "c"} {
		dir := filepath.Join(root, sub)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if skew := time.Until(NowOn(dir, info)); skew < 9*time.Second || skew > 11*time.Second {
			t.Fatalf("server clock off by %s, want ~10s", skew)
		}
	}
	want := 3
	if _, ok := deviceOf(rootInfo); ok {
		want = 1
	}
	if probes != want {
		t.Fatalf("probes = %d, want %d", probes, want)
	}
}

// NowAt follows the clock of the server holding dir once a write there gave its offset, without a probe.
func TestNowAtFollowsTheServerClockSeenOnAWrite(t *testing.T) {
	serverOffsets.Clear()
	t.Cleanup(serverOffsets.Clear)
	probeServerTime = func(string) (time.Time, error) { return time.Time{}, errors.New("no probe expected") }
	t.Cleanup(func() { probeServerTime = probeServerTimeDefault })

	dir := t.TempDir()
	written := filepath.Join(dir, "tid")
	if err := os.WriteFile(written, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	behind := time.Now().Add(-time.Hour)
	if err := os.Chtimes(written, behind, behind); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(written)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := deviceOf(info); !ok {
		t.Skip("no device id on this platform: NowAt probes instead")
	}
	ServerTimeOf(info)

	if skew := time.Until(NowAt(dir)); skew > -59*time.Minute || skew < -61*time.Minute {
		t.Fatalf("NowAt is %s from the local clock, want ~-1h", skew)
	}
}

// A baseline from ServerNow is never before a file just written, whatever offset the process kept: one
// estimated from an offset measured late would be.
func TestServerNowIsNotBeforeAFileJustWritten(t *testing.T) {
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := any(dir)
	if dev, ok := deviceOf(info); ok {
		key = dev
	}
	serverOffsets.Store(key, -time.Second)
	t.Cleanup(func() { serverOffsets.Delete(key) })
	file := filepath.Join(dir, "written")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	written, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}

	if baseline := ServerNow(dir); baseline.Before(written.ModTime()) {
		t.Fatalf("baseline %v is before the file written at %v", baseline, written.ModTime())
	}
}
