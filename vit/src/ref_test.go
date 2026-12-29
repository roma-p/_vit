package vit

import (
	"testing"

	"vit/internal/opcontext"
	"vit/internal/types"
	"vit/internal/workspace"
)

// A part of an object (# or ::) given to a command that takes the whole object is refused: a snapshot, a
// source, a branch are of the whole asset.
func TestAPartOfAnObjectIsRefusedWhereTheWholeObjectIsTaken(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/lgt")
	env.add("seq10/cmp")
	lgt := env.branch("seq10/lgt")
	calls := map[string]func() error{
		"a snapshot of a path": func() error { _, err := env.client.Snapshot(ctx(), lgt+"::f.txt", types.SnapshotRequest{}); return err },
		"a source of a subasset": func() error {
			_, err := env.client.SourceAdd(ctx(), env.branch("seq10/cmp"), lgt+"#beauty", "lgt")
			return err
		},
		"a branch of a subasset": func() error {
			_, err := env.client.Branch(ctx(), lgt+"#beauty", types.BranchRequest{Names: []string{"wip"}})
			return err
		},
		"a status of a path": func() error { _, err := env.client.Status(ctx(), lgt+"::f.txt"); return err },
	}
	for label, call := range calls {
		if err := call(); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("%s: %v, want %s", label, err, types.ErrInvalidInut)
		}
	}
}

// The resolution ls and resolve use reads the part of an object into the ref, and refuses a bad one.
func TestTheResolutionOfLsReadsThePartOfAnObject(t *testing.T) {
	env := newLocksEnv(t)
	env.add("seq10/lgt")
	lgt := env.branch("seq10/lgt")
	err := env.client.withOperation(ctx(), lgt, func(opctx *opcontext.OperationContext, _ string) error {
		ref, err := workspace.ResolveRefWithInner(ctx(), opctx, lgt+"#beauty")
		if err != nil || ref.InnerType != types.InnerSubasset || ref.Inner != "beauty" || ref.BranchName != "base" {
			t.Errorf("a subasset: %+v (%v)", ref, err)
		}
		ref, err = workspace.ResolveRefWithInner(ctx(), opctx, lgt+"::render/a.exr")
		if err != nil || ref.InnerType != types.InnerPath || ref.Inner != "render/a.exr" {
			t.Errorf("a path: %+v (%v)", ref, err)
		}
		if _, err := workspace.ResolveRefWithInner(ctx(), opctx, lgt+"::../cmp"); !types.IsErrCode(err, types.ErrInvalidInut) {
			t.Errorf("a path out of the object: %v, want %s", err, types.ErrInvalidInut)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
