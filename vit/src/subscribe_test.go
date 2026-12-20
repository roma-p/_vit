package vit

import (
	"slices"
	"sync"
	"testing"
	"time"

	"vit/internal/types"
)

// A change this client writes is notified at once.
func TestAChangeOfTheClientIsNotifiedAtOnce(t *testing.T) {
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
