package vit_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"vit/internal/cache"
	"vit/internal/config"
	"vit/internal/fsutil"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// A mount added gets a UID, a marker naming the repo and itself, and is listed after master.
func TestAMountIsMarkedAndListedAfterMaster(t *testing.T) {
	env := newVitEnv(t)
	dir := t.TempDir()

	added := must(env.MountAdd(ctx, env.repoPath, "slow", dir))

	uid := added.Mounts[0].UID
	marker, err := config.ReadMountMarker(dir)
	if err != nil || marker.MountUID != uid || marker.Name != "slow" || marker.Master != env.repoPath {
		t.Fatalf("marker %+v (%v), want mount %s of the repo", marker, err, uid)
	}
	ls := must(env.MountLs(ctx, env.repoPath))
	want := []types.MountResultData{
		{Mount: types.Mount{Name: types.MasterMount, Path: env.repoPath}, Status: types.MountOK},
		{Mount: types.Mount{UID: uid, Name: "slow", Path: dir}, Status: types.MountOK},
	}
	if len(ls.Mounts) != 2 || ls.Mounts[0] != want[0] || ls.Mounts[1] != want[1] {
		t.Fatalf("mounts %+v, want %+v", ls.Mounts, want)
	}
}

// An operation made to write its repo config writes it once it succeeds, and leaves it as it was when it
// fails.
func TestAConfigHeldForWriteIsWrittenOnlyWhenTheOperationSucceeds(t *testing.T) {
	env := newVitEnv(t)
	const writeConfig = true
	failure := errors.New("the operation failed")
	register := func(uid string, fails bool) error {
		return opcontext.WithOperationContext(ctx, cache.NewClientCaches(), env.repoPath, writeConfig, func(opctx *opcontext.OperationContext, _ string) error {
			opctx.Config().Repos[uid] = "/elsewhere"
			if fails {
				return failure
			}
			return nil
		})
	}

	if err := register("failed", true); !errors.Is(err, failure) {
		t.Fatalf("err %v", err)
	}
	if err := register("succeeded", false); err != nil {
		t.Fatal(err)
	}

	cfg, err := config.LoadRepoConfig(env.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, isWritten := cfg.Repos["failed"]; isWritten || cfg.Repos["succeeded"] != "/elsewhere" {
		t.Fatalf("repos %v: want only the change of the operation that succeeded", cfg.Repos)
	}
}

// A mount takes a name of its own and a directory apart from every repo and mount.
func TestAMountIsRefusedAReservedNameOrAPathItCannotTake(t *testing.T) {
	env := newVitEnv(t)
	other := newVitEnv(t)
	taken := t.TempDir()
	must(env.MountAdd(ctx, env.repoPath, "slow", taken))
	ofTheOther := t.TempDir()
	must(other.MountAdd(ctx, other.repoPath, "slow", ofTheOther))
	inside := env.abs("disk")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct{ name, path, code string }{
		"the master name":         {types.MasterMount, t.TempDir(), types.ErrInvalidInut},
		"a name with capitals":    {"Slow", t.TempDir(), types.ErrInvalidInut},
		"a name already taken":    {"slow", t.TempDir(), types.ErrInvalidInut},
		"a missing directory":     {"fast", filepath.Join(t.TempDir(), "none"), types.ErrPathNotFound},
		"a file":                  {"fast", file, types.ErrPathNotFound},
		"a directory in the repo": {"fast", inside, types.ErrNestedRepo},
		"a directory holding it":  {"fast", filepath.Dir(env.repoPath), types.ErrNestedRepo},
		"a repo":                  {"fast", other.repoPath, types.ErrNestedRepo},
		"a mount of this repo":    {"fast", taken, types.ErrPathTaken},
		"a mount of another repo": {"fast", ofTheOther, types.ErrPathTaken},
	}
	for label, c := range cases {
		_, err := env.MountAdd(ctx, env.repoPath, c.name, c.path)
		if err == nil {
			t.Errorf("%s: added", label)
			continue
		}
		if !types.IsErrCode(err, c.code) {
			t.Errorf("%s: %v, want the code %s", label, err, c.code)
		}
	}
	if ls := must(env.MountLs(ctx, env.repoPath)); len(ls.Mounts) != 2 {
		t.Fatalf("mounts after the refusals %+v, want master and slow", ls.Mounts)
	}
}

// Mounts added at once under one name: the config is held for write from its read to its write, so one
// add only takes the name.
func TestMountsAddedAtOnceUnderOneNameTakeItOnce(t *testing.T) {
	env := newVitEnv(t)
	var wg sync.WaitGroup
	added := make([]bool, 8)
	for i := range added {
		dir := t.TempDir()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := env.MountAdd(ctx, env.repoPath, "slow", dir)
			added[i] = err == nil
		}()
	}
	wg.Wait()

	if n := len(slices.DeleteFunc(added, func(ok bool) bool { return !ok })); n != 1 {
		t.Fatalf("%d adds took the name, want 1", n)
	}
}

// A mount whose path is not on this workstation is missing; one whose path holds no marker of it (another
// disk mounted there) is unmarked.
func TestMountLsTellsAMissingOrAnUnmarkedMount(t *testing.T) {
	env := newVitEnv(t)
	gone := t.TempDir()
	must(env.MountAdd(ctx, env.repoPath, "gone", gone))
	swapped := t.TempDir()
	must(env.MountAdd(ctx, env.repoPath, "swapped", swapped))
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(swapped, fsutil.MountMarkerDir)); err != nil {
		t.Fatal(err)
	}

	status := map[string]string{}
	for _, m := range must(env.MountLs(ctx, env.repoPath)).Mounts {
		status[m.Name] = m.Status
	}

	if status["gone"] != types.MountMissing || status["swapped"] != types.MountUnmarked {
		t.Fatalf("statuses %v", status)
	}
}
