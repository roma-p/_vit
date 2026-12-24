package vit

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"vit/internal/db"
	"vit/internal/fsutil"
	"vit/internal/history"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// A change this client writes is notified at once, without waiting for the watch of its repo.
func TestAChangeOfTheClientIsNotifiedAtOnce(t *testing.T) {
	setWatchInterval(t, time.Hour)
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))

	env.must(env.client.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))

	got := changes.waitFor(t, "seq20/sh010", 0)
	if got.Command != string(types.CommandBranch) {
		t.Fatalf("change %+v, want a branch", got)
	}
}

// A path not followed notifies nothing.
func TestAPathNotFollowedIsNotNotified(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.add("seq30/sh010")
	changes := subscribe(t, env.client, env.abs("seq20"))

	env.must(env.client.Branch(ctx(), env.branch("seq30/sh010"), types.BranchRequest{Names: []string{"wip"}}))
	env.must(env.client.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))

	changes.waitFor(t, "seq20/sh010", 0)
	if changes.count("seq30/sh010") != 0 {
		t.Fatal("a path not followed was notified")
	}
}

// UnsubscribeAll stops every subscription.
func TestUnsubscribeAllStopsEverySubscription(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))

	env.client.UnsubscribeAll()
	env.must(env.client.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))

	if n := changes.count("seq20/sh010"); n != 0 {
		t.Fatalf("notified %d times after UnsubscribeAll", n)
	}
}

// A change this client writes is notified once: the watch of its repo reading it again does not repeat it.
func TestAChangeOfTheClientIsNotifiedOnce(t *testing.T) {
	setWatchInterval(t, 20*time.Millisecond)
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))

	env.must(env.client.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))
	time.Sleep(300 * time.Millisecond)

	if n := changes.count("seq20/sh010"); n != 1 {
		t.Fatalf("notified %d times", n)
	}
}

// An intent delivered at once by the client that wrote it and by the watch of its repo is notified once.
func TestAnIntentDeliveredTwiceAtOnceIsNotifiedOnce(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))

	for i := range 200 {
		intent := types.HistoryEntry{UID: fsutil.GenerateUID(8), Command: types.CommandBranch, AssetPath: "seq20/sh010"}
		var both sync.WaitGroup
		for range 2 {
			both.Add(1)
			go func() {
				defer both.Done()
				if err := env.client.watch.deliver(ctx(), env.repoPath, []types.HistoryEntry{intent}); err != nil {
					t.Error(err)
				}
			}()
		}
		both.Wait()
		if n := changes.count("seq20/sh010"); n != i+1 {
			t.Fatalf("after %d intents delivered twice at once, %d notifications", i+1, n)
		}
	}
}

// What another process writes is notified by the watch of the repo, with who wrote it.
func TestAChangeOfAnotherClientIsNotifiedByTheWatch(t *testing.T) {
	setWatchInterval(t, 50*time.Millisecond)
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))
	other := newClient(t)

	env.must(other.Branch(ctx(), env.branch("seq20/sh010"), types.BranchRequest{Names: []string{"wip"}}))

	got := changes.waitFor(t, "seq20/sh010", 5*time.Second)
	if got.Command != string(types.CommandBranch) || got.By == "" {
		t.Fatalf("change %+v, want a branch and its author", got)
	}
}

// A directory followed notifies the assets created under it later; a path not followed notifies nothing.
func TestADirectoryFollowedNotifiesTheAssetsCreatedUnderIt(t *testing.T) {
	setWatchInterval(t, 50*time.Millisecond)
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	env.add("seq30/sh010")
	changes := subscribe(t, env.client, env.abs("seq20"))
	other := newClient(t)

	env.must(other.Branch(ctx(), env.branch("seq30/sh010"), types.BranchRequest{Names: []string{"wip"}}))
	env.must(other.Add(ctx(), env.abs("seq20/sh030"), types.AddRequest{Src: sourceFile(t)}))

	changes.waitFor(t, "seq20/sh030", 5*time.Second)
	if changes.count("seq30/sh010") != 0 {
		t.Fatal("a path not followed was notified")
	}
}

