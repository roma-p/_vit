package vit

import (
	"context"
	"testing"

	"vit/internal/db"
	"vit/internal/opcontext"
	"vit/internal/types"
)

// An asset recording no mount is on master, the repo root; one recording a mount declared on this site is
// on it; one recording a mount this site does not know is an error.
func TestTheMountOfAnAssetIsMasterOrTheMountItRecords(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq20/sh010")
	added, err := env.client.MountAdd(ctx(), env.repoPath, "slow", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	slow := added.Mounts[0].Mount

	withCommitContext(t, env.client, env.branch("seq20/sh010"), func(ctx context.Context, opctx *opcontext.OperationContext, ref *types.Ref) error {
		asset, err := db.GetJSONAssetFromRef(ctx, opctx, ref, false)
		if err != nil {
			return err
		}
		onMaster, err := opctx.MountOf(asset.Data)
		if err != nil || onMaster.Name != types.MasterMount || onMaster.Path != env.repoPath {
			t.Errorf("an asset with no mount: %+v (%v), want master at %s", onMaster, err, env.repoPath)
		}

		recorded := *asset.Data
		recorded.Mount = slow.UID
		onSlow, err := opctx.MountOf(&recorded)
		if err != nil || onSlow != slow {
			t.Errorf("an asset on slow: %+v (%v), want %+v", onSlow, err, slow)
		}

		recorded.Mount = "unknownmount0000"
		if _, err := opctx.MountOf(&recorded); !types.IsErrCode(err, types.ErrPathNotFound) {
			t.Errorf("an asset on a mount not declared here: %v, want %s", err, types.ErrPathNotFound)
		}
		return nil
	})
}

// A mount added is in the activity log, done.
func TestAMountAddIsInTheLog(t *testing.T) {
	env := newLocksEnv(t)
	env.must(env.client.MountAdd(ctx(), env.repoPath, "slow", t.TempDir()))

	log, err := env.client.Log(ctx(), env.repoPath)
	if err != nil {
		t.Fatal(err)
	}

	for _, e := range log.Entries {
		if e.Command == types.CommandMountAdd {
			return
		}
	}
	t.Fatalf("no mount add in the log: %+v", log.Entries)
}