// An intent that was aborted changed nothing: it is not notified.
func TestAnAbortedIntentIsNotNotified(t *testing.T) {
	setWatchInterval(t, 20*time.Millisecond)
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	changes := subscribe(t, env.client, env.abs("seq20/sh010"))
	path := assetPathUID(t, env, "seq20/sh010")
	intent := types.HistoryEntry{UID: "aborted1", Command: types.CommandBranch, AssetPath: "seq20/sh010", Changes: []types.StoreChange{{Kind: types.StoreKindAsset, ID: path}}}
	for _, e := range []types.HistoryEntry{intent, {Aborted: intent.UID}} {
		if err := history.Record(ctx(), env.repoPath, "", e); err != nil {
			t.Fatal(err)
		}
	}

	time.Sleep(300 * time.Millisecond)

	if n := changes.count("seq20/sh010"); n != 0 {
		t.Fatalf("an aborted intent was notified %d times", n)
	}
}

// A repo is watched only while a subscription follows it.
func TestARepoIsWatchedOnlyWhileFollowed(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	watches := func() int {
		env.client.watch.mu.Lock()
		defer env.client.watch.mu.Unlock()
		return len(env.client.watch.watches)
	}
	if watches() != 0 {
		t.Fatal("a repo watched without subscription")
	}

	id, err := env.client.Subscribe(ctx(), []string{env.abs("seq20/sh010")}, func(Change) {})
	if err != nil || watches() != 1 {
		t.Fatalf("subscribed: %d watches (%v)", watches(), err)
	}
	env.client.Unsubscribe(id)
	if watches() != 0 {
		t.Fatal("the repo is still watched after the last unsubscribe")
	}
}

// UnsubscribeAll stops every subscription: no repo is watched anymore.
func TestUnsubscribeAllStopsEveryWatch(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	for range 2 {
		if _, err := env.client.Subscribe(ctx(), []string{env.abs("seq20/sh010")}, func(Change) {}); err != nil {
			t.Fatal(err)
		}
	}

	env.client.UnsubscribeAll()

	env.client.watch.mu.Lock()
	defer env.client.watch.mu.Unlock()
	if len(env.client.watch.watches) != 0 || len(env.client.watch.subs) != 0 {
		t.Fatalf("%d watches, %d subscriptions left", len(env.client.watch.watches), len(env.client.watch.subs))
	}
}

// -- FILE LOCAL -------------------------------------------------------------

type changeLog struct {
	mu      sync.Mutex
	changes []Change
}

func subscribe(t *testing.T, client *Client, paths ...string) *changeLog {
	t.Helper()
	log := &changeLog{}
	id, err := client.Subscribe(ctx(), paths, func(c Change) {
		log.mu.Lock()
		defer log.mu.Unlock()
		log.changes = append(log.changes, c)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Unsubscribe(id) })
	return log
}

// waitFor returns the first change of asset, waiting at most within (none: it must be there already).
func (l *changeLog) waitFor(t *testing.T, asset string, within time.Duration) Change {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		l.mu.Lock()
		at := slices.IndexFunc(l.changes, func(c Change) bool { return c.Asset == asset })
		var found Change
		if at >= 0 {
			found = l.changes[at]
		}
		l.mu.Unlock()
		if at >= 0 {
			return found
		}
		if time.Now().After(deadline) {
			t.Fatalf("no change of %s notified: %+v", asset, l.changes)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (l *changeLog) count(asset string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, c := range l.changes {
		if c.Asset == asset {
			n++
		}
	}
	return n
}

func setWatchInterval(t *testing.T, d time.Duration) {
	t.Helper()
	former := WatchInterval
	WatchInterval = d
	t.Cleanup(func() { WatchInterval = former })
}

func newClient(t *testing.T) *Client {
	t.Helper()
	client, err := NewClient(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// assetPathUID returns the uid of the asset at assetPath.
func assetPathUID(t *testing.T, env *locksEnv, assetPath string) string {
	t.Helper()
	var uid string
	withCommitContext(t, env.client, env.branch(assetPath), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return err
		}
		uid = asset.Data.AssetUID
		return nil
	})
	return uid
}

// sourceFile is a file to add as an asset.
func sourceFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "scene.ma")
	if err := os.WriteFile(path, []byte("scene"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
